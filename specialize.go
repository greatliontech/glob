package glob

import (
	"strings"
	"unicode/utf8"
)

type matcherKind uint8

const (
	matcherProgram matcherKind = iota
	matcherDFA
	matcherLiteral
	matcherAll
	matcherSingleStar
	matcherRecursiveSuffix
)

type specialization struct {
	kind   matcherKind
	prefix string
	suffix string
}

func specialize(p *parser, rootIdx int32, separator rune) specialization {
	root := p.nodes[rootIdx]
	// Any pattern containing an alternative group uses nodeSequence and cannot
	// be specialized, while flat sequences contain exclusively token nodes.
	if root.kind != nodeFlatSequence {
		return specialization{}
	}
	nodes := p.nodes[root.a:root.b]

	if len(nodes) == 1 && nodes[0].token.kind == tokenGlobstarCandidate {
		return specialization{kind: matcherAll}
	}
	if recursive, ok := specializeRecursiveSuffix(p, nodes, separator); ok {
		return recursive
	}
	if separator == utf8.RuneError {
		return specialization{}
	}

	star := -1
	for i := range nodes {
		t := nodes[i].token
		switch t.kind {
		case tokenStar:
			if star >= 0 {
				return specialization{}
			}
			star = i
		case tokenLiteral:
			if t.r == utf8.RuneError {
				return specialization{}
			}
		case tokenSeparator:
		default:
			return specialization{}
		}
	}

	if star < 0 {
		literal, ok := literalTokens(p, nodes, separator)
		if !ok {
			return specialization{}
		}
		return specialization{kind: matcherLiteral, prefix: literal}
	}
	prefix, ok := literalTokens(p, nodes[:star], separator)
	if !ok {
		return specialization{}
	}
	suffix, ok := literalTokens(p, nodes[star+1:], separator)
	if !ok {
		return specialization{}
	}
	return specialization{kind: matcherSingleStar, prefix: prefix, suffix: suffix}
}

func specializeRecursiveSuffix(p *parser, nodes []syntaxNode, separator rune) (specialization, bool) {
	if len(nodes) < 3 ||
		nodes[0].token.kind != tokenGlobstarCandidate ||
		nodes[1].token.kind != tokenSeparator ||
		nodes[2].token.kind != tokenStar {
		return specialization{}, false
	}
	tail := nodes[3:]
	for i := range tail {
		t := tail[i].token
		if t.kind != tokenLiteral || t.r == utf8.RuneError {
			return specialization{}, false
		}
	}
	if len(tail) == 0 {
		return specialization{kind: matcherRecursiveSuffix}, true
	}
	if !p.hasEscape {
		start := tail[0].a
		end := tail[len(tail)-1].b
		return specialization{kind: matcherRecursiveSuffix, suffix: p.pattern[start:end]}, true
	}
	var suffix strings.Builder
	suffix.Grow(len(tail))
	for i := range tail {
		suffix.WriteRune(tail[i].token.r)
	}
	return specialization{kind: matcherRecursiveSuffix, suffix: suffix.String()}, true
}

func literalTokens(p *parser, nodes []syntaxNode, separator rune) (string, bool) {
	if len(nodes) == 0 {
		return "", true
	}
	for i := range nodes {
		switch nodes[i].token.kind {
		case tokenLiteral, tokenSeparator:
		default:
			return "", false
		}
	}
	if !p.hasEscape {
		start := nodes[0].a
		end := nodes[len(nodes)-1].b
		return p.pattern[start:end], true
	}
	var literal strings.Builder
	literal.Grow(len(nodes))
	for i := range nodes {
		t := nodes[i].token
		if t.kind == tokenSeparator {
			literal.WriteRune(separator)
		} else {
			literal.WriteRune(t.r)
		}
	}
	return literal.String(), true
}
