//go:build darwin

package ocr

// mps is an optional GPU inference backend (Apple MPSGraph/Metal, via
// gomlx/go-darwinml, Apache-2.0). A blank import registers the "mps" backend
// with compute; select it via ocr.WithBackend("mps"). It is fully independent
// of the gobackend CPU path, sidestepping its darwin/arm64 SME
// nondeterministic-output bug (gomlx/compute#108). Requirements: macOS 13.3+,
// Apple Silicon, Xcode Command Line Tools. A darwin build without CGo uses a
// nocgo stub that errors at runtime when mps is selected; on non-darwin
// platforms this file is not compiled and selecting mps reports an unknown
// backend error.
import _ "github.com/gomlx/go-darwinml/compute/mps"
