# Contributing

Thanks for your interest in owl. This project is under active development; issues, bug
reports and pull requests are welcome.

## Development setup

Requires Go 1.27 or later (the OCR subpackage depends on gomlx v0.28). With Go
1.21+ and the default `GOTOOLCHAIN=auto`, the go command downloads the required
toolchain automatically.

```sh
gofmt -l .          # must print nothing
go vet ./...
go test ./...       # full test suite
```

For the OCR SIMD path, build and test with `GOEXPERIMENT=simd` (the CPU path falls back
to non-SIMD kernels without the flag, at lower speed):

```sh
GOEXPERIMENT=simd go test ./ocr/...
```

CI runs build (including cross-compile checks), `go vet`, `gofmt` and the full test
suite on every push and pull request. Keep changes formatted and all tests green.

## Project layout

- Root package: public API (IR, parsing entry points, options, exporters, page rendering).
- `ocr/`: optional public OCR/table/layout/formula subpackage; embedded weights in
  `ocr/weights/`.
- `internal/`: format implementations and engines (not importable by users).
- `cmd/`: CLI and development/benchmark tools.
- `tools/`: corpus/model fetch scripts and evaluation utilities.
- `docs/`: user-facing documentation.

See [docs/architecture.md](docs/architecture.md) for the design overview.

## Making changes

- Keep public API changes deliberate and minimal; document new exported identifiers.
- Add or update tests for behavior changes. Regression fixtures live under `testdata/`.
- If you add or update a third-party port, data table, model weight or test fixture,
  record its source, license and commit in [NOTICE](NOTICE) and/or
  [ATTRIBUTION.md](ATTRIBUTION.md) (including SHA-256 for data files).
- Do not include machine-specific paths, credentials or internal network details in
  committed documentation.
- Benchmark claims should state the corpus, metric and command used to reproduce them.

## Pull requests

- Keep each pull request focused; describe the problem, the approach and the
  verification performed.
- Run formatting, vet and tests before submitting.
- By contributing, you agree that your contributions are licensed under the
  Apache License 2.0 (see [LICENSE](LICENSE)).
