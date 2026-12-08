package glob

import (
	"math/bits"
	"strings"
	"unicode/utf8"
)

const maxStateWords = (maxProgramStates + 63) / 64

type stateBits []uint64

func (s stateBits) add(pc uint16) {
	s[pc>>6] |= uint64(1) << (pc & 63)
}

func (s stateBits) has(pc uint16) bool {
	return s[pc>>6]&(uint64(1)<<(pc&63)) != 0
}

func (s stateBits) clear() {
	clear(s)
}

func (s stateBits) empty() bool {
	for _, w := range s {
		if w != 0 {
			return false
		}
	}
	return true
}

// Match reports whether input matches the complete pattern. Calling Match on a
// nil or zero-value Pattern returns false.
func (p *Pattern) Match(input string) bool {
	if p == nil {
		return false
	}
	switch p.kind {
	case matcherLiteral:
		return input == p.prefix
	case matcherAll:
		return true
	case matcherSingleStar:
		return matchSingleStar(input, p.prefix, p.suffix, p.separator)
	case matcherRecursiveSuffix:
		return strings.HasSuffix(input, p.suffix)
	case matcherDFA:
		return p.matchDFA(input)
	default:
		return p.matchProgram(input)
	}
}

// advanceDFA returns the final pre-multiplied transition row offset (state*stride),
// or 0 if input enters the dead state.
func (p *Pattern) advanceDFA(input string) int {
	d := p.dfa
	trans := d.transitions
	row := d.startRow
	for i := 0; i < len(input); {
		b := input[i]
		if b < utf8.RuneSelf {
			// d.ascii[b] is 0 when rune(b) == p.separator, so one lookup
			// resolves both ASCII separators and non-separator ASCII bytes.
			row = int(trans[row+int(d.ascii[b])])
			if row == 0 {
				return 0
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(input[i:])
		var symbol uint16
		if r != p.separator {
			symbol = d.symbol(r)
		}
		row = int(trans[row+int(symbol)])
		if row == 0 {
			return 0
		}
		i += size
	}
	return row
}

func (p *Pattern) matchDFA(input string) bool {
	d := p.dfa
	row := p.advanceDFA(input)
	return d.accept[(uint64(row)*d.strideRecip)>>32]
}

func (p *Pattern) matchProgram(input string) bool {
	if len(p.program) == 0 {
		return false
	}
	words := int(p.words)
	switch {
	case words <= 8:
		var a, b [8]uint64
		return p.matchProgramBuf(input, a[:words], b[:words])
	case words <= 64:
		var a, b [64]uint64
		return p.matchProgramBuf(input, a[:words], b[:words])
	default:
		var a, b [maxStateWords]uint64
		return p.matchProgramBuf(input, a[:words], b[:words])
	}
}

func (p *Pattern) matchProgramBuf(input string, current, next stateBits) bool {
	current.add(p.start)
	p.close(current)

	if !p.stepBoundary(current, next) {
		return false
	}
	current, next = next, current
	sep := p.separator
	for i := 0; i < len(input); {
		var r rune
		if b := input[i]; b < utf8.RuneSelf {
			r = rune(b)
			i++
		} else {
			var size int
			r, size = utf8.DecodeRuneInString(input[i:])
			i += size
		}
		var alive bool
		if r == sep {
			alive = p.stepBoundary(current, next)
		} else {
			alive = p.stepRune(current, next, r)
		}
		if !alive {
			return false
		}
		current, next = next, current
	}
	if !p.stepBoundary(current, next) {
		return false
	}
	return next.has(p.accept)
}

func matchSingleStar(input, prefix, suffix string, separator rune) bool {
	if len(input) < len(prefix)+len(suffix) ||
		!strings.HasPrefix(input, prefix) ||
		!strings.HasSuffix(input, suffix) {
		return false
	}
	return !containsSeparator(input[len(prefix):len(input)-len(suffix)], separator)
}

func containsSeparator(s string, separator rune) bool {
	if separator < utf8.RuneSelf {
		return strings.IndexByte(s, byte(separator)) >= 0
	}
	for _, r := range s {
		if r == separator {
			return true
		}
	}
	return false
}

func (p *Pattern) stepBoundary(current, next stateBits) bool {
	next.clear()
	prog := p.program
	bmask := p.boundaryMask
	useMask := len(bmask) == len(current)
	var anySet uint64
	for word := range len(current) {
		active := current[word]
		if useMask {
			active &= bmask[word]
		}
		base := uint16(word) << 6
		for active != 0 {
			bit := uint16(bits.TrailingZeros64(active))
			pc := base | bit
			active &= active - 1
			if int(pc) >= len(prog) {
				continue
			}
			in := prog[pc]
			switch in.op {
			case opBoundary:
				next.add(in.out)
				anySet = 1
			case opGlobstarStart:
				next.add(in.alt)
				anySet = 1
			case opGlobstarBody:
				next.add(pc)
				anySet = 1
			}
		}
	}
	if anySet == 0 {
		return false
	}
	p.close(next)
	return true
}

func (p *Pattern) stepRune(current, next stateBits, r rune) bool {
	next.clear()
	prog := p.program
	classes := p.classes
	rmask := p.runeMask
	useMask := len(rmask) == len(current)
	var anySet uint64
	for word := range len(current) {
		active := current[word]
		if useMask {
			active &= rmask[word]
		}
		base := uint16(word) << 6
		for active != 0 {
			bit := uint16(bits.TrailingZeros64(active))
			pc := base | bit
			active &= active - 1
			if int(pc) >= len(prog) {
				continue
			}
			in := prog[pc]
			switch in.op {
			case opLiteral:
				if r == in.r {
					next.add(in.out)
					anySet = 1
				}
			case opAny:
				next.add(in.out)
				anySet = 1
			case opClass:
				if classes[in.class].matches(r) {
					next.add(in.out)
					anySet = 1
				}
			case opStar, opGlobstarBody:
				next.add(pc)
				anySet = 1
			}
		}
	}
	if anySet == 0 {
		return false
	}
	p.close(next)
	return true
}

func (p *Pattern) close(states stateBits) {
	prog := p.program
	emask := p.epsilonMask
	if len(emask) == len(states) {
		for word := range len(states) {
			mask := emask[word]
			if mask == 0 {
				continue
			}
			var processed uint64
			base := uint16(word) << 6
			for active := states[word] & mask; active != 0; active = (states[word] & mask) &^ processed {
				bit := uint16(bits.TrailingZeros64(active))
				processed |= uint64(1) << bit
				in := prog[base|bit]
				states.add(in.out)
				if in.op == opSplit {
					states.add(in.alt)
				}
			}
		}
		return
	}
	for word := range len(states) {
		var processed uint64
		base := uint16(word) << 6
		for active := states[word]; active != 0; active = states[word] &^ processed {
			bit := uint16(bits.TrailingZeros64(active))
			processed |= uint64(1) << bit
			pc := base | bit
			if int(pc) >= len(prog) {
				continue
			}
			in := prog[pc]
			switch in.op {
			case opJump, opStar, opGlobstarStart, opGlobstarBody:
				states.add(in.out)
			case opSplit:
				states.add(in.out)
				states.add(in.alt)
			}
		}
	}
}
