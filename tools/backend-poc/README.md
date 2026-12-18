# Backend PoC Batch Runner (compute-cuda)

Standardized probe of candidate inference backends against the three OCR models:
graph building (operator coverage) → execution → numerical cross-check against the
gobackend reference → latency, plus per-model probing of both `DwGrouped` depthwise
convolution paths (determining whether the backend needs grouped convolution, i.e. the
backend condition set for `build.Options.DwGrouped`). The pass threshold matches M1
acceptance: max absolute numerical difference ≤ 1e-3.

The probe entry is a build-tag-gated test (`owl_cuda`); compute-cuda is a direct
dependency of the main module (`ocr/backend_cuda.go` registers the `"cuda"` backend on
linux/windows; `-tags nocuda` excludes it), and the PoC tests use the same dependency.

## Usage

```sh
tools/backend-poc/run.sh cuda-build   # cross-compile linux/amd64 binary, run on GPU machine
tools/backend-poc/run.sh cuda-run     # build and run directly on GPU machine (requires Go 1.27)
```

Model directory `OWL_S0B_MODELS` (default `/tmp/owl-ocr-models`, containing det/rec/cls.onnx).

## compute-cuda

- Pure Go (`CGO_ENABLED=0`, purego runtime loading), Apache-2.0, registration name `"cuda"`.
- Since 2026-12-17, compute-cuda v0.1.10 has been a direct dependency of the main module
  (`go.mod`); `ocr/backend_cuda.go` registers the backend via blank import on
  linux(amd64/arm64)/windows(amd64), so `ocr.WithBackend("cuda")` works directly;
  adding `-tags nocuda` to a build excludes it (embedded PTX ~22MB; measured
  linux/amd64 CLI binary 100MB vs 75MB).
- Runtime requirements: NVIDIA GPU (sm_75/Turing and later have embedded PTX), driver
  (`libcuda.so.1`/`nvcuda.dll`), cuBLAS (`libcublas.so.*`, provided by CUDA runtime
  library packages); cuDNN optional (only accelerates large 2D NHWC convolutions, falls
  back automatically if missing).
- Library directory can be specified explicitly with `GOMLX_CUDA_LIB_DIR`; config example
  `OWL_POC_CUDA_CONFIG="device=0,tf32"`; also supports `notf32`, `streams=1..8`, `nograph`,
  `nocudnn`.

## Acceptance Checklist

1. Graph building for the three models: all pass / which operator fails (for both
   `DwGrouped` paths).
2. Numerical: max absolute difference vs gobackend reference ≤ 1e-3.
3. Latency: steady-state time for det @512×512, rec b1@320, cls b1, against the same-machine
   gobackend reference (CPU numbers built with GOEXPERIMENT=simd on Linux are the
   baseline convention).

## Current Conclusions (updated 2026-12-18)

- **Upstream compute v0.1.45 (#114/#115)**: MAC-baseline 1D depthwise convolution
  parallelism, native 2D depthwise convolution NHWC/NCHW SIMD kernels, NCHW/NCHWc
  layout optimizations, activation arena, etc. owl's graph builder is NHWC; the direct
  benefit is the 2D depthwise convolution path (engine defaults to `DwGrouped=true`):
  measured on M4 det 431→358ms, rec 81→76ms, cls 24→19ms, formula encoder 155→151ms,
  max difference vs 1D expansion ≤1.2e-5; layout model 421→403ms.
- compute-cuda: integrated into the main module as an optional backend since 2026-12-17
  (see above); upstream stated on 2026-12-17 that its PR #10 places the Go CUDA backend
  before onnx:cuda and xla:cuda; owl has not yet run numerical/performance acceptance on
  an NVIDIA machine -- `run.sh cuda-build|cuda-run` and `ocr/backend_cuda_test.go` are
  ready, awaiting a GPU machine.
- onnx-gomlx v0.5.45 (another candidate, direct ONNX loading): **unusable** -- det/rec
  graph building fails on `MaxPool auto_pad=SAME_UPPER` (not implemented, panic), cls
  fails on opset 9 attribute-style Slice (only supports new-style with ≥3 inputs). All
  three models fail graph building; the self-developed parsing/graph-building route
  remains. The re-verification program is a temporary module under /tmp; conclusions are
  recorded in the ledger, not committed. Upstream v0.5.48 (2026-12-15) added `auto_pad`;
  opset 9 attribute-style Slice remains unsupported.
- go-xla (PJRT/StableHLO, another candidate): measured on 2026-12-13, CPU has no operator
  gaps but is overall slower than gobackend and compiles per shape in 2.3–5.4s, so
  **not adopted on CPU**; the probe harness was deleted on 2026-12-18 (tidy pollution
  source). If its CUDA/ROCm plugin is to be compared against compute-cuda on the same
  machine in the future, restore this harness's xla probe from git history (about 35
  lines + `-mod=mod` temporary injection in run.sh).
