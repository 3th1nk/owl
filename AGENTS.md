# AGENTS.md

owl is a pure-Go universal document parsing and export library. User-facing
documentation lives in `README.md` / `README.zh-CN.md` and `docs/`. Local working
notes are kept in `AGENTS.local.md` (git-ignored, not part of the repository).

## Project scope and settled decisions

These decisions are final and should not be reopened:

- Name `owl`; module path `github.com/3th1nk/owl`; license Apache-2.0; mascot is an
  owl wearing round glasses.
- No aggregate package: public content lives in the root package, implementations
  under `internal/`, with `ocr` as the only public subpackage.
- Dependency policy: external packages are allowed, but avoid unnecessary
  dependencies; licenses must be in the allowlist (MIT / BSD / Apache-2.0 / Unlicense).
  Documentation does not list third-party modules or versions (`go.mod` is the source
  of truth); the README license section is one line pointing to `LICENSE`, `NOTICE`
  and `ATTRIBUTION.md`.
- "Pure Go" means L3 (source-level pure Go, `CGO_ENABLED=0`, no embedded binary
  modules); model weights are data files. Production targets Linux; macOS is for
  development only; no platform-specific assembly; performance claims are based on
  Linux measurements.
- Scope is parsing + export, not an Office layout engine: export rendering does not
  reproduce original pagination, only accurate content and clean layout; DOC floating
  shape BBox uses the SPA Rca + section margin approximation.
- IR contracts are pre-designed against OOXML/ODF/XLSX/RTF standards (including fields
  without a backend yet); the contract may change directly while unreleased; OLE
  formulas (MTEF) are deferred until needed.
- OCR baseline is the official PaddleOCR PP-OCRv6 pipeline (embedded small
  det/rec/cls + SLANet-plus; tiny/medium tiers, multilingual, layout and formula
  models are external directory options). General parameters are explicitly
  configurable (`With*` / CLI), defaulting to the official defaults.
- Keep the public API minimal: do not expose `internal` types; internal conversion
  helpers stay unexported (e.g. `LatexToOMML` / `latexToMathML`); error messages and
  CLI output are English; code comments are concise English; Chinese docs remain
  Chinese for now.
- Never execute embedded scripts or macros; parsing writes nothing to disk (media
  storage is injected by the caller); support `context` cancellation and resource
  limits.
- **Cancellation contract (uniform for every backend, measured 2026-12-31 — see
  the "Cancellation behavior" section in docs/benchmarks.md)**: every unbounded
  loop (XML token stream, record walk, paragraph/block scan, container tree,
  per-entry/per-attachment/per-page iteration) polls `ctx` at a masked-tick
  interval whose overhead is one increment + compare per unit; engine-style
  interfaces (`owl.OCR`, `owl.LayoutEngine`) take `ctx` as the first parameter
  with the documented latency bound (one in-flight inference); parsers that only
  accept a reader poll through a canceling-reader wrapper (HTML); parsers that
  are a single uninterruptible call over in-memory bytes (goldmark Markdown AST
  pass) are bounded by that pass and the surrounding projection must poll.
  A cancellation must never surface as a partial result with a nil error:
  early-exiting walks report the cancellation at the Read/Parse layer, and
  tolerance/degradation paths (partial-workbook `continue`, layout degrade,
  OCR fallbacks) check `ctx` first — a cancel is not a format failure. New
  formats land with a cancellation test when a synthetic corpus can be built:
  cancel at ¼ of the full-parse duration, assert `errors.Is(err,
  context.Canceled)` and that the cancelled run returns well before the full
  parse would have (`parse_cancel_test.go` is the template).
  Markdown is the exception: its goldmark AST pass is uninterruptible and dominates the parse, so that test cancels at allocation milestones and bounds heap allocated (work done) instead of wall-clock time.

## Working conventions

- Replies use Chinese; identifiers, code comments and commit messages use English.
  Commit messages follow `type: description`, e.g. `feat: parse object-level xref`.
- **Learn from the best (late-mover advantage)**: when results are poor, compare
  multiple strong competitors' implementations and fallback strategies first, then
  consult authoritative specs (e.g. ISO 32000) and data sources. When behavior cannot
  be decided statically, expose an explicit control (e.g. RTL dst order) with the
  mainstream default. If a competitor's behavior is a confirmed bug, implement it
  correctly rather than copying it.
- Write the minimum code that solves the problem; do not add unrequested features,
  abstractions or configurability; do not handle impossible cases.
