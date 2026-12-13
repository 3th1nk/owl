//go:build owl_cuda

// compute-cuda(纯 Go CUDA 后端)PoC。构建依赖 -tags owl_cuda 与临时引入
// 的 github.com/gomlx/compute-cuda,由 tools/backend-poc/run.sh 编排。运行
// 环境要求:NVIDIA GPU(sm_75+/Turing 起)、驱动(libcuda.so.1)、cuBLAS
// (libcublas.so.*;CUDA toolkit 或运行库包提供),cuDNN 可选(缺省回退
// 内置核);库目录可用 GOMLX_CUDA_LIB_DIR 显式指定。

package poclib

import (
	"os"
	"testing"

	"github.com/gomlx/compute"
	_ "github.com/gomlx/compute-cuda"
)

func TestBackendPOCCUDA(t *testing.T) {
	cfg := os.Getenv("OWL_POC_CUDA_CONFIG") // 例 "device=0,tf32";空为缺省构造
	name := "cuda"
	if cfg != "" {
		name = "cuda:" + cfg
	}
	b, err := compute.NewWithConfig(name)
	if err != nil {
		t.Skipf("cuda 后端构造失败(驱动/GPU/cuBLAS 缺失?): %v", err)
	}
	defer b.Finalize()
	Run(poclibLogger{t}, b, ModelsDir(""))
}

// poclibLogger 把 Run 的输出路由到 t.Logf(-test.v 可见)。
type poclibLogger struct{ t *testing.T }

func (l poclibLogger) Printf(format string, args ...any) {
	l.t.Logf(format, args...)
}
