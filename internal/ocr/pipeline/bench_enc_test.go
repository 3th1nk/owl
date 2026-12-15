package pipeline

import (
	"crypto/md5"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

// 公式 encoder 前向性能基准（env 门控：OWL_FORMULA_MODEL 指向 formula.onnx）。
// SIMD 构建基线 ~159ms（gomlx/compute#113 深度卷积并行阈值修复后），
// 未修阈值的上游版本为 ~1.5s。
func TestBenchEncoder(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	if modelPath == "" {
		t.Skip("未设 OWL_FORMULA_MODEL,跳过")
	}
	data, _ := os.ReadFile(modelPath)
	m, _ := onnx.Parse(data)
	backend, _ := gobackend.New("")
	comp, err := build.CompileFormulaEncoder(backend, m, build.Options{BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer comp.Finalize()
	im := make([]float32, 384*384)
	for i := range im {
		im[i] = float32(i%251) / 251
	}
	in := tensors.FromFlatDataAndDimensions(im, 1, 384, 384, 1)
	comp.MustRunFormula(in) // 预热(惰性编译)
	for r := 0; r < 3; r++ {
		t0 := time.Now()
		outs := comp.MustRunFormula(in)
		dt := time.Since(t0)
		h := md5.New()
		cnt := 0
		for _, o := range outs {
			o.ConstFlatData(func(v any) {
				for _, f := range v.([]float32) {
					fmt.Fprintf(h, "%v\n", f)
					cnt++
				}
			})
		}
		t.Logf("run%d: %v elems=%d md5=%x", r, dt, cnt, h.Sum(nil))
	}
	t.Logf("GOMAXPROCS=%d", runtime.GOMAXPROCS(0))
}
