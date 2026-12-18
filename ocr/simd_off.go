//go:build !goexperiment.simd

package ocr

// simdEnabled is false when GOEXPERIMENT=simd is not enabled; gomlx uses generic scalar kernels.
const simdEnabled = false
