#!/bin/sh
# compute-cuda backend PoC batch runner.
#
# Probing is a build-tag-gated test in tools/backend-poc/poclib (owl_cuda);
# compute-cuda is already a direct dependency of the main module (ocr/backend_cuda.go
# registers the "cuda" backend, -tags nocuda excludes it), so build directly.
#
# Usage:
#   tools/backend-poc/run.sh cuda-build   # cross-compile linux/amd64 test binary,
#                                         # copy to an NVIDIA GPU machine to run
#   tools/backend-poc/run.sh cuda-run     # build and run directly on the GPU machine (needs Go 1.27)
#
# Environment variables:
#   OWL_S0B_MODELS        model directory (det/rec/cls.onnx; default /tmp/owl-ocr-models)
#   OWL_POC_CUDA_CONFIG   cuda backend config string (e.g. "device=0,tf32"; default empty)

set -e
cd "$(dirname "$0")/../.."
MODELS="${OWL_S0B_MODELS:-/tmp/owl-ocr-models}"

case "$1" in
cuda-build)
	GOEXPERIMENT=simd GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	echo "Artifact /tmp/owl-cuda-poc.test (linux/amd64,CGO_ENABLED=0). Copy to the GPU machine and run:"
	echo "  OWL_S0B_MODELS=<model dir> ./owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v"
	;;
cuda-run)
	GOEXPERIMENT=simd CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	OWL_S0B_MODELS="$MODELS" /tmp/owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v
	;;
*)
	echo "Usage: run.sh cuda-build | cuda-run"
	exit 2
	;;
esac
