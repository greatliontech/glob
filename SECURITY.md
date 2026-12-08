# Security Policy

## Reporting a Vulnerability

Please do **not** report security vulnerabilities (such as ReDoS / complexity
bound bypasses, panics on untrusted patterns or inputs, or matching-policy
bypasses) through public GitHub issues.

Report vulnerabilities privately through GitHub's
[Private Vulnerability Reporting](https://github.com/greatliontech/glob/security/advisories/new)
for this repository. Include:

- The affected commit or version tag
- The triggering pattern, separator configuration, and input (or fuzz corpus)
- Observed behavior versus the contract in [`docs/specs/glob.md`](docs/specs/glob.md)

## Security Boundaries

- `glob` compiles untrusted patterns up to `MaxPatternBytes` (4,096 bytes) in
  bounded time and memory and matches arbitrary byte strings in guaranteed
  `O(N * M)` time (linear in input length for a compiled pattern) with zero
  heap allocations.
- `glob` performs no filesystem access, path cleaning, symlink resolution, or
  case folding. Callers enforcing path confinement or access control must
  canonicalize paths before matching.
- Untrusted literal text interpolated into a pattern outside character classes
  must be escaped with `glob.Quote`.
