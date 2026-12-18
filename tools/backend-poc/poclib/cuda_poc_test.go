//go:build owl_cuda

// compute-cuda (pure-Go CUDA backend) PoC. Build requires -tags owl_cuda;
// compute-cuda is a direct dependency of the main module, orchestrated by
// tools/backend-poc/run.sh. Runtime requirements: NVIDIA GPU (sm_75+/Turing
// or later), driver (libcuda.so.1), cuBLAS (libcublas.so.*; provided by the
// CUDA toolkit or runtime package), cuDNN optional (falls back to built-in
// kernels when missing); the library directory can be set explicitly via
// GOMLX_CUDA_LIB_DIR.

package poclib

import (
	"os"
	"testing"

	"github.com/gomlx/compute"
	_ "github.com/gomlx/compute-cuda"
)

func TestBackendPOCCUDA(t *testing.T) {
	cfg := os.Getenv("OWL_POC_CUDA_CONFIG") // e.g. "device=0,tf32"; empty uses the default constructor
	name := "cuda"
	if cfg != "" {
		name = "cuda:" + cfg
	}
	b, err := compute.NewWithConfig(name)
	if err != nil {
		t.Skipf("cuda backend construction failed (driver/GPU/cuBLAS missing?): %v", err)
	}
	defer b.Finalize()
	Run(poclibLogger{t}, b, ModelsDir(""))
}

// poclibLogger routes Run output to t.Logf (visible with -test.v).
type poclibLogger struct{ t *testing.T }

func (l poclibLogger) Printf(format string, args ...any) {
	l.t.Logf(format, args...)
}
