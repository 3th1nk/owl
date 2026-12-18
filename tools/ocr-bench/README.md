# OCR Engine Feasibility Benchmarks (S0-b entry probes)

Pure-Go inference feasibility measurement tools benchmarked against the official
PaddleOCR PP-OCRv6 (detection / recognition / text-line orientation classification).
This directory only measures; it contains no parsing logic.

## Prerequisites

- **This directory is built with the main module** (merged since M0 on 2026-12-12: main
  module Go 1.27, gomlx dependency in the main go.mod), so `go build ./...` includes it;
  the old note about a standalone module during the probe phase is obsolete.
- **SIMD is enabled by build flag**: gomlx SIMD kernels are gated by `GOEXPERIMENT=simd`;
  without it they are silently compiled out with no warning, one to two orders of
  magnitude slower. The Go-side numbers below, unless noted, are with
  `GOEXPERIMENT=simd` and channels-last layout. The kernel tier of the current build can
  be queried via the root package `ocr.Capabilities()`.
- Python scripts require `onnxruntime` and `numpy`.
- Models come from the ModelScope `RapidAI/RapidOCR` `onnx/` directory, keeping original
  file names: `bash fetch_models.sh <dir>`.

## Go side

| Program | Measures | Ledger entry |
|---|---|---|
| `conv` | Speed of the same convolution shapes under NCHW and channels-last layouts | Convolution kernel measurements |
| `convprof` | Names of the SIMD kernels actually invoked by channels-last convolution | Convolution kernel measurements (note on M4 using SME kernels) |
| `dwconv` | Hand-written depthwise convolution kernel prototype: scalar reference vs portable `simd` implementation, including numerical comparison | Hand-written depthwise kernel prototype |
| `chain` | Per-operator overhead of 39 serial 1×1 convolutions vs a single large convolution of the same work | Go-side comparison ③ |
| `convcheck` | Numerical check of convolution graph building against a naive loop | Go-side comparison ① |
| `synctest` | Whether execution returns synchronously: single timing vs loop mean | Go-side comparison ① |
| `bigcheck` | Writes a large 1×1 convolution output to disk for numpy comparison via `bigcheck.py` | Go-side comparison ① |

One-shot run (sections A to I, about 3 minutes measured on Apple M4; binaries and
profiles are written to a temporary directory, not the repository):

```sh
bash run_go.sh
```

Single program: `GOEXPERIMENT=simd go run ./chain [GOMAXPROCS]`. `bigcheck` is not part
of the one-shot script (requires Python); run it separately:

```sh
d=$(mktemp -d)
GOEXPERIMENT=simd go run ./bigcheck "$d" && python3 bigcheck.py "$d"
rm -rf "$d"
```

## onnxruntime side (same-machine reference)

| Script | Measures | Ledger entry |
|---|---|---|
| `ort_bench.py <model-dir>` | Full-model latency with all cores and single-threaded | onnxruntime baseline, same methodology |
| `ort_profile.py <model-file> <input-shape> [threads]` | Time breakdown by operator class and effective throughput | onnxruntime per-operator time breakdown |
| `lower_ir.py <src-dir> <dst-dir> <IR version>` | Generates model copies with only the IR version lowered, for loading by older runtimes | Same (version-constraints section) |
| `lower_ir_check.py <orig-dir> <copy-dir>` | Verifies the copy passes the checker and outputs are bit-identical | Same |

Example: `python3 ort_profile.py <model-dir>/PP-OCRv6_det_small.onnx 1,3,1248,1760`.

## Setting up on a test machine

All four scripts require the directory argument; all files go into that directory
without modifying the system environment, and deleting the directory cleans up
everything. Copy the scripts to the target machine first (for example the whole
`tools/ocr-bench` directory).

| Script | What it prepares |
|---|---|
| `setup_go.sh <dir>` | Isolated Go toolchain (linux-amd64); generates `<dir>/env.sh`; `source` it before running Go-side benchmarks |
| `fetch_models.sh <dir>` | Downloads 5 models from ModelScope |
| `ort_env.sh <dir> [Python version]` | Installs onnxruntime 1.16.3 with system Python (without pip), downloads models, and generates IR-lowered copies; for old machines such as glibc 2.17 that cannot install newer versions; installs 1.14.1 on system Python 3.7 |
| `ort_env_new.sh <dir>` | Installs a standalone Python and current onnxruntime with Miniforge, and downloads models; requires glibc ≥ 2.28 |

After setup, the two `ort_env` scripts only print the run commands and do not run
benchmarks directly (the full-model baseline takes ten minutes on slow machines).
