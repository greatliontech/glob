package glob

import "strings"

const (
	quoteZero16  = "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"
	quoteZero128 = quoteZero16 + quoteZero16 + quoteZero16 + quoteZero16 + quoteZero16 + quoteZero16 + quoteZero16 + quoteZero16

	// 256-byte constant lookup table marking the 8 ASCII pattern metacharacters:
	// '*' (0x2a), ',' (0x2c), '?' (0x3f), '[' (0x5b), '\\' (0x5c), ']' (0x5d),
	// '{' (0x7b), and '}' (0x7d).
	quoteMetaTable = "" +
		quoteZero16 + // 0x00..0x0f
		quoteZero16 + // 0x10..0x1f
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x01\x00\x00\x00" + // 0x20..0x2f: '*', ','
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01" + // 0x30..0x3f: '?'
		quoteZero16 + // 0x40..0x4f
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x01\x01\x00\x00" + // 0x50..0x5f: '[', '\\', ']'
		quoteZero16 + // 0x60..0x6f
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x01\x00\x00" + // 0x70..0x7f: '{', '}'
		quoteZero128 // 0x80..0xff
)

const (
	_ = uint(len(quoteMetaTable) - 256)
	_ = uint(256 - len(quoteMetaTable))
)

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
		if quoteMetaTable[s[i]] != 0 {
			first = i
			break
		}
	}
	if first < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + min(len(s)-first, 8))
	b.WriteString(s[:first])
	for i := first; i < len(s); i++ {
		c := s[i]
		if quoteMetaTable[c] != 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}
