package pipeline

// 公式 decoder 单步性能基准（env 门控：OWL_FORMULA_MODEL 指向 formula.onnx）。
// 与 encoder 基准（bench_enc_test.go）同款：只打日志不设阈值断言。
//
// 计时只含 decoder 的 Step 调用（哈希在计时外）。跨机比对凭据取 token 序列
// 的 md5：encoder 输出在 arm64 多核下运行间非确定（台账已登记），logits
// 的 md5 不可作凭据；而 argmax 在 logits 末位微差下稳定（e2e 对拍实证）。

import (
	"crypto/md5"
	"encoding/binary"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

func TestBenchDecoder(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	if modelPath == "" {
		t.Skip("未设 OWL_FORMULA_MODEL,跳过")
	}
	data, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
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
	outs := comp.MustRunFormula(in) // 预热(惰性编译)
	encT := outs[0].Shape().Dimensions[2]
	cross := make([]float32, 0, 12*encT*512)
	for _, o := range outs {
		if err := o.ConstFlatData(func(v any) {
			cross = append(cross, v.([]float32)...)
		}); err != nil {
			t.Fatal(err)
		}
	}
	var loop *onnx.Node
	for _, n := range m.Graph.Nodes {
		if n.OpType == "Loop" {
			loop = n
		}
	}
	w, err := ExtractFormulaDecoderWeights(m, loop.Attr("body").G)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewFormulaDecoder(w, encT, cross)
	if err != nil {
		t.Fatal(err)
	}
	const steps = 32
	tok := 0
	dec.Step(tok, 0) // 预热
	toks := make([]int, 0, steps)
	t0 := time.Now()
	for s := 0; s < steps; s++ {
		logits := dec.Step(tok, s)
		tok = ArgMax(logits)
		toks = append(toks, tok)
	}
	dt := time.Since(t0)
	h := md5.New()
	for _, tk := range toks {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(tk))
		h.Write(b[:])
	}
	t.Logf("%d 步: %v (%.2f ms/步) tokens_md5=%x", steps, dt, float64(dt.Microseconds())/1000/steps, h.Sum(nil))
	t.Logf("GOMAXPROCS=%d", runtime.GOMAXPROCS(0))
}
