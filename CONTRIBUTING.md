# Contributing to `glob`

Thank you for your interest in contributing to `glob`.

## Contract First

Observable matching semantics, syntax rules, error contracts, and complexity
bounds are specified in [`docs/specs/glob.md`](docs/specs/glob.md). Design and
implementation internals are documented in
[`docs/architecture.md`](docs/architecture.md). Behavior changes must keep the
spec and tests synchronized.

## Development Workflow

Run formatting, cross-OS vetting, race-enabled tests, and fuzz smoke tests
before opening a pull request:

```sh
gofmt -l .
for os in linux darwin freebsd windows; do
  GOOS=$os CGO_ENABLED=0 go vet ./...
done
go test -race -count=1 ./...
go test -run='^$' -fuzz='^FuzzExecutionStrategiesMatch$' -fuzztime=10s .
go test -run='^$' -fuzz='^FuzzQuoteExact$' -fuzztime=10s .
```

## Guidelines

- Keep `glob` free of third-party dependencies (Go standard library only).
- Preserve zero heap allocations for `Pattern.Match`,
  `Pattern.CanMatchInSubtree`, and plain-string `Quote` calls.
- Avoid mutable package-level variables in production code.
- Include differential tests (against `compileFallback` and `regexp` oracles)
  and regression tests for any compiler, matcher, or subtree-pruning change.
- Use [Conventional Commits](https://www.conventionalcommits.org/) (`fix:` and
  `perf:` for patches, `feat:` for minor versions, `docs:`, `test:`,
  `refactor:`, `chore:`).
