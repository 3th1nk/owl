//go:build darwin

package ocr

// mps is an optional GPU inference backend (Apple MPSGraph/Metal, via
// gomlx/go-darwinml, Apache-2.0). A blank import registers the "mps" backend
// with compute; select it via ocr.WithBackend("mps"). Requirements: macOS
// 13.3+, Apple Silicon, Xcode Command Line Tools. A darwin build without CGo
// uses a nocgo stub that errors at runtime when mps is selected; on non-darwin
// platforms this file is not compiled and selecting mps reports an unknown
// backend error.
//
// Known limitation (since the onnx-gomlx switch, 2026-12-22): mps currently
// cannot execute the converted det/rec models (mpsgraph rejects the zero-size
// buffers that Paddle exports carry as empty optional inputs: "Input N has
// NULL data pointer (size=0 bytes)") nor the table model (ConvertDType
// Float64 not implemented). cls works. ocr.New runs a construction-time det
// smoke and returns an explicit error; reported upstream as go-darwinml#17
// and go-darwinml#18.
import _ "github.com/gomlx/go-darwinml/compute/mps"
