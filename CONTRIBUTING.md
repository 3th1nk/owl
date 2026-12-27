# Contributing

Thanks for your interest in owl. This project is under active development; issues, bug reports and pull requests are welcome.

## Before you start

- Check the [README](README.md) and [docs/](docs/) for scope: owl parses and exports documents, and the architecture docs describe what lives where.
- Feature-level proposals (new formats, new subsystems, changes to default behavior) should start as an issue so the design can be discussed before code lands; small fixes (bugs, typos, test gaps) can go straight to a pull request.

## Development setup

Requires Go 1.27 or later (the OCR subpackage depends on gomlx v0.28). With Go 1.21+ and the default `GOTOOLCHAIN=auto`, the go command downloads the required toolchain automatically.

```sh
gofmt -l .          # must print nothing
go vet ./...
go test ./...       # full test suite
```

For the OCR SIMD path, build and test with `GOEXPERIMENT=simd` (the CPU path falls back to non-SIMD kernels without the flag, at lower speed):

```sh
GOEXPERIMENT=simd go test ./ocr/...
```

CI runs build (including cross-compile checks), `go vet`, `gofmt` and the full test suite on every push and pull request. Keep changes formatted and all tests green.

## Project layout

- Root package: public API (IR, parsing entry points, options, exporters, page rendering).
- `ocr/`: optional public OCR/table/layout/formula subpackage; embedded weights in `ocr/weights/`.
- `internal/`: format implementations and engines (not importable by users).
- `cmd/`: CLI and development/benchmark tools.
- `tools/`: corpus/model fetch scripts and evaluation utilities.
- `docs/`: user-facing documentation.

See [docs/architecture.md](docs/architecture.md) for the design overview.

## Proposing changes

A review runs three passes — scope, correctness, style — and the first pass catches the most common rejections:

- Stay focused: one concern per pull request; unrelated fixes belong in their own PRs.
- Keep the tree clean: no debugging artifacts (scratch dumps, local paths), no changes to binary model weights or generated files that the change does not require.
- Use what the library provides: check `main` before adding a dependency or reimplementing a capability; new dependencies need a license in the allowlist (MIT / BSD / Apache-2.0 / Unlicense) and a justification.
- Defaults are settled: changes to default behavior (default backends, output formats, thresholds) are design decisions — discuss first, bring measurements, and keep them out of unrelated PRs.

## Making changes

- Keep public API changes deliberate and minimal; document new exported identifiers.
- Identifiers and comments in concise English; comments explain why and match the density of the surrounding file.
- Error messages are lowercase, prefixed with the package or format (`xlsb: ...`, `doc: ...`), and wrapped with `%w` so callers can use `errors.Is`.
- Add or update tests for behavior changes; tests assert content, not just counts, and cover malformed and boundary inputs next to the happy path. Regression fixtures live under `testdata/`.
- Sample files: prefer authoritative public corpora where available, and document the source, license and any passwords in a README next to the fixtures.
- If you add or update a third-party port, data table, model weight or test fixture, record its source, license and commit in [NOTICE](NOTICE) and/or [ATTRIBUTION.md](ATTRIBUTION.md) (including SHA-256 for data files).
- Do not include machine-specific paths, credentials or internal network details in committed documentation.
- Benchmark claims should state the corpus, metric and command used to reproduce them.

## Commits

- Messages follow `type: description` in English: `feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `build:`.
- One concern per commit; if the history contains a feature commit followed by a commit that removes part of it, rework the sequence (interactive rebase) before requesting review.
- Review the complete `git status` output before committing — staged leftovers (scratch files, unrelated edits) are the most common review friction.
- Reference issues in the commit body where applicable.

## Pull requests

- Keep each pull request focused; describe the problem, the approach and the verification performed.
- Base the branch on the latest `main` and rebase when `main` moves, so the merge applies cleanly.
- Run formatting, vet and tests before submitting.
- By contributing, you agree that your contributions are licensed under the Apache License 2.0 (see [LICENSE](LICENSE)).

## Review and merge

- Reviews run in the order above; expect concrete change requests rather than vague feedback.
- Once a pull request is accepted, its commits land on `main` as-is and the PR shows as Merged on GitHub; maintainers may land small follow-up adjustments (style, docs) after the merge, noted in the commit message.
- Authors keep full credit for their work; where maintainers take over a contribution, the commit messages note the origin.
