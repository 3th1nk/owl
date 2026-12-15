// 端到端对拍:同输入(参照预处理 dump)→ encoder 编译 → cross K/V → 手写
// decoder 循环 → token 序列 vs ort。env: OWL_FORMULA_MODEL + OWL_E2E_REF。
package pipeline

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

func TestFormulaEndToEnd(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	refDir := os.Getenv("OWL_E2E_REF")
	if modelPath == "" || refDir == "" {
		t.Skip("未设 OWL_FORMULA_MODEL/OWL_E2E_REF")
	}
	data, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	// 同一输入
	raw, err := os.ReadFile(refDir + "/input.f32")
	if err != nil {
		t.Skipf("无输入: %v", err)
	}
	im := make([]float32, len(raw)/4)
	for i := range im {
		im[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	// encoder
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	comp, err := build.CompileFormulaEncoder(backend, m, build.Options{BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer comp.Finalize()
	in := tensors.FromFlatDataAndDimensions(im, 1, 384, 384, 1)
	outs := comp.MustRunFormula(in)
	if len(outs) != 12 {
		t.Fatalf("cross 输出 %d != 12", len(outs))
	}
	// 摊平 cross(物理 NHWC?out 声明为逻辑域—— [1,16,144,32] rank4 输出的物理
	// 布局:run 出口统一 toLogical ✓ 物理即逻辑)
	encT := outs[0].Shape().Dimensions[2]
	cross := make([]float32, 0, 12*encT*512)
	for _, o := range outs {
		if err := o.ConstFlatData(func(v any) {
			f := v.([]float32)
			cross = append(cross, f...)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// decoder 权重
	var loop *onnx.Node
	for _, n := range m.Graph.Nodes {
		if n.OpType == "Loop" {
			loop = n
		}
	}
	body := loop.Attr("body").G
	w, err := ExtractFormulaDecoderWeights(m, body)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewFormulaDecoder(w, encT, cross)
	if err != nil {
		t.Fatal(err)
	}
	// 第一步中间值对拍(参照 body_step0.json)
	if jb, err := os.ReadFile(refDir + "/body_flat.json"); err == nil {
		var ref map[string][]float32
		if jerr := json.Unmarshal(jb, &ref); jerr == nil {
			dec2, _ := NewFormulaDecoder(w, encT, cross)
			_ = dec2.Step(0, 0)
			cmpF(t, "l0 self LN", dec2.layers0LN(), ref, "decoder//decoder/decoder/layers.0/self_attn_layer_norm/LayerNormalization_output_0")
			cmpF(t, "l0 q+bias", dec2.debugQ(), ref, "decoder//decoder/decoder/layers.0/self_attn/q_proj/Add_output_0")
			// 第二步:token=82, past=step0 present
			pastKV := extractPresent(ref, w)
			dec3, _ := NewFormulaDecoder(w, encT, cross)
			for l := 0; l < formulaLayers; l++ {
				dec3.cache[l].k = append(dec3.cache[l].k, pastKV[l*2]...)
				dec3.cache[l].v = append(dec3.cache[l].v, pastKV[l*2+1]...)
				dec3.cache[l].pos = 1
			}
			lg3 := dec3.Step(82, 1)
			// step1 logits 对拍
			if jb2, err := os.ReadFile(refDir + "/body_flat_step1.json"); err == nil {
				var ref1 map[string][]float32
				if json.Unmarshal(jb2, &ref1) == nil {
					cmpF(t, "step1 logits", lg3, ref1, "decoder/logits")
					t.Logf("step1 argmax=%d(ort 2722)", ArgMax(lg3))
				}
			}
			if jb2, err := os.ReadFile(refDir + "/body_flat_step1.json"); err == nil {
				var ref1 map[string][]float32
				if json.Unmarshal(jb2, &ref1) == nil {
					cmpF(t, "step1 l0 self LN", dec3.layers0LN(), ref1, "decoder//decoder/decoder/layers.0/self_attn_layer_norm/LayerNormalization_output_0")
				}
			}
		}
	}
	// 循环:BOS 起步
	toks := []int{0}
	var got []int
	for step := 0; step < 2561; step++ {
		logits := dec.Step(toks[len(toks)-1], len(toks)-1)
		next := ArgMax(logits)
		if next == 2 {
			got = append(got, next)
			break
		}
		got = append(got, next)
		toks = append(toks, next)
		if len(got) <= 8 {
			t.Logf("step %d token %d", step, next)
		}
	}
	// ort 参照
	tnpy := readNpy(t, refDir+"/ort_tokens.npy")
	want := tnpy
	t.Logf("owl tokens(%d): %v", len(got), got)
	t.Logf("ort tokens(%d): %v", len(want), want)
	// ort 输出含起始 BOS(0),owl 循环从 BOS 起步不回填:跳过 ort 首元素
	if len(want) > 0 && want[0] == 0 {
		want = want[1:]
	}
	match := len(got) == len(want)
	if match {
		for i := range got {
			if got[i] != want[i] {
				match = false
				break
			}
		}
	}
	if !match {
		t.Fatalf("token 序列不一致")
	}
	t.Logf("token 序列与 ort 逐位一致(%d tokens)", len(got))
}

func readNpy(t *testing.T, path string) []int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("无参照: %v", err)
	}
	// .npy 最简解析:128 字节头 + int64 数据
	if string(raw[:6]) != "\x93NUMPY" {
		t.Fatal("非 npy")
	}
	// 找数据偏移
	hdrLen := int(binary.LittleEndian.Uint16(raw[8:10]))
	off := 10 + hdrLen
	var out []int
	for i := off; i+8 <= len(raw); i += 8 {
		v := int64(binary.LittleEndian.Uint64(raw[i : i+8]))
		out = append(out, int(v))
	}
	return out
}

func cmpF(t *testing.T, name string, got []float32, ref map[string][]float32, key string) {
	flat := ref[key]
	if len(flat) == 0 {
		t.Logf("%s: 参照缺 %s", name, key)
		return
	}
	n := len(got)
	if len(flat) < n {
		n = len(flat)
	}
	maxD := 0.0
	for i := 0; i < n; i++ {
		if d := math.Abs(float64(got[i] - flat[i])); d > maxD {
			maxD = d
		}
	}
	t.Logf("%s 最大差 %.3e(前4: got %.4f/%.4f want %.4f/%.4f)", name, maxD,
		got[0], got[1], flat[0], flat[1])
}

// extractPresent 从 body_step0 的平铺参照取 6 层 present K/V(交替 K,V),
// 布局 [head][1][32](head 主序)重排为 cache 的 token 主序 [1][head][32]。
func extractPresent(ref map[string][]float32, w *FormulaDecoderWeights) [][]float32 {
	var out [][]float32
	for i := 0; i < formulaLayers; i++ {
		for j := 0; j < 2; j++ {
			key := fmt.Sprintf("decoder/present_%d_%d", i, j)
			src := ref[key]
			dst := make([]float32, len(src))
			for h := 0; h < formulaHeads; h++ {
				copy(dst[h*formulaHeadDim:(h+1)*formulaHeadDim],
					src[h*formulaHeadDim:(h+1)*formulaHeadDim])
			}
			// 单 token([1,16,1,32]):head 主序与 token 主序仅 head 内排列相同,
			// 交织顺序一致(head 块顺序不变),单 token 时两序等价
			out = append(out, dst)
		}
	}
	return out
}
