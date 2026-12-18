//go:build ((linux && (amd64 || arm64)) || (windows && amd64)) && !nocuda

package ocr

// cuda is an optional GPU inference backend (pure Go, via
// gomlx/compute-cuda, Apache-2.0). A blank import registers the "cuda" backend
// with compute; select it via ocr.WithBackend("cuda") or
// WithBackend("cuda:device=0,tf32"). Requirements: an NVIDIA GPU (sm_75/Turing
// or later), driver (libcuda.so.1/nvcuda.dll), and cuBLAS; cudnn is optional
// (falls back to built-in kernels when missing). Build with -tags nocuda to
// exclude this file (avoids the embedded PTX size). On unsupported platforms
// this file is not compiled and selecting cuda reports an unknown backend
// error.
import _ "github.com/gomlx/compute-cuda"
