# Architecture

`glob` is a zero-dependency, single-package Go library that compiles path-aware
glob patterns into immutable automata with guaranteed worst-case bounds and
zero-allocation matching.

## Compilation Pipeline

Every `Compile` call validates the entire pattern upfront (UTF-8 validity,
`MaxPatternBytes = 4096` byte budget, valid Unicode scalar separator, and full
syntax) and compiles through five stages:

1. **Parsing into a flat AST arena (`compile.go`):** Parses literals, `?`, `*`,
   sorted and merged character classes `[...]` / `[!...]`, and arbitrarily
   nested brace groups `{a,b}` into a value-slice arena (`nodes []syntaxNode`
   and `children []int32`, with a `nodeFlatSequence` fast path that skips
   `children` allocations for ungrouped patterns) without recursion depth
   amplification beyond the source length.
2. **Specialization check (`specialize.go`):** Before constructing an NFA or
   DFA, inspects flat non-brace, non-class shapes and lowers them directly to
   constant-memory fast paths (`matcherLiteral`, `matcherAll`,
   `matcherSingleStar`, `matcherRecursiveSuffix`) when exact under the
   configured separator and UTF-8 replacement decoding, slicing literals,
   prefixes, and suffixes directly from the pattern string when the pattern
   contains no escapes.
3. **Lexical DAG and 3-state component transducer (`compile.go`):** During
   parsing, only contiguous runs of exactly two unescaped stars are tokenized as
   `tokenGlobstarCandidate`, while single stars, runs of three or more stars
   (`***`), and brace-split stars (`*{*,x}`) become ordinary `tokenStar` nodes.
   The compiler lowers the AST into an acyclic lexical graph and takes its
   product with a 3-state component-position transducer (`componentEmpty`,
   `componentCandidate`, `componentOrdinary`). That product promotes
   `componentCandidate` to `semanticGlobstar` only when `**` fills an entire
   path component between separators or pattern boundaries, and demotes
   mixed-component forms such as `pre**post`, `**post`, or `{**,x}y` to ordinary
   stars without backtracking.
4. **Compaction and topological epsilon ordering (`compile.go`):**
   `pruneAndCompact` contracts `opJump` chains iteratively with path
   compression and drops unreachable states, typically shrinking NFA state
   counts 3x to 6x. `orderByEpsilon` then topologically sorts all epsilon
   transitions (`opJump`, `opSplit`, `opStar`, `opGlobstarStart`,
   `opGlobstarBody`) into strictly forward PC order so epsilon closure runs in
   one linear pass over bitset words without a worklist stack.
5. **Bounded DFA construction with Thompson NFA fallback (`dfa.go`):** Computes
   disjoint Unicode rune equivalence classes (excluding surrogates and the
   separator, which occupies symbol `0`) and builds a deterministic subset
   automaton using deterministic FNV-1a open-chained state interning, capped at
   `256` states and `65,536` transitions. Patterns within budget populate a
   128-entry ASCII symbol table (`d.ascii`), pre-multiply non-zero transition
   targets by stride for multiplication-free stepping with an exact reciprocal
   for final state lookup, and discard their NFA instructions. Patterns
   exceeding budget keep the compacted NFA (`matcherProgram`) plus compact
   compile-time opcode bitmasks (`epsilonMask`, `runeMask`, `boundaryMask`) as
   an exact fallback.

## Execution Strategies & Allocation Guarantees

| Strategy | Trigger | Runtime Cost | Working Memory |
| --- | --- | --- | --- |
| `matcherLiteral` | Plain literal path | `O(N)` string equality | `O(1)` |
| `matcherAll` | Bare `**` | `O(1)` | `O(1)` |
| `matcherSingleStar` | Single `*` without `?`, `**`, classes, or braces | `O(N)` prefix/suffix/separator scan | `O(1)` |
| `matcherRecursiveSuffix` | `**/*<suffix>` without separator in suffix | `O(len(suffix))` | `O(1)` |
| `matcherDFA` | General patterns within 256 states / 65,536 transitions | `O(N)` table step with ASCII byte fast path | `O(1)` |
| `matcherProgram` | General patterns exceeding DFA budget | `O(N * M)` Thompson bitset simulation | Tiered stack arrays (`<=8`, `<=64`, `<=577` `uint64` words) |

All six strategies allocate zero bytes on the heap during `Match` and
`CanMatchInSubtree`. Character classes with more than 16 normalized ranges use
binary search rather than linear scans.

## Subtree Pruning (`CanMatchInSubtree`)

`CanMatchInSubtree(childPrefix)` decides whether any valid non-empty relative
file path `rel` (one or more non-empty components separated by `separator`)
satisfies `Match(childPrefix + rel)`:

- For specialized matchers, `matcherAll` and `matcherRecursiveSuffix` answer in
  `O(1)`, `matcherLiteral` checks prefix equality and remaining relative-path
  validity in `O(len(pattern))`, and `matcherSingleStar` runs direct prefix,
  separator, and suffix-alignment checks bounded by `O(N * M)` (linear in
  `len(childPrefix)` for a fixed pattern).
- For `matcherDFA`, `computeDFASubtree` performs a reverse reachability fixed
  point at compile time over the DFA graph (distinguishing states that can reach
  an accepting state via a valid non-empty relative path without empty
  segments). Runtime queries step `advanceDFA(childPrefix)` to a pre-multiplied
  row offset, recover the final state via `d.strideRecip`, and index
  `d.subtree[state]`.
- For `matcherProgram`, compile-time reverse reachability computes a bitset
  `p.subtree` of NFA states that can reach `accept` via a valid relative suffix,
  and runtime queries intersect the active state set after `childPrefix` with
  `p.subtree`.

## Byte-Preserving Quoting (`Quote`)

`Quote` scans raw bytes rather than decoding UTF-8 runes. Because all eight
glob metacharacters (`\`, `*`, `?`, `[`, `]`, `{`, `}`, `,`) are ASCII
(`< 0x80`), continuation and lead bytes of multi-byte UTF-8 sequences are never
altered. Plain inputs return the original string with zero allocations, every
output satisfies `len(Quote(s)) <= 2*len(s)`, and invalid UTF-8 inputs remain
invalid so `Compile` rejects them instead of silently turning invalid bytes
into `U+FFFD`.

## Key Design Decisions

- **No backtracking:** Backtracking glob matchers exhibit exponential runtime
  on adversarial patterns such as `a/**/**/**/**/b` or `*a*a*a*a*a*a*b`. The
  bounded DFA plus Thompson bitset NFA guarantees linear time in input length
  for every compiled pattern.
- **No implicit `os.PathSeparator`:** Patterns use `/` by default on every OS
  so config files and rules behave identically across Linux, macOS, and
  Windows. Callers matching native Windows paths explicitly convert with
  `filepath.ToSlash` or configure `WithSeparator('\\')`.
- **Whole-input semantics and explicit errors:** Every malformed construct,
  invalid UTF-8 byte in a pattern, or oversized pattern fails deterministically
  at compile time with `*CompileError`.
