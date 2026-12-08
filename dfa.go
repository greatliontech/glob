package glob

import (
	"slices"
	"unicode/utf8"
)

const (
	maxDFAStates      = 256
	maxDFATransitions = 65536
)

type dfaLimits struct {
	states      int
	transitions int
}

func defaultDFALimits() dfaLimits {
	return dfaLimits{
		states:      maxDFAStates,
		transitions: maxDFATransitions,
	}
}

type dfaRuneClass struct {
	hi             rune
	representative rune
}

type dfaProgram struct {
	start       uint16
	stride      uint16
	startRow    int
	strideRecip uint64
	transitions []uint16
	accept      []bool
	subtree     []bool
	classes     []dfaRuneClass
	ascii       [utf8.RuneSelf]uint16
}

func determinize(p *Pattern, limits dfaLimits) *dfaProgram {
	classes := dfaRuneClasses(p)
	stride := len(classes) + 1
	if limits.states < 2 || stride > int(^uint16(0)) || stride > limits.transitions/2 {
		return nil
	}

	initCap := min(limits.states, limits.transitions/stride, 16)
	d := &dfaProgram{
		stride:      uint16(stride),
		transitions: make([]uint16, stride, initCap*stride),
		accept:      make([]bool, 1, initCap),
		classes:     classes,
	}
	words := int(p.words)
	states := make([]uint64, words, initCap*words)
	stateCount := 1
	// Open-chained power-of-2 hash table avoids Go map overhead and O(states * words)
	// linear scans during subset construction on adversarial patterns near the state limit.
	tableSize := 64
	for tableSize < limits.states*2 && tableSize < 1<<16 {
		tableSize <<= 1
	}
	var headBuf [512]uint16
	var head []uint16
	if tableSize <= len(headBuf) {
		head = headBuf[:tableSize]
	} else {
		head = make([]uint16, tableSize)
	}
	tableMask := uint64(tableSize - 1)
	var nextBuf [maxDFAStates]uint16
	var nextInBucket []uint16
	if limits.states <= len(nextBuf) {
		nextInBucket = nextBuf[:1]
	} else {
		nextInBucket = make([]uint16, 1, initCap)
	}

	intern := func(candidate stateBits) (uint16, bool) {
		if candidate.empty() {
			return 0, true
		}
		slot := hashStateBits(candidate) & tableMask
		for state := head[slot]; state != 0; state = nextInBucket[state] {
			at := int(state) * words
			if equalStateBits(states[at:at+words], candidate) {
				return state, true
			}
		}
		if stateCount >= limits.states || (stateCount+1)*stride > limits.transitions || stateCount*stride > int(^uint16(0)) {
			return 0, false
		}
		id := uint16(stateCount)
		states = append(states, candidate...)
		n := len(d.transitions)
		d.transitions = slices.Grow(d.transitions, stride)[:n+stride]
		d.accept = append(d.accept, false)
		nextInBucket = append(nextInBucket, head[slot])
		head[slot] = id
		stateCount++
		return id, true
	}

	var buf [16]uint64
	var current, next stateBits
	if 2*words <= len(buf) {
		current = buf[:words]
		next = buf[words : 2*words]
	} else {
		backing := make([]uint64, 2*words)
		current = backing[:words]
		next = backing[words:]
	}

	current.add(p.start)
	p.close(current)
	p.stepBoundary(current, next)
	startState, ok := intern(next)
	if !ok {
		return nil
	}
	d.start = startState

	for state := 1; state < stateCount; state++ {
		row := state * stride
		copy(current, states[state*words:(state+1)*words])
		for symbol := 0; symbol < stride; symbol++ {
			if symbol == 0 {
				p.stepBoundary(current, next)
			} else {
				p.stepRune(current, next, classes[symbol-1].representative)
			}
			target, ok := intern(next)
			if !ok {
				return nil
			}
			d.transitions[row+symbol] = target
			if symbol == 0 && next.has(p.accept) {
				d.accept[state] = true
			}
		}
	}

	for r := rune(0); r < utf8.RuneSelf; r++ {
		if r != p.separator {
			d.ascii[r] = d.symbol(r)
		}
	}
	d.subtree = computeDFASubtree(d)

	// Pre-multiply transition targets by stride so advanceDFA indexes directly
	// without per-byte multiplication. Dead state 0 remains 0.
	strideU16 := uint16(stride)
	for i, target := range d.transitions {
		if target != 0 {
			d.transitions[i] = target * strideU16
		}
	}
	d.startRow = int(d.start) * stride
	// Exact reciprocal for state = (uint64(row) * strideRecip) >> 32 over all
	// row = state*stride <= 65535 (row < 2^32 guarantees zero rounding error).
	d.strideRecip = (uint64(1)<<32 + uint64(stride) - 1) / uint64(stride)
	return d
}

func hashStateBits(s stateBits) uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	h := uint64(offset64)
	for _, w := range s {
		h ^= w
		h *= prime64
		h ^= h >> 33
	}
	return h
}

func equalStateBits(a, b []uint64) bool {
	for i, value := range a {
		if value != b[i] {
			return false
		}
	}
	return true
}

func dfaRuneClasses(p *Pattern) []dfaRuneClass {
	maxRune := int64(utf8.MaxRune) + 1
	cutCap := 6
	for _, in := range p.program {
		if in.op == opLiteral {
			cutCap += 2
		}
	}
	for _, class := range p.classes {
		cutCap += 2 * len(class.ranges)
	}
	var cutBuf [32]int64
	var cuts []int64
	if cutCap <= len(cutBuf) {
		cuts = cutBuf[:0]
	} else {
		cuts = make([]int64, 0, cutCap)
	}
	cuts = append(cuts,
		0,
		maxRune,
		surrogateMin,
		surrogateMax+1,
		int64(p.separator),
		int64(p.separator)+1,
	)
	for _, in := range p.program {
		if in.op == opLiteral {
			cuts = append(cuts, int64(in.r), int64(in.r)+1)
		}
	}
	for _, class := range p.classes {
		for _, interval := range class.ranges {
			cuts = append(cuts, int64(interval.lo), int64(interval.hi)+1)
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	classes := make([]dfaRuneClass, 0, len(cuts)-1)
	for i := 0; i+1 < len(cuts); i++ {
		lo, hi := cuts[i], cuts[i+1]-1
		if lo < 0 || lo > int64(utf8.MaxRune) || (lo >= surrogateMin && hi <= surrogateMax) || (lo == int64(p.separator) && hi == lo) {
			continue
		}
		classes = append(classes, dfaRuneClass{hi: rune(hi), representative: rune(lo)})
	}
	return classes
}

func (d *dfaProgram) symbol(r rune) uint16 {
	lo, hi := 0, len(d.classes)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if r <= d.classes[mid].hi {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return uint16(lo + 1)
}
