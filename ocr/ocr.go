// Package ocr provides a pure-Go OCR engine (PP-OCRv6 small three-model set +
// SLANet-plus table structure recognition, gomlx inference), the library's only
// public subpackage: it carries heavy dependencies, so import it only when the
// caller needs to process scans or recognize table structure.
//
// Performance note: gomlx's SIMD convolution kernels are gated by the
// GOEXPERIMENT=simd build flag; without it they are silently compiled out (no
// warning, one to two orders of magnitude slower). Non-SIMD builds still work
// (no error by default); use Capabilities to query the active kernel level.
package ocr

// FeatureLevel describes the kernel level active in the current build.
type FeatureLevel struct {
	// SIMD reports whether the build used GOEXPERIMENT=simd (gomlx SIMD kernels active).
	SIMD bool
}

// Capabilities returns the kernel level active in the current build.
func Capabilities() FeatureLevel {
	return FeatureLevel{SIMD: simdEnabled}
}
