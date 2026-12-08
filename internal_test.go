package glob

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompiledProgramInvariants(t *testing.T) {
	patterns := []string{
		"",
		"**/*.{go,mod}",
		"{a,b}{c,d}{e,f}/**/[a-z]",
		strings.Repeat("a", MaxPatternBytes),
		strings.Repeat("{,a}", MaxPatternBytes/4),
	}
	for _, pattern := range patterns {
		p, err := compileFallback(pattern, defaultSeparator)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		assertProgramInvariants(t, p)
	}
}

func assertProgramInvariants(t testing.TB, p *Pattern) {
	t.Helper()
	if len(p.program) > maxProgramStates {
		t.Fatalf("program has %d states, bound is %d", len(p.program), maxProgramStates)
	}
	for pc, in := range p.program {
		targets, n := epsilonTargets(in)
		for i := range n {
			target := targets[i]
			if target <= pc {
				t.Fatalf("epsilon edge %d -> %d is not forward", pc, target)
			}
		}
	}
}

func TestClosureFollowsNewlyActivatedStates(t *testing.T) {
	program := make([]instruction, 67)
	for i := range program {
		program[i].op = opAccept
	}
	program[0] = instruction{op: opJump, out: 1}
	program[1] = instruction{op: opSplit, out: 2, alt: 65}
	program[65] = instruction{op: opJump, out: 66}

	p := &Pattern{program: program, words: 2}
	states := make(stateBits, 2)
	states.add(0)
	p.close(states)
	for _, pc := range []uint16{0, 1, 2, 65, 66} {
		if !states.has(pc) {
			t.Errorf("closure omitted state %d", pc)
		}
	}
}

func TestMatchDoesNotMutatePattern(t *testing.T) {
	for _, tt := range []struct {
		pattern  string
		wantKind matcherKind
		inputs   []string
	}{
		{"src/main.go", matcherLiteral, []string{"src/main.go", "src/main.rs"}},
		{"*", matcherSingleStar, []string{"name", "path/name"}},
		{"**", matcherAll, []string{"", "path/name"}},
		{"**/*.go", matcherRecursiveSuffix, []string{"path/main.go", "path/main.rs"}},
		{"{cmd,internal}/**/*.{go,mod}", matcherDFA, []string{"internal/a/go.mod", "other/a.go"}},
		{strings.Repeat("{,a}", maxDFAStates) + "b", matcherProgram, []string{strings.Repeat("a", maxDFAStates) + "b", "c/"}},
	} {
		t.Run(tt.pattern, func(t *testing.T) {
			p, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tt.pattern, err)
			}
			if p.kind != tt.wantKind {
				t.Fatalf("Compile(%q) kind = %v, want %v", tt.pattern, p.kind, tt.wantKind)
			}
			want, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("second Compile(%q): %v", tt.pattern, err)
			}
			for _, input := range tt.inputs {
				p.Match(input)
				p.CanMatchInSubtree(input)
				if !reflect.DeepEqual(p, want) {
					t.Fatalf("Match/CanMatchInSubtree(%q) mutated compiled pattern", input)
				}
			}
		})
	}
}

