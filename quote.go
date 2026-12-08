package glob

import "strings"

// Quote returns a pattern that matches s literally under every valid separator
// configuration (GLOB-QUOTE-001). Each ASCII byte with potential pattern syntax
// — '\', '*', '?', '[', ']', '{', '}', and ',' — is preceded by a backslash,
// and every other byte is preserved verbatim. The returned string has byte
// length at most 2*len(s) and does not allocate when s contains no pattern
// metacharacters.
//
// Quote output is intended for top-level pattern positions (outside character
// classes "[...]", where '-' and '!' also have special meaning). Invalid UTF-8
// bytes are preserved verbatim so [Compile] rejects them under
// GLOB-UNICODE-001. For valid UTF-8 inputs within [MaxPatternBytes], the
// compiled pattern matches s and no other valid UTF-8 input (under
// GLOB-UNICODE-002, if s contains U+FFFD, invalid UTF-8 inputs decoding to the
// same U+FFFD code-point sequence also match).
func Quote(s string) string {
	first := -1
	for i := 0; i < len(s); i++ {
		if isQuoteMeta(s[i]) {
			first = i
			break
		}
	}
	if first < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 1)
	b.WriteString(s[:first])
	for i := first; i < len(s); i++ {
		c := s[i]
		if isQuoteMeta(c) {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isQuoteMeta(c byte) bool {
	switch c {
	case '\\', '*', '?', '[', ']', '{', '}', ',':
		return true
	}
	return false
}
