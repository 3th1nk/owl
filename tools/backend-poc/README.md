# Backend Acceptance (compute-cuda / mps)

Backend acceptance for the OCR engine after the onnx-gomlx switch: the engine
loads ONNX models through onnx-gomlx and executes them on the selected
`compute` backend, so backend support is verified through the public API — a
construction-time smoke test (`ocr.New` runs one minimal det forward) plus the
consistency/determinism tests, both in the `ocr` package. The former
`poclib` probe harness (per-model graph/numeric/latency probing of the
retired self-built graph builder) was removed with that builder; restore it
from git history if per-backend per-model probing is needed again.

## compute-cuda

- Pure Go (`CGO_ENABLED=0`, purego runtime loading), Apache-2.0, registered as
  backend `"cuda"` on linux(amd64/arm64)/windows(amd64) by `ocr/backend_cuda.go`;
  `-tags nocuda` excludes it (embedded PTX ~22MB; measured linux/amd64 CLI
  binary 100MB vs 75MB).
- Runtime requirements: NVIDIA GPU (sm_75/Turing and later have embedded PTX),
  driver (`libcuda.so.1`/`nvcuda.dll`), cuBLAS (`libcublas.so.*`); cuDNN
  optional (only accelerates large 2D NHWC convolutions, falls back
  automatically if missing).
- Library directory can be specified explicitly with `GOMLX_CUDA_LIB_DIR`; config
  example `OWL_POC_CUDA_CONFIG="device=0,tf32"`.

## Usage

```sh
# cross-compile the acceptance tests for a linux/amd64 GPU machine
GOEXPERIMENT=simd GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
    go test -c -o /tmp/owl-cuda-accept.test ./ocr
# on the GPU machine (models are embedded; layout/formula optional):
OWL_LAYOUT_MODEL_DIR=... OWL_FORMULA_MODEL_DIR=... ./owl-cuda-accept.test -test.run 'TestCUDA' -test.v
```

`ocr.New(ocr.WithBackend("cuda"))` fails with a construction-time smoke error
if the backend cannot execute the converted models, and the tests skip with
that message.

## Acceptance Checklist

1. `ocr.New(WithBackend("cuda"))` construction smoke passes (det forward).
2. `TestCUDABackendMatchesCPU`: same-page recognition identical to the go
   backend (text exact, polygons 0px).
3. `TestCUDADeterminismRounds`: 10 rounds byte-identical.

## Current Conclusions (updated 2026-12-22)

- **Form-2 switch shipped**: all seven model paths (det/rec/cls/table/layout/
  formula) run through onnx-gomlx (`internal/ocr/infer`) on every backend; the
  self-built graph builder (`internal/ocr/build`) and ONNX protobuf reader
  (`internal/ocr/onnx`) were deleted. M4 measured parity: five golden outputs
  (OCR pages incl. a 146-line Chinese scan, table grid, layout regions, formula
  LaTeX) are task-level identical to the previous engine.
- **mps (darwin) regression, pending upstream**: with the onnx-gomlx-converted
  models, mps currently fails on det/rec (`mpsgraph: Input N has NULL data
  pointer (size=0 bytes)` — zero-size buffers from Paddle-export empty optional
  inputs; gobackend tolerates them) and table (`ConvertDType: dtype Float64 not
  supported`). cls passes. The construction smoke turns this into an explicit
  `ocr.New` error and the mps tests skip. Reported upstream as go-darwinml#17
  (zero-size buffers) and go-darwinml#18 (Float64 ConvertDType).
- compute-cuda: integrated into the main module since 2026-12-17
  (`ocr/backend_cuda.go`); numeric/performance acceptance on an NVIDIA machine
  is still pending (checklist above).
- Upstream compute v0.1.45 (#114/#115) 2D depthwise convolution kernels benefit
  both layouts; the former DwGrouped 1D-expansion fast path and its backend
  conditionals were retired with the builder (onnx-gomlx emits grouped
  convolution natively).
- go-xla (PJRT/StableHLO, evaluated 2026-12-13): not adopted on CPU; the probe
  harness was deleted on 2026-12-18 (tidy pollution source) and again with the
  builder switch.