func TestExecutionStrategiesMatchProgram(t *testing.T) {
	tests := []struct {
		pattern   string
		separator rune
		wantKind  matcherKind
	}{
		{"", '/', matcherLiteral},
		{"src/main.go", '/', matcherLiteral},
		{`\*.go`, '/', matcherLiteral},
		{"*", '/', matcherSingleStar},
		{"*.go", '/', matcherSingleStar},
		{"src/*/main.go", '/', matcherSingleStar},
		{"pre*post", '/', matcherSingleStar},
		{"aba*aba", '/', matcherSingleStar},
		{"λ*ω", '/', matcherSingleStar},
		{"λόγος", '/', matcherLiteral},
		{"**", '/', matcherAll},
		{"**/*.go", '/', matcherRecursiveSuffix},
		{`**/*\.go`, '/', matcherRecursiveSuffix},
		{`**/*\*`, '/', matcherRecursiveSuffix},
		{"**/*", '/', matcherRecursiveSuffix},
		{"**/*λ", '/', matcherRecursiveSuffix},
		{"*.go", '.', matcherSingleStar},
		{"a*b", 'λ', matcherSingleStar},
		{`a\**b`, '*', matcherSingleStar},
		{`a\?*b`, '?', matcherSingleStar},
		{`a\\*b`, '\\', matcherSingleStar},
		{"**.*x", '.', matcherRecursiveSuffix},
		{"**�*x", utf8.RuneError, matcherRecursiveSuffix},
		{"�", '/', matcherDFA},
		{"*", utf8.RuneError, matcherDFA},
		{"[a-z]*", '/', matcherDFA},
		{"{a,b}", '/', matcherDFA},
		{"a**b", '/', matcherDFA},
		{"a/**/b", '/', matcherDFA},
		{"[a-z]*", 'm', matcherDFA},
		{"[a-\U0010ffff]", '/', matcherDFA},
		{"?", '/', matcherDFA},
		{"a/?/b", '/', matcherDFA},
		{"a/??/b", '/', matcherDFA},
		{"foo/**", '/', matcherDFA},
		{"[!\x00-\ud7ff\ue000-\U0010ffff]", '/', matcherDFA},
		{"[!\x00-\U0010ffff]", '/', matcherDFA},
		{"[!\x00-y{-\ud7ff\ue000-\U0010ffff]", '/', matcherDFA},
		{"[!\x00-.\x30-\ud7ff\ue000-\U0010ffff]", '/', matcherDFA},
	}
	alphabet := []byte{'a', 'b', '/', '.', 0xff}
	for _, tt := range tests {
		p, err := Compile(tt.pattern, WithSeparator(tt.separator))
		if err != nil {
			t.Fatalf("Compile(%q, %q): %v", tt.pattern, tt.separator, err)
		}
		if p.kind != tt.wantKind {
			t.Errorf("Compile(%q, %q) kind = %v, want %v", tt.pattern, tt.separator, p.kind, tt.wantKind)
		}
		switch p.kind {
		case matcherProgram:
			if len(p.program) == 0 || len(p.subtree) != int(p.words) ||
				len(p.epsilonMask) != int(p.words) || len(p.runeMask) != int(p.words) || len(p.boundaryMask) != int(p.words) {
				t.Errorf("Compile(%q, %q) selected program with incomplete state", tt.pattern, tt.separator)
			}
			if p.dfa != nil {
				t.Errorf("Compile(%q, %q) fallback retained a DFA", tt.pattern, tt.separator)
			}
		case matcherDFA:
			if p.dfa == nil || len(p.dfa.transitions) == 0 || len(p.dfa.subtree) != len(p.dfa.accept) {
				t.Errorf("Compile(%q, %q) selected an incomplete DFA", tt.pattern, tt.separator)
			}
			if len(p.program) != 0 || len(p.classes) != 0 || p.words != 0 || len(p.subtree) != 0 ||
				len(p.epsilonMask) != 0 || len(p.runeMask) != 0 || len(p.boundaryMask) != 0 {
				t.Errorf("Compile(%q, %q) DFA retained fallback state", tt.pattern, tt.separator)
			}
		default:
			if p.dfa != nil || len(p.program) != 0 || len(p.classes) != 0 || p.words != 0 || len(p.subtree) != 0 ||
				len(p.epsilonMask) != 0 || len(p.runeMask) != 0 || len(p.boundaryMask) != 0 {
				t.Errorf("Compile(%q, %q) specialization retained compiled state", tt.pattern, tt.separator)
			}
		}
		fallback, err := compileFallback(tt.pattern, tt.separator)
		if err != nil {
			t.Fatalf("compileFallback(%q, %q): %v", tt.pattern, tt.separator, err)
		}
		forEachByteString(alphabet, 5, func(input string) {
			if got, want := p.Match(input), fallback.matchProgram(input); got != want {
				t.Errorf("Compile(%q, %q).Match(%q) = %v, program = %v", tt.pattern, tt.separator, input, got, want)
			}
			if got, want := p.CanMatchInSubtree(input), fallback.canMatchSubtreeProgram(input); got != want {
				t.Errorf("Compile(%q, %q).CanMatchInSubtree(%q) = %v, program = %v", tt.pattern, tt.separator, input, got, want)
			}
		})
		for _, input := range []string{
			"src/main.go",
			"src/x/main.go",
			"src/",
			"src/x/",
			"foo",
			"foo/",
			"foo/x/",
			"prepost",
			"preXpost",
			"abaaba",
			"abaxaba",
			"λβω",
			"λόγος",
			"λόγος/",
			string([]byte{0xce}),
			"main.go",
			"a/b.go",
			"a/bλ",
			"aλb",
			"a*xb",
			"a?xb",
			`a\xb`,
			string(utf8.MaxRune),
			string([]byte{0xff, 0xfe}),
			string([]byte{'a', 0xff, 'x'}),
		} {
			if got, want := p.Match(input), fallback.matchProgram(input); got != want {
				t.Errorf("Compile(%q, %q).Match(%q) = %v, program = %v", tt.pattern, tt.separator, input, got, want)
			}
			if got, want := p.CanMatchInSubtree(input), fallback.canMatchSubtreeProgram(input); got != want {
				t.Errorf("Compile(%q, %q).CanMatchInSubtree(%q) = %v, program = %v", tt.pattern, tt.separator, input, got, want)
			}
		}
	}
}

