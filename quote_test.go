package glob_test

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/greatliontech/glob"
)

func TestQuoteExamples(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"plain/path", "plain/path"},
		{`\`, `\\`},
		{"*", `\*`},
		{"?", `\?`},
		{"[", `\[`},
		{"]", `\]`},
		{"{", `\{`},
		{"}", `\}`},
		{",", `\,`},
		{"a]b", `a\]b`},
		{"a,b", `a\,b`},
		{"a*b", `a\*b`},
		{"a?[b]{c,d}", `a\?\[b\]\{c\,d\}`},
		{`back\slash`, `back\\slash`},
		{"trailing\\", "trailing\\\\"},
		{"**", `\*\*`},
		{"emoji-🦁/*", `emoji-🦁/\*`},
		{string([]byte{'a', 0xff, '*', 'b'}), string([]byte{'a', 0xff, '\\', '*', 'b'})},
		{string([]byte{0x80, 0xfe, 0xff}), string([]byte{0x80, 0xfe, 0xff})},
	}
	for _, c := range cases {
		got := glob.Quote(c.in)
		if got != c.want {
			t.Fatalf("Quote(%q) = %q, want %q", c.in, got, c.want)
		}
		if len(got) > 2*len(c.in) {
			t.Fatalf("len(Quote(%q)) = %d > 2*%d", c.in, len(got), len(c.in))
		}
	}
}

func TestQuoteInvalidUTF8AndReplacementRune(t *testing.T) {
	// Invalid UTF-8 bytes must be preserved unchanged (not replaced by 3-byte U+FFFD),
	// keeping len(Quote(s)) <= 2*len(s) and letting Compile reject invalid UTF-8.
	for _, bad := range []string{
		string([]byte{0xff}),
		string([]byte{0x80, 0xfe, 0xff}),
		string([]byte{'a', 0xff, '*', 'b'}),
		string([]byte{0xc0, 0xaf}),
	} {
		q := glob.Quote(bad)
		if len(q) > 2*len(bad) {
			t.Fatalf("len(Quote(%x)) = %d > 2*%d", bad, len(q), len(bad))
		}
		var ce *glob.CompileError
		if _, err := glob.Compile(q); !errors.As(err, &ce) {
			t.Fatalf("Compile(Quote(%x)) err = %v, want *CompileError", bad, err)
		}
	}

	// Valid U+FFFD compiles cleanly and matches U+FFFD (and single invalid UTF-8 bytes
	// per Unicode replacement decoding), while rejecting valid UTF-8 perturbations.
	replacement := string(utf8.RuneError)
	p := glob.MustCompile(glob.Quote(replacement))
	if !p.Match(replacement) {
		t.Fatal("Quote(U+FFFD) did not match U+FFFD")
	}
	if p.Match("x") || p.Match(replacement+"x") {
		t.Fatal("Quote(U+FFFD) matched valid UTF-8 perturbation")
	}

	// Windows backslash separator with quoted metacharacters.
	winPath := `C:\dir\file[1]*.txt`
	wp := glob.MustCompile(glob.Quote(winPath), glob.WithSeparator('\\'))
	if !wp.Match(winPath) || wp.Match(`C:\dir\file1.txt`) {
		t.Fatal("Quote did not match Windows backslash path literally")
	}

	// Brace-group composition: quoted commas and closing braces stay literal inside {...}.
	bracePat := glob.MustCompile("{" + glob.Quote("a,b") + "," + glob.Quote("c}d") + "}")
	if !bracePat.Match("a,b") || !bracePat.Match("c}d") || bracePat.Match("a") || bracePat.Match("b") {
		t.Fatal("Quote output failed when embedded inside a brace alternative group")
	}
}

var quoteSink string

func TestQuoteAllocationsPlainFastPath(t *testing.T) {
	for _, s := range []string{"", "plain/path/file.go", "emoji-🦁/file"} {
		allocs := testing.AllocsPerRun(1000, func() {
			quoteSink = glob.Quote(s)
		})
		if allocs != 0 {
			t.Errorf("Quote(%q) allocated %v times, want 0", s, allocs)
		}
	}
}

// quoteAlphabet mixes ordinary runes, every quotable metacharacter,
// plausible separators, and multibyte runes.
var quoteAlphabet = []rune("ab/\\*?[]{},!-.:@🦁é\x00")

func randomQuoteInput(rng *rand.Rand) string {
	n := rng.Intn(12)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(quoteAlphabet[rng.Intn(len(quoteAlphabet))])
	}
	return b.String()
}

// TestQuoteMatchesExactlyItsInput enforces INV-GLOB-QUOTE-EXACT: over
// random inputs and several separator configurations, the quoted
// pattern compiles, matches its input, and rejects every perturbation
// — append, prepend, rune truncation, and single-rune substitution.
func TestQuoteMatchesExactlyItsInput(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	seps := []rune{'/', '\\', ',', '*'}
	for i := 0; i < 500; i++ {
		s := randomQuoteInput(rng)
		for _, sep := range seps {
			p, err := glob.Compile(glob.Quote(s), glob.WithSeparator(sep))
			if err != nil {
				t.Fatalf("Compile(Quote(%q), sep=%q) = %v", s, sep, err)
			}
			if !p.Match(s) {
				t.Fatalf("Quote(%q) does not match its input (sep %q)", s, sep)
			}
			for _, perturbed := range perturbations(rng, s) {
				if perturbed == s {
					continue
				}
				if p.Match(perturbed) {
					t.Fatalf("Quote(%q) also matches %q (sep %q): quoting must be exact", s, perturbed, sep)
				}
			}
		}
	}
}

func perturbations(rng *rand.Rand, s string) []string {
	out := []string{s + "x", "x" + s}
	runes := []rune(s)
	if len(runes) > 0 {
		out = append(out, string(runes[:len(runes)-1]), string(runes[1:]))
		i := rng.Intn(len(runes))
		r := quoteAlphabet[rng.Intn(len(quoteAlphabet))]
		if r != runes[i] {
			mutated := append(append([]rune{}, runes[:i]...), r)
			out = append(out, string(append(mutated, runes[i+1:]...)))
		}
	}
	return out
}

// FuzzQuoteExact fuzzes the exactness and length-bound contract across
// separators (INV-GLOB-QUOTE-EXACT).
func FuzzQuoteExact(f *testing.F) {
	for _, seed := range []string{"", "a/b", `a\*`, "**", "{a,b}", "x[y]z", "trailing\\", string([]byte{0xff, '*'}), string(utf8.RuneError)} {
		f.Add(seed)
	}
	seps := []rune{'/', '\\', '.', '*'}
	f.Fuzz(func(t *testing.T, s string) {
		q := glob.Quote(s)
		if len(q) > 2*len(s) {
			t.Fatalf("len(Quote(%q)) = %d > 2*%d", s, len(q), len(s))
		}
		if !utf8.ValidString(s) {
			if _, err := glob.Compile(q); err == nil {
				t.Fatalf("Compile(Quote(invalid UTF-8 %x)) unexpectedly succeeded", s)
			}
			return
		}
		for _, sep := range seps {
			p, err := glob.Compile(q, glob.WithSeparator(sep))
			if err != nil {
				// The only admissible failure for valid UTF-8 is a resource limit on the
				// (at most doubled) pattern, never a syntax error.
				if len(q) <= glob.MaxPatternBytes {
					t.Fatalf("Compile(Quote(%q), sep=%q) = %v", s, sep, err)
				}
				return
			}
			if !p.Match(s) {
				t.Fatalf("Quote(%q) does not match its input (sep=%q)", s, sep)
			}
			if p.Match(s+"x") || p.Match("x"+s) {
				t.Fatalf("Quote(%q) matches an append/prepend perturbation (sep=%q)", s, sep)
			}
			runes := []rune(s)
			if len(runes) > 0 {
				if p.Match(string(runes[:len(runes)-1])) || p.Match(string(runes[1:])) {
					t.Fatalf("Quote(%q) matches a truncated perturbation (sep=%q)", s, sep)
				}
			}
		}
	})
}
