package build

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

// TestSegTime det 分段计时:主干末端(cast94)与整模型。
func TestSegTime(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	dump := os.Getenv("OWL_S0B_DUMP")
	if models == "" || dump == "" {
		t.Skip("需要环境变量")
	}
	backend, _ := gobackend.New("")
	data, err := os.ReadFile(filepath.Join(models, "PP-OCRv6_det_small.onnx"))
	if err != nil {
		t.Skip("无模型")
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	inNCHW := []int{1, 3, 1248, 1760}
	_, inData := readTensorFile(t, filepath.Join(dump, "det", "input.bin"))
	physDims, physData := nchwToNHWC(inNCHW, inData)
	in := tensors.FromFlatDataAndDimensions(physData, physDims...)

	for _, seg := range []string{"", "auto.cast.94", "p2o.pd_op.add.69.0", "p2o.pd_op.add.96.0"} {
		opts := Options{BatchSize: 1, InputNCHW: inNCHW, DebugOutput: seg}
		c, err := Compile(backend, m, opts)
		if err != nil {
			t.Fatalf("%q: %v", seg, err)
		}
		c.MustRun(in)
		t0 := time.Now()
		iters := 0
		for time.Since(t0) < 1200*time.Millisecond {
			c.MustRun(in)
			iters++
		}
		ms := float64(time.Since(t0).Microseconds()) / 1000 / float64(iters)
		name := seg
		if name == "" {
			name = "(整模型)"
		}
		t.Logf("%-28s %.1f ms/次(%d 次)", name, ms, iters)
		c.Finalize()
	}
}
