//go:build !goexperiment.simd

package ocr

// simdEnabled 为 false 表示未启用 GOEXPERIMENT=simd，gomlx 走通用标量核。
const simdEnabled = false