func TestDeterminizationLimits(t *testing.T) {
	p, err := compileFallback("{alpha,beta}/**/[a-z]*.{go,mod}", defaultSeparator)
	if err != nil {
		t.Fatal(err)
	}
	full := determinize(p, defaultDFALimits())
	if full == nil {
		t.Fatal("representative pattern did not determinize")
	}
	exact := dfaLimits{states: len(full.accept), transitions: len(full.transitions)}
	if determinize(p, exact) == nil {
		t.Fatal("determinization failed at exact limits")
	}
	if determinize(p, dfaLimits{states: exact.states - 1, transitions: exact.transitions}) != nil {
		t.Fatal("determinization exceeded state limit")
	}
	if determinize(p, dfaLimits{states: exact.states, transitions: exact.transitions - 1}) != nil {
		t.Fatal("determinization exceeded transition limit")
	}
	// Dead transitions must map directly to state 0 (so DFA early-exit works
	// without allocating a non-zero sink state).
	if full.accept[0] || full.subtree[0] {
		t.Fatal("dead DFA state 0 must not accept or match subtrees")
	}
	if next := full.transitions[int(full.start)*int(full.stride)+int(full.ascii['z'])]; next != 0 {
		t.Fatalf("dead transition on 'z' mapped to row offset %d, want 0", next)
	}

	// Verify custom limits exceeding default stack-table bounds (> maxDFAStates)
	// and uint16 pre-multiplied row-offset ceiling (> 65536 transitions).
	wideProg, err := compileFallback(strings.Repeat("{,a}", maxDFAStates)+"b", defaultSeparator)
	if err != nil {
		t.Fatalf("compileFallback(wide): %v", err)
	}
	wideDFA := determinize(wideProg, dfaLimits{states: maxDFAStates + 16, transitions: maxDFATransitions})
	if wideDFA == nil {
		t.Fatal("determinize failed with custom states > maxDFAStates under uint16 transition ceiling")
	}
	widePat := &Pattern{source: wideProg.source, separator: wideProg.separator, kind: matcherDFA, dfa: wideDFA}
	if !widePat.Match(strings.Repeat("a", maxDFAStates)+"b") || widePat.Match("c") {
		t.Fatal("wide custom-limit DFA gave wrong match verdict")
	}
	// Construct a program whose stride*stateCount exceeds math.MaxUint16 when
	// limits.transitions exceeds 65536: determinize must refuse rather than wrap uint16.
	var disjointClass strings.Builder
	disjointClass.WriteByte('[')
	for i := 0; i < 64; i++ {
		disjointClass.WriteRune(rune(0x0100 + i*2))
	}
	disjointClass.WriteByte(']')
	overflowProg, err := compileFallback(strings.Repeat("{,a}", 550)+disjointClass.String(), defaultSeparator)
	if err != nil {
		t.Fatalf("compileFallback(overflow): %v", err)
	}
	if determinize(overflowProg, dfaLimits{states: 40000, transitions: 200000}) != nil {
		t.Fatal("determinize accepted custom limits exceeding uint16 row-offset range")
	}

	pattern := strings.Repeat("{,a}", maxDFAStates) + "b"
	selected, err := Compile(pattern)
	if err != nil {
		t.Fatalf("Compile(over DFA budget): %v", err)
	}
	if selected.kind != matcherProgram {
		t.Fatalf("Compile(over DFA budget) kind = %v, want program fallback", selected.kind)
	}
	if !selected.Match(strings.Repeat("a", maxDFAStates) + "b") {
		t.Fatal("program fallback rejected matching input")
	}
	if !selected.CanMatchInSubtree("") || !selected.CanMatchInSubtree("aaa") || selected.CanMatchInSubtree("c/") {
		t.Fatal("program fallback CanMatchInSubtree gave wrong verdict")
	}
}

