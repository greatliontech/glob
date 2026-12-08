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

func (p *Pattern) advanceDFA(input string) uint16 {
	d := p.dfa
	state := d.start
	stride := int(d.stride)
	for i := 0; i < len(input); {
		b := input[i]
		var symbol uint16
		if b < utf8.RuneSelf {
			// d.ascii[b] is 0 when rune(b) == p.separator, so one lookup
			// resolves both ASCII separators and non-separator ASCII bytes.
			symbol = d.ascii[b]
			i++
		} else {
			r, size := utf8.DecodeRuneInString(input[i:])
			if r == p.separator {
				symbol = 0
			} else {
				symbol = d.symbol(r)
			}
			i += size
		}
		state = d.transitions[int(state)*stride+int(symbol)]
		if state == 0 {
			return 0
		}
	}
	return state
}

func (p *Pattern) matchDFA(input string) bool {
	return p.dfa.accept[p.advanceDFA(input)]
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

	p.step(current, next, true, 0)
	current, next = next, current
	for _, r := range input {
		p.step(current, next, r == p.separator, r)
		current, next = next, current
		if current.empty() {
			return false
		}
	}
	p.step(current, next, true, 0)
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

func (p *Pattern) step(current, next stateBits, boundary bool, r rune) {
	next.clear()
	for word := range len(current) {
		active := current[word]
		for active != 0 {
			bit := uint16(bits.TrailingZeros64(active))
			pc := uint16(word)<<6 | bit
			active &= active - 1
			if int(pc) >= len(p.program) {
				continue
			}
			in := p.program[pc]
			switch in.op {
			case opLiteral:
				if !boundary && r == in.r {
					next.add(in.out)
				}
			case opAny:
				if !boundary {
					next.add(in.out)
				}
			case opClass:
				if !boundary && p.classes[in.class].matches(r) {
					next.add(in.out)
				}
			case opBoundary:
				if boundary {
					next.add(in.out)
				}
			case opStar:
				if !boundary {
					next.add(pc)
				}
			case opGlobstarStart:
				if boundary {
					next.add(in.alt)
				}
			case opGlobstarBody:
				next.add(pc)
			}
		}
	}
	p.close(next)
}

func (p *Pattern) close(states stateBits) {
	for word := range len(states) {
		var processed uint64
		for active := states[word]; active != 0; active = states[word] &^ processed {
			bit := uint16(bits.TrailingZeros64(active))
			processed |= uint64(1) << bit
			pc := uint16(word)<<6 | bit
			if int(pc) >= len(p.program) {
				continue
			}
			in := p.program[pc]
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
