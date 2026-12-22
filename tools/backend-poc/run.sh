#!/bin/sh
# Backend acceptance test cross-compiler (compute-cuda).
#
# Acceptance lives in the ocr package's public-API tests (construction smoke,
# consistency and determinism; see README.md). compute-cuda is a direct
# dependency of the main module (ocr/backend_cuda.go registers the "cuda"
# backend on linux/windows; -tags nocuda excludes it).
#
# Usage:
#   tools/backend-poc/run.sh cuda-build   # cross-compile linux/amd64 test binary,
#                                         # copy to an NVIDIA GPU machine to run
#   tools/backend-poc/run.sh cuda-run     # build and run directly (needs Go 1.27 + NVIDIA GPU)

set -e
cd "$(dirname "$0")/../.."

case "$1" in
cuda-build)
	GOEXPERIMENT=simd GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
		go test -c -o /tmp/owl-cuda-accept.test ./ocr
	echo "Artifact /tmp/owl-cuda-accept.test (linux/amd64,CGO_ENABLED=0). Copy to the GPU machine and run:"
	echo "  ./owl-cuda-accept.test -test.run 'TestCUDA' -test.v"
	;;
cuda-run)
	GOEXPERIMENT=simd CGO_ENABLED=0 \
		go test ./ocr -run 'TestCUDA' -count=1 -v
	;;
*)
	echo "Usage: run.sh cuda-build | cuda-run"
	exit 2
	;;
esac
