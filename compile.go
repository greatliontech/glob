package glob

import (
	"slices"
	"unicode/utf8"
)

type tokenKind uint8

const (
	tokenLiteral tokenKind = iota
	tokenAny
	tokenClass
	tokenStar
	tokenGlobstarCandidate
	tokenSeparator
)

type token struct {
	kind  tokenKind
	r     rune
	class uint16
}

type nodeKind uint8

const (
	nodeToken nodeKind = iota
	nodeFlatSequence
	nodeSequence
	nodeAlternative
)

type syntaxNode struct {
	kind  nodeKind
	token token
	// For nodeToken: [a, b) is the byte span in pattern.
	// For nodeSequence / nodeAlternative: [a, b) is the slice span in parser.children.
	// For nodeFlatSequence: [a, b) is the direct slice span in parser.nodes.
	a int32
	b int32
}

type interval struct {
	lo rune
	hi rune
}

type characterClass struct {
	negated bool
	ranges  []interval
}

func (c characterClass) matches(r rune) bool {
	found := false
	if len(c.ranges) <= 16 {
		for _, v := range c.ranges {
			if r < v.lo {
				break
			}
			if r <= v.hi {
				found = true
				break
			}
		}
	} else {
		lo, hi := 0, len(c.ranges)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if r <= c.ranges[mid].hi {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		found = lo < len(c.ranges) && r >= c.ranges[lo].lo
	}
	return found != c.negated
}

type parser struct {
	pattern   string
	separator rune
	pos       int
	hasEscape bool
	nodes     []syntaxNode
	children  []int32
	classes   []characterClass
}

func compile(pattern string, separator rune) (*Pattern, error) {
	return compilePattern(pattern, separator, true)
}

func compileFallback(pattern string, separator rune) (*Pattern, error) {
	return compilePattern(pattern, separator, false)
}

func compilePattern(pattern string, separator rune, allowSpecialization bool) (*Pattern, error) {
	if len(pattern) > MaxPatternBytes {
		return nil, compileError(MaxPatternBytes, "pattern exceeds 4096 bytes")
	}
	if offset := firstInvalidUTF8(pattern); offset >= 0 {
		return nil, compileError(offset, "pattern is not valid UTF-8")
	}

	p := parser{
		pattern:   pattern,
		separator: separator,
		nodes:     make([]syntaxNode, 0, len(pattern)+1),
	}
	root, stop, err := p.parseSequence(false)
	if err != nil {
		return nil, err
	}
	if stop != 0 {
		panic("glob: parser stopped at top level")
	}
	if allowSpecialization {
		fast := specialize(&p, root, separator)
		if fast.kind != matcherProgram {
			return &Pattern{
				source:    pattern,
				separator: separator,
				kind:      fast.kind,
				prefix:    fast.prefix,
				suffix:    fast.suffix,
			}, nil
		}
	}

	lex := make([]lexInstruction, 1, len(p.nodes)+1)
	lex[0] = lexInstruction{op: lexAccept}
	start := compileLex(&p, root, 0, &lex)
	program, programStart, accept := compileProgram(lex, start)

	words := (len(program) + 63) / 64
	masks := make([]uint64, 3*words)
	epsMask := masks[:words]
	runeMask := masks[words : 2*words]
	boundMask := masks[2*words : 3*words]
	for pc, in := range program {
		bit := uint64(1) << (uint(pc) & 63)
		w := pc >> 6
		switch in.op {
		case opJump, opSplit:
			epsMask[w] |= bit
		case opLiteral, opAny, opClass:
			runeMask[w] |= bit
		case opBoundary:
			boundMask[w] |= bit
		case opStar:
			epsMask[w] |= bit
			runeMask[w] |= bit
		case opGlobstarStart:
			epsMask[w] |= bit
			boundMask[w] |= bit
		case opGlobstarBody:
			epsMask[w] |= bit
			runeMask[w] |= bit
			boundMask[w] |= bit
		}
	}

	compiled := &Pattern{
		source:       pattern,
		separator:    separator,
		start:        uint16(programStart),
		accept:       uint16(accept),
		words:        uint16(words),
		program:      program,
		classes:      p.classes,
		epsilonMask:  epsMask,
		runeMask:     runeMask,
		boundaryMask: boundMask,
	}
	if allowSpecialization {
		if dfa := determinize(compiled, defaultDFALimits()); dfa != nil {
			return &Pattern{
				source:    pattern,
				separator: separator,
				kind:      matcherDFA,
				dfa:       dfa,
			}, nil
		}
	}
	compiled.subtree = computeProgramSubtree(compiled)
	return compiled, nil
}

func firstInvalidUTF8(s string) int {
	for offset := 0; offset < len(s); {
		if s[offset] < utf8.RuneSelf {
			offset++
			continue
		}
		r, width := utf8.DecodeRuneInString(s[offset:])
		if r == utf8.RuneError && width == 1 {
			return offset
		}
		offset += width
	}
	return -1
}

func compileError(offset int, message string) error {
	return &CompileError{Offset: offset, Message: message}
}

func (p *parser) addToken(t token, start, end int) int32 {
	idx := int32(len(p.nodes))
	p.nodes = append(p.nodes, syntaxNode{
		kind:  nodeToken,
		token: t,
		a:     int32(start),
		b:     int32(end),
	})
	return idx
}

func (p *parser) addContainer(kind nodeKind, items []int32) int32 {
	start := int32(len(p.children))
	p.children = append(p.children, items...)
	end := int32(len(p.children))
	idx := int32(len(p.nodes))
	p.nodes = append(p.nodes, syntaxNode{
		kind: kind,
		a:    start,
		b:    end,
	})
	return idx
}

func (p *parser) parseSequence(inGroup bool) (int32, rune, error) {
	// Fast path for sequences without nested groups: append token nodes
	// directly to p.nodes with zero p.children allocation. If a '{' group is
	// encountered, materialize the already-parsed token indices into children.
	flat := !inGroup
	flatStart := int32(len(p.nodes))
	var localBuf [32]int32
	children := localBuf[:0]
	addChild := func(idx int32) {
		if !flat {
			children = append(children, idx)
		}
	}
	for p.pos < len(p.pattern) {
		offset := p.pos
		var r rune
		var width int
		if b := p.pattern[p.pos]; b < utf8.RuneSelf {
			r = rune(b)
			width = 1
		} else {
			r, width = utf8.DecodeRuneInString(p.pattern[p.pos:])
		}

		if inGroup && (r == ',' || r == '}') {
			return p.addContainer(nodeSequence, children), r, nil
		}

		switch r {
		case '\\':
			p.hasEscape = true
			p.pos += width
			if p.pos == len(p.pattern) {
				return 0, 0, compileError(offset, "trailing escape")
			}
			var escaped rune
			var escapedWidth int
			if b := p.pattern[p.pos]; b < utf8.RuneSelf {
				escaped = rune(b)
				escapedWidth = 1
			} else {
				escaped, escapedWidth = utf8.DecodeRuneInString(p.pattern[p.pos:])
			}
			p.pos += escapedWidth
			if escaped == p.separator {
				addChild(p.addToken(token{kind: tokenSeparator}, offset, p.pos))
			} else {
				addChild(p.addToken(token{kind: tokenLiteral, r: escaped}, offset, p.pos))
			}

		case '[':
			n, err := p.parseClass()
			if err != nil {
				return 0, 0, err
			}
			addChild(n)

		case '*':
			count := 0
			for p.pos < len(p.pattern) && p.pattern[p.pos] == '*' {
				p.pos++
				count++
			}
			kind := tokenStar
			if count == 2 {
				kind = tokenGlobstarCandidate
			}
			addChild(p.addToken(token{kind: kind}, offset, p.pos))

		case '?':
			p.pos += width
			addChild(p.addToken(token{kind: tokenAny}, offset, p.pos))

		case '{':
			if flat {
				flat = false
				for i := flatStart; i < int32(len(p.nodes)); i++ {
					children = append(children, i)
				}
			}
			n, err := p.parseGroup()
			if err != nil {
				return 0, 0, err
			}
			children = append(children, n)

		case '}':
			if r != p.separator {
				return 0, 0, compileError(offset, "unmatched closing brace")
			}
			p.pos += width
			addChild(p.addToken(token{kind: tokenSeparator}, offset, p.pos))

		case ',':
			p.pos += width
			if r == p.separator {
				addChild(p.addToken(token{kind: tokenSeparator}, offset, p.pos))
			} else {
				addChild(p.addToken(token{kind: tokenLiteral, r: r}, offset, p.pos))
			}

		default:
			p.pos += width
			if r == p.separator {
				addChild(p.addToken(token{kind: tokenSeparator}, offset, p.pos))
			} else {
				addChild(p.addToken(token{kind: tokenLiteral, r: r}, offset, p.pos))
			}
		}
	}
	if inGroup {
		return p.addContainer(nodeSequence, children), 0, compileError(len(p.pattern), "unclosed alternative group")
	}
	if flat {
		flatEnd := int32(len(p.nodes))
		idx := flatEnd
		p.nodes = append(p.nodes, syntaxNode{kind: nodeFlatSequence, a: flatStart, b: flatEnd})
		return idx, 0, nil
	}
	return p.addContainer(nodeSequence, children), 0, nil
}

func (p *parser) parseGroup() (int32, error) {
	open := p.pos
	p.pos++
	var altBuf [8]int32
	alternatives := altBuf[:0]
	commas := 0
	for {
		alternative, stop, err := p.parseSequence(true)
		if err != nil {
			return 0, err
		}
		alternatives = append(alternatives, alternative)
		switch stop {
		case ',':
			commas++
			p.pos++
		case '}':
			p.pos++
			if commas == 0 {
				return 0, compileError(open, "alternative group requires a comma")
			}
			return p.addContainer(nodeAlternative, alternatives), nil
		default:
			return 0, compileError(open, "unclosed alternative group")
		}
	}
}

type classToken struct {
	r      rune
	hyphen bool
	offset int
}

func (p *parser) parseClass() (int32, error) {
	open := p.pos
	p.pos++
	negated := false
	if p.pos < len(p.pattern) && p.pattern[p.pos] == '!' {
		negated = true
		p.pos++
	}

	var tokBuf [16]classToken
	tokens := tokBuf[:0]
	closed := false
	for p.pos < len(p.pattern) {
		offset := p.pos
		var r rune
		var width int
		if b := p.pattern[p.pos]; b < utf8.RuneSelf {
			r = rune(b)
			width = 1
		} else {
			r, width = utf8.DecodeRuneInString(p.pattern[p.pos:])
		}
		if r == '\\' {
			p.pos += width
			if p.pos == len(p.pattern) {
				return 0, compileError(offset, "trailing escape in character class")
			}
			r, width = utf8.DecodeRuneInString(p.pattern[p.pos:])
			p.pos += width
			tokens = append(tokens, classToken{r: r, offset: offset})
			continue
		}
		if r == ']' {
			if len(tokens) == 0 {
				p.pos += width
				tokens = append(tokens, classToken{r: r, offset: offset})
				continue
			}
			p.pos += width
			closed = true
			break
		}
		p.pos += width
		tokens = append(tokens, classToken{r: r, hyphen: r == '-', offset: offset})
	}
	if !closed {
		return 0, compileError(open, "unclosed character class")
	}
	if len(tokens) == 0 {
		return 0, compileError(open, "empty character class")
	}

	var opBuf [16]bool
	var usedBuf [16]bool
	var operators, used []bool
	if len(tokens) <= len(opBuf) {
		operators = opBuf[:len(tokens)]
		used = usedBuf[:len(tokens)]
	} else {
		operators = make([]bool, len(tokens))
		used = make([]bool, len(tokens))
	}
	for i, t := range tokens {
		operators[i] = t.hyphen && i != 0 && i != len(tokens)-1
	}
	ranges := make([]interval, 0, len(tokens))
	for i, operator := range operators {
		if !operator {
			continue
		}
		if operators[i-1] || operators[i+1] || used[i-1] || used[i+1] {
			return 0, compileError(tokens[i].offset, "malformed character range")
		}
		lo, hi := tokens[i-1].r, tokens[i+1].r
		if lo == p.separator || hi == p.separator {
			return 0, compileError(tokens[i].offset, "separator is a character range endpoint")
		}
		if hi < lo {
			return 0, compileError(tokens[i].offset, "descending character range")
		}
		used[i-1], used[i], used[i+1] = true, true, true
		ranges = append(ranges, interval{lo: lo, hi: hi})
	}
	for i, t := range tokens {
		if used[i] {
			continue
		}
		if operators[i] {
			return 0, compileError(t.offset, "malformed character range")
		}
		if t.r == p.separator {
			return 0, compileError(t.offset, "separator is a character class member")
		}
		ranges = append(ranges, interval{lo: t.r, hi: t.r})
	}

	if len(ranges) > 1 {
		slices.SortFunc(ranges, func(a, b interval) int {
			if a.lo < b.lo {
				return -1
			}
			if a.lo > b.lo {
				return 1
			}
			if a.hi < b.hi {
				return -1
			}
			if a.hi > b.hi {
				return 1
			}
			return 0
		})
	}
	merged := ranges[:0]
	for _, v := range ranges {
		if len(merged) == 0 || v.lo > merged[len(merged)-1].hi+1 {
			merged = append(merged, v)
			continue
		}
		if v.hi > merged[len(merged)-1].hi {
			merged[len(merged)-1].hi = v.hi
		}
	}

	class := len(p.classes)
	if class > int(^uint16(0)) {
		panic("glob: character class bound exceeded")
	}
	p.classes = append(p.classes, characterClass{negated: negated, ranges: merged})
	return p.addToken(token{kind: tokenClass, class: uint16(class)}, open, p.pos), nil
}

type lexOpcode uint8

const (
	lexToken lexOpcode = iota
	lexSplit
	lexAccept
)

type lexInstruction struct {
	op       lexOpcode
	token    token
	out, alt int
}

func compileLex(p *parser, nodeIdx int32, next int, program *[]lexInstruction) int {
	n := p.nodes[nodeIdx]
	switch n.kind {
	case nodeToken:
		pc := len(*program)
		*program = append(*program, lexInstruction{op: lexToken, token: n.token, out: next})
		return pc
	case nodeFlatSequence:
		start := next
		for i := n.b - 1; i >= n.a; i-- {
			start = compileLex(p, i, start, program)
		}
		return start
	case nodeSequence:
		start := next
		children := p.children[n.a:n.b]
		for i := len(children) - 1; i >= 0; i-- {
			start = compileLex(p, children[i], start, program)
		}
		return start
	case nodeAlternative:
		children := p.children[n.a:n.b]
		var startBuf [8]int
		var starts []int
		if len(children) <= len(startBuf) {
			starts = startBuf[:len(children)]
		} else {
			starts = make([]int, len(children))
		}
		for i, child := range children {
			starts[i] = compileLex(p, child, next, program)
		}
		start := starts[len(starts)-1]
		for i := len(starts) - 2; i >= 0; i-- {
			pc := len(*program)
			*program = append(*program, lexInstruction{op: lexSplit, out: starts[i], alt: start})
			start = pc
		}
		return start
	default:
		panic("glob: unknown syntax node")
	}
}

type componentState uint8

const (
	componentEmpty componentState = iota
	componentCandidate
	componentOrdinary
	componentStateCount
)

type semanticKind uint8

const (
	semanticLiteral semanticKind = iota
	semanticAny
	semanticClass
	semanticBoundary
	semanticStar
	semanticGlobstar
)

type semanticToken struct {
	kind  semanticKind
	r     rune
	class uint16
}

func transduce(t token, state componentState) ([3]semanticToken, int, componentState) {
	var out [3]semanticToken
	atom := func(kind semanticKind) semanticToken {
		return semanticToken{kind: kind, r: t.r, class: t.class}
	}
	switch t.kind {
	case tokenLiteral, tokenAny, tokenClass:
		kind := semanticLiteral
		if t.kind == tokenAny {
			kind = semanticAny
		} else if t.kind == tokenClass {
			kind = semanticClass
		}
		switch state {
		case componentEmpty:
			out[0], out[1] = atom(semanticBoundary), atom(kind)
			return out, 2, componentOrdinary
		case componentCandidate:
			out[0], out[1], out[2] = atom(semanticBoundary), atom(semanticStar), atom(kind)
			return out, 3, componentOrdinary
		default:
			out[0] = atom(kind)
			return out, 1, componentOrdinary
		}

	case tokenStar:
		if state == componentOrdinary {
			out[0] = atom(semanticStar)
			return out, 1, componentOrdinary
		}
		out[0], out[1] = atom(semanticBoundary), atom(semanticStar)
		return out, 2, componentOrdinary

	case tokenGlobstarCandidate:
		switch state {
		case componentEmpty:
			return out, 0, componentCandidate
		case componentCandidate:
			out[0], out[1] = atom(semanticBoundary), atom(semanticStar)
			return out, 2, componentOrdinary
		default:
			out[0] = atom(semanticStar)
			return out, 1, componentOrdinary
		}

	case tokenSeparator:
		switch state {
		case componentEmpty:
			out[0] = atom(semanticBoundary)
			return out, 1, componentEmpty
		case componentCandidate:
			out[0] = atom(semanticGlobstar)
			return out, 1, componentEmpty
		default:
			return out, 0, componentEmpty
		}
	default:
		panic("glob: unknown token")
	}
}

func finishTransduction(state componentState) ([3]semanticToken, int) {
	var out [3]semanticToken
	switch state {
	case componentEmpty:
		out[0].kind, out[1].kind = semanticBoundary, semanticBoundary
		return out, 2
	case componentCandidate:
		out[0].kind, out[1].kind = semanticGlobstar, semanticBoundary
		return out, 2
	default:
		out[0].kind = semanticBoundary
		return out, 1
	}
}

type opcode uint8

const (
	opJump opcode = iota
	opSplit
	opLiteral
	opAny
	opClass
	opBoundary
	opStar
	opGlobstarStart
	opGlobstarBody
	opAccept
)

type instruction struct {
	op       opcode
	out, alt uint16
	r        rune
	class    uint16
}

const maxProgramStates = 9*MaxPatternBytes + 10

func compileProgram(lex []lexInstruction, lexStart int) ([]instruction, int, int) {
	productCount := len(lex) * int(componentStateCount)
	program := make([]instruction, productCount, productCount*2+4)
	accept := len(program)
	program = append(program, instruction{op: opAccept})

	product := func(pc int, state componentState) int {
		return pc*int(componentStateCount) + int(state)
	}
	for pc, in := range lex {
		for state := componentEmpty; state < componentStateCount; state++ {
			at := product(pc, state)
			switch in.op {
			case lexSplit:
				program[at] = instruction{
					op:  opSplit,
					out: checkedIndex(product(in.out, state)),
					alt: checkedIndex(product(in.alt, state)),
				}
			case lexToken:
				semantic, n, nextState := transduce(in.token, state)
				destination := product(in.out, nextState)
				start := appendSemantic(program, semantic[:n], destination)
				program = start.program
				program[at] = instruction{op: opJump, out: checkedIndex(start.start)}
			case lexAccept:
				semantic, n := finishTransduction(state)
				start := appendSemantic(program, semantic[:n], accept)
				program = start.program
				program[at] = instruction{op: opJump, out: checkedIndex(start.start)}
			}
		}
	}
	if len(program) > maxProgramStates {
		panic("glob: compiler exceeded proved program bound")
	}
	compacted, start, accept := pruneAndCompact(program, product(lexStart, componentEmpty), accept)
	return orderByEpsilon(compacted, start, accept)
}

// pruneAndCompact contracts opJump chains and drops states unreachable from
// start before topological ordering, reducing NFA state counts (often 3x-6x on
// patterns without separators or globstars) while preserving exact semantics.
func pruneAndCompact(program []instruction, start, accept int) ([]instruction, int, int) {
	n := len(program)
	resolved := make([]int32, n)
	for i := range resolved {
		resolved[i] = -1
	}
	var chainBuf [16]int32
	chain := chainBuf[:0]
	resolve := func(pc int) int {
		cur := pc
		chain = chain[:0]
		for {
			if r := resolved[cur]; r >= 0 {
				for _, node := range chain {
					resolved[node] = r
				}
				return int(r)
			}
			if program[cur].op != opJump {
				r := int32(cur)
				resolved[cur] = r
				for _, node := range chain {
					resolved[node] = r
				}
				return cur
			}
			chain = append(chain, int32(cur))
			cur = int(program[cur].out)
		}
	}

	start = resolve(start)
	accept = resolve(accept)

	reachable := make([]bool, n)
	queue := make([]int32, 0, min(n, 64))
	visit := func(pc int) {
		pc = resolve(pc)
		if !reachable[pc] {
			reachable[pc] = true
			queue = append(queue, int32(pc))
		}
	}
	visit(start)
	for head := 0; head < len(queue); head++ {
		pc := int(queue[head])
		in := program[pc]
		switch in.op {
		case opLiteral, opAny, opClass, opBoundary, opStar, opGlobstarBody:
			visit(int(in.out))
		case opSplit, opGlobstarStart:
			visit(int(in.out))
			visit(int(in.alt))
		}
	}
	if !reachable[accept] {
		reachable[accept] = true
		queue = append(queue, int32(accept))
	}

	remap := make([]uint16, n)
	compacted := make([]instruction, len(queue))
	for i, old := range queue {
		remap[old] = checkedIndex(i)
	}
	for i, old := range queue {
		in := program[old]
		switch in.op {
		case opLiteral, opAny, opClass, opBoundary, opStar, opGlobstarBody:
			in.out = remap[resolve(int(in.out))]
		case opSplit, opGlobstarStart:
			in.out = remap[resolve(int(in.out))]
			in.alt = remap[resolve(int(in.alt))]
		}
		compacted[i] = in
	}
	return compacted, int(remap[start]), int(remap[accept])
}

type semanticAppend struct {
	program []instruction
	start   int
}

func appendSemantic(program []instruction, tokens []semanticToken, destination int) semanticAppend {
	start := destination
	for i := len(tokens) - 1; i >= 0; i-- {
		t := tokens[i]
		switch t.kind {
		case semanticLiteral:
			start = len(program)
			program = append(program, instruction{op: opLiteral, out: checkedIndex(destination), r: t.r})
		case semanticAny:
			start = len(program)
			program = append(program, instruction{op: opAny, out: checkedIndex(destination)})
		case semanticClass:
			start = len(program)
			program = append(program, instruction{op: opClass, out: checkedIndex(destination), class: t.class})
		case semanticBoundary:
			start = len(program)
			program = append(program, instruction{op: opBoundary, out: checkedIndex(destination)})
		case semanticStar:
			start = len(program)
			program = append(program, instruction{op: opStar, out: checkedIndex(destination)})
		case semanticGlobstar:
			body := len(program)
			program = append(program, instruction{op: opGlobstarBody, out: checkedIndex(destination)})
			start = len(program)
			program = append(program, instruction{
				op:  opGlobstarStart,
				out: checkedIndex(destination),
				alt: checkedIndex(body),
			})
		}
		destination = start
	}
	return semanticAppend{program: program, start: start}
}

func checkedIndex(i int) uint16 {
	if i < 0 || i > int(^uint16(0)) {
		panic("glob: program index overflow")
	}
	return uint16(i)
}

func orderByEpsilon(program []instruction, start, accept int) ([]instruction, int, int) {
	n := len(program)
	indegree := make([]int32, n)
	for _, in := range program {
		targets, count := epsilonTargets(in)
		for i := range count {
			indegree[targets[i]]++
		}
	}
	// BFS queue doubles as the emitted topological order.
	order := make([]int32, 0, n)
	for pc, degree := range indegree {
		if degree == 0 {
			order = append(order, int32(pc))
		}
	}
	for head := 0; head < len(order); head++ {
		pc := int(order[head])
		targets, count := epsilonTargets(program[pc])
		for i := range count {
			target := targets[i]
			indegree[target]--
			if indegree[target] == 0 {
				order = append(order, int32(target))
			}
		}
	}
	if len(order) != n {
		panic("glob: epsilon graph contains a cycle")
	}

	remap := make([]uint16, n)
	for next, old := range order {
		remap[old] = checkedIndex(next)
	}
	ordered := make([]instruction, n)
	for next, old := range order {
		in := program[old]
		switch in.op {
		case opJump, opLiteral, opAny, opClass, opBoundary, opStar, opGlobstarBody:
			in.out = remap[in.out]
		case opSplit, opGlobstarStart:
			in.out = remap[in.out]
			in.alt = remap[in.alt]
		}
		ordered[next] = in
	}
	return ordered, int(remap[start]), int(remap[accept])
}

func epsilonTargets(in instruction) ([2]int, int) {
	switch in.op {
	case opJump, opStar, opGlobstarStart, opGlobstarBody:
		return [2]int{int(in.out)}, 1
	case opSplit:
		return [2]int{int(in.out), int(in.alt)}, 2
	default:
		return [2]int{}, 0
	}
}
