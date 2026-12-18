# Security Policy

owl parses untrusted documents in-process. Robustness against malformed input, resource
exhaustion and unintended side effects is a core design goal.

## Reporting a vulnerability

Please report security issues privately through GitHub's **Security → Report a
vulnerability** (private security advisory) on this repository. Do not open a public
issue containing a proof-of-concept or details that could be abused before a fix is
available.

Include the affected version/commit, input file if possible, and a description of the
impact.

## Scope

In scope:

- Parser crashes, panics or infinite loops on malformed input.
- Resource exhaustion beyond documented limits (decompression bombs, deeply nested
  structures, oversized tables/output).
- Path traversal or unintended file writes (the library writes no files unless the
  caller supplies a `ResourceStore`/media directory).
- Execution of embedded scripts, macros or external processes (owl is designed not to
  execute any).
- Incorrect handling of encryption/password-protected documents.

Out of scope:

- Rendering fidelity differences or degraded color management (see
  [docs/formats.md](docs/formats.md#deliberate-boundaries)).
- Vulnerabilities in external model weights or optional third-party dependencies; report
  those upstream (see [NOTICE](NOTICE) and [docs/models.md](docs/models.md)).

## Supported versions

owl is pre-release; security fixes target the `main` branch.