func TestCharacterClassBinarySearchMatchesLinear(t *testing.T) {
	// Exercise >16 normalized ranges (both positive and negated, with single-rune
	// and multi-rune intervals separated by gaps so normalization keeps them disjoint).
	patterns := []string{
		"[a-bd-eg-hj-km-np-qs-tv-w0-13-46-79A-BD-EG-HJ-KM-NP-QS-TV-W]",
		"[!a-bd-eg-hj-km-np-qs-tv-w0-13-46-79A-BD-EG-HJ-KM-NP-QS-TV-W]",
	}
	for _, pat := range patterns {
		p, err := compileFallback(pat, defaultSeparator)
		if err != nil {
			t.Fatalf("compileFallback(%q): %v", pat, err)
		}
		if len(p.classes) != 1 || len(p.classes[0].ranges) <= 16 {
			t.Fatalf("compileFallback(%q): expected >16 normalized ranges, got %d", pat, len(p.classes[0].ranges))
		}
		class := p.classes[0]
		for r := rune(0); r < 128; r++ {
			linear := false
			for _, interval := range class.ranges {
				if r >= interval.lo && r <= interval.hi {
					linear = true
					break
				}
			}
			want := linear != class.negated
			if got := class.matches(r); got != want {
				t.Fatalf("%q class.matches(%q) = %v, linear = %v", pat, r, got, want)
			}
		}
		for _, r := range []rune{'λ', utf8.MaxRune} {
			want := class.negated
			if got := class.matches(r); got != want {
				t.Fatalf("%q class.matches(%q) = %v, want %v", pat, r, got, want)
			}
		}
	}
}

func TestProgramFallbackSubtreeOracle(t *testing.T) {
	// Force matcherProgram by compiling via compileFallback on non-trivial patterns
	// and checking CanMatchInSubtree against brute-force oracle for both '/' and '.'.
	for _, sep := range []rune{'/', '.'} {
		sepStr := string(sep)
		alphabet := []rune{'a', 'b', sep}
		var validRels []string
		forEachRuneString(alphabet, 4, func(s string) {
			if isValidSubtreeRel(s, sep) {
				validRels = append(validRels, s)
			}
		})
		for _, pat := range []string{"a" + sepStr + "**" + sepStr + "b", "{a,b}" + sepStr + "*", "[!a]" + sepStr + "b"} {
			p, err := compileFallback(pat, sep)
			if err != nil {
				t.Fatalf("compileFallback(%q, %q): %v", pat, sep, err)
			}
			forEachRuneString(alphabet, 3, func(prefix string) {
				want := false
				for _, rel := range validRels {
					if p.Match(prefix + rel) {
						want = true
						break
					}
				}
				if got := p.CanMatchInSubtree(prefix); got != want {
					t.Fatalf("fallback(%q, %q).CanMatchInSubtree(%q) = %v, oracle = %v", pat, sep, prefix, got, want)
				}
			})
		}
	}
}

func forEachRuneString(alphabet []rune, max int, fn func(string)) {
	var runes []rune
	var visit func(int)
	visit = func(remaining int) {
		fn(string(runes))
		if remaining == 0 {
			return
		}
		for _, r := range alphabet {
			runes = append(runes, r)
			visit(remaining - 1)
			runes = runes[:len(runes)-1]
		}
	}
	visit(max)
}