- Tool layout: `cmd/` holds the stable, workflow-documented CLIs (`owl`, `owlcmp`, `owl-table`, ...); `tools/` groups evaluation and experiment scaffolding by pipeline family and may mix Python/Shell/Go `main` packages (e.g. the outline-eval family `headings` + `outline_gt.py` + `outline_eval.py`, the `ocr-bench` experiment mains).
- Root file naming: `<family>_<format>[_<topic>].go` with the families `backend_` (parse backends), `stream_` (incremental streaming) and `export_` (exporters); cross-cutting surfaces are named by concept (`archive.go` + `backend_<format>.go`, `attachment*.go`, `slice*.go`), core types one lowercase word per file, multi-word names joined with underscores; a test file mirrors its source file (`backend_zip_test.go`), and only cross-cutting suites are named by theme (`parse_cancel_test.go`).

- Edit existing files with exact replacements (`old_string` / `new_string`) only; if a
  match fails, re-read the source and retry; never rewrite content with scripts or
  whole-file overwrites. Change only what is necessary — do not opportunistically tweak
  nearby code, comments or formatting; mention unrelated dead code instead of deleting
  it.
- State assumptions before implementing; when multiple interpretations exist, list
  them rather than silently choosing one.
- Conclusions must be backed by measurements: prefer primary sources (source code,
  dependency lists, license texts, official docs) and clearly separate "verified" from
  "unverified". When benchmarking against competitors, cover the full set rather than a
  minimal subset (unless irrelevant to owl's scope).
- **Layered verification, batch full runs**: ① unit/synthetic layer (`go test` +
  synthetic fixtures) must pass for every change; ② targeted sample layer (small
  per-problem samples; assertions must check content, not just counts); ③
  single-variable quantitative layer (e.g. table TEDS gate); ④ full layer only when
  refreshing published baselines — batch ≥2 changes that passed ①–③ and measure with
  one binary (never mix binaries in A/B comparisons).
- Committed documentation (README, `docs/`, NOTICE, etc.) must not contain internal IPs,
  ports, accounts, access methods, remote directories or environment-specific details;
  record objective specs only, referring to machines by CPU model or codename.
- Pushing `main` to GitHub is performed manually by the owner: agents commit/merge
  locally and do not push or remind about pushing.
- Public docs are English-first (`docs/`); README is English with `README.zh-CN.md` as
  the Chinese mirror.

## Build and test

- Before committing, `gofmt -l .` must be empty (CI runs Format check before Test),
  then run `go build ./... && go vet ./... && go test ./...`.
- Go 1.27, single module (`ocr/` has no separate `go.mod`). The OCR SIMD path requires
  `GOEXPERIMENT=simd`; without it the code falls back to non-SIMD kernels (works, but
  noticeably slower).
- After changing OOXML readers, run `python3 -I tools/ooxml-baseline.py <corpus-root>`
  on the full corpus (rebuild `owl-bench` manually with
  `go build -o owl-bench ./cmd/owl`); it is the only guard against XLSX-class fatal GC
  errors.
- Use `-count=1` for tests reading external files or after updating external data
  (`go test` caching does not track external files).
- Common commands: `go run ./cmd/owl [-format ...] <file>`; comparison
  `go run ./cmd/owlcmp` (corpus script `tools/fetch-pdf-corpus.sh`; model and corpus
  manifests in `docs/models.md`).

## Key pitfall notes

- Lexers must skip whitespace first (content-stream "zero-advance" family); decode xref
  stream filters before expanding entries; ObjStm pair-table index is a position
  ordinal, not an object number; CFF charset nRanges counting + identity table
  exclusion; xref recovery first-occurrence/last-occurrence direction pitfall.
- Page-level recover that swallows panics must keep observability; isolate
  native-library reference tools per file in subprocesses; when a comparison score is
  low, corroborate with a third-party reference before diagnosing.
- Never store `strings.Builder` by value in a copied struct (fatal GC error; only
  running the real CLI on corpora catches it).
- Rasterization scaling factors multiply coordinate differences, not a single
  expression mixing page height (`(h-y)*s` vs `h-y*s`; the latter is off by one page
  height and yields an all-white image).
- Run documented verification commands on both success and failure cases; validate
  baseline conclusions together with the script that produced them.
- A/B experiments must share byte-identical inputs (different preprocessing leads to
  false diagnoses).