func isValidSubtreeRel(rel string, sep rune) bool {
	if rel == "" {
		return false
	}
	prevSep := true
	for _, r := range rel {
		if r == sep {
			if prevSep {
				return false
			}
			prevSep = true
		} else {
			prevSep = false
		}
	}
	return !prevSep
}

func forEachByteString(alphabet []byte, max int, fn func(string)) {
	var value []byte
	var visit func(int)
	visit = func(remaining int) {
		fn(string(value))
		if remaining == 0 {
			return
		}
		for _, b := range alphabet {
			value = append(value, b)
			visit(remaining - 1)
			value = value[:len(value)-1]
		}
	}
	visit(max)
}

func FuzzCompiledProgramInvariants(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	f.Add([]byte(strings.Repeat("\x00", MaxPatternBytes)))
	f.Fuzz(func(t *testing.T, data []byte) {
		pattern := generatedValidPattern(data)
		p, err := compileFallback(pattern, defaultSeparator)
		if err != nil {
			t.Fatalf("compileFallback generated valid pattern %q: %v", pattern, err)
		}
		assertProgramInvariants(t, p)
	})
}

func FuzzExecutionStrategiesMatch(f *testing.F) {
	f.Add("a/**/[a-z]*.{go,mod}", "a/x/main.go", uint8(0))
	f.Add("[a-z]*", "amz", uint8(4))
	f.Add("*", string([]byte{0xff}), uint8(9))
	separators := [...]rune{'/', '.', ':', '*', '?', '[', '{', ',', '}', utf8.RuneError, 0, utf8.MaxRune}
	f.Fuzz(func(t *testing.T, pattern, input string, selected uint8) {
		if len(pattern) > MaxPatternBytes {
			return
		}
		separator := separators[int(selected)%len(separators)]
		optimized, optimizedErr := Compile(pattern, WithSeparator(separator))
		fallback, fallbackErr := compileFallback(pattern, separator)
		if (optimizedErr == nil) != (fallbackErr == nil) {
			t.Fatalf("Compile(%q, %q) errors differ: optimized=%v fallback=%v", pattern, separator, optimizedErr, fallbackErr)
		}
		if optimizedErr != nil {
			return
		}
		gotMatch, wantMatch := optimized.Match(input), fallback.matchProgram(input)
		if gotMatch != wantMatch {
			t.Fatalf("Compile(%q, %q).Match(%q) = %v, fallback = %v", pattern, separator, input, gotMatch, wantMatch)
		}
		if got, want := optimized.CanMatchInSubtree(input), fallback.canMatchSubtreeProgram(input); got != want {
			t.Fatalf("Compile(%q, %q).CanMatchInSubtree(%q) = %v, fallback = %v", pattern, separator, input, got, want)
		}
		// Soundness check: if input matches, every prefix whose remainder is a valid
		// non-empty relative path (no empty segments) must return true from CanMatchInSubtree.
		if gotMatch {
			for i := range input {
				rel := input[i:]
				if utf8.ValidString(rel) && isValidSubtreeRel(rel, separator) {
					if !optimized.CanMatchInSubtree(input[:i]) {
						t.Fatalf("Compile(%q, %q).Match(%q) = true, but CanMatchInSubtree(%q) = false (rel=%q)",
							pattern, separator, input, input[:i], rel)
					}
				}
			}
		}
	})
}

func generatedValidPattern(data []byte) string {
	if len(data) > MaxPatternBytes {
		data = data[:MaxPatternBytes]
	}
	fragments := [...]string{
		"a",
		"?",
		"*",
		"[a-z]",
		"[!0-9]",
		`\*`,
		"{x,y}",
		"λ",
		"/**/",
		"{,q}",
		"[α-ω]",
	}
	var pattern strings.Builder
	pattern.Grow(min(len(data), MaxPatternBytes))
	for _, selector := range data {
		fragment := fragments[int(selector)%len(fragments)]
		if pattern.Len()+len(fragment) <= MaxPatternBytes {
			pattern.WriteString(fragment)
		}
	}
	return pattern.String()
}
