package pipeline_test

// 表格模型（SLANet）与 onnxruntime 的数值对拍（M1/M2 模式）：
// 参照由 tools/omnidocbench 同批的 table_ref.py 落盘（全模型一次前向），
// Go 侧走完整管线（TablePreprocess → 截断编译 encoder → TableDecode），
// 逐项对齐 token 序列 / softmax 概率 / bbox 回归。
// 门控环境变量 OWL_TABLE_REF 指向 dump 前缀，如 /tmp/table-ref。

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

func readDumpF32(t *testing.T, path string) []float32 {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("无参照 dump %s: %v", path, err)
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return out
}

func TestTableReferenceCompare(t *testing.T) {
	prefix := os.Getenv("OWL_TABLE_REF")
	if prefix == "" {
		t.Skip("未设 OWL_TABLE_REF(参照 dump 前缀),跳过")
	}
	raw, err := os.ReadFile(prefix + ".input")
	if err != nil {
		t.Skipf("无参照输入: %v", err)
	}
	nchw := make([]float32, len(raw)/4)
	for i := range nchw {
		nchw[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	const b, c, hh, w = 1, 3, pipeline.TableSideLen, pipeline.TableSideLen
	nhwc := make([]float32, len(nchw))
	for bb := 0; bb < b; bb++ {
		for cc := 0; cc < c; cc++ {
			for y := 0; y < hh; y++ {
				for x := 0; x < w; x++ {
					nhwc[(((bb*hh)+y)*w+x)*c+cc] = nchw[(((bb*c+cc)*hh+y)*w)+x]
				}
			}
		}
	}

	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("后端: %v", err)
	}
	data, err := os.ReadFile("/tmp/owl-table-models/slanet-plus.onnx")
	if err != nil {
		t.Skipf("无模型: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("解析: %v", err)
	}
	tw, err := pipeline.NewTableWeights(m)
	if err != nil {
		t.Fatalf("权重: %v", err)
	}
	exec, err := build.CompileTableEncoder(backend, m, build.Options{BatchSize: 1, InputNCHW: []int{b, c, hh, w}},
		"transpose_0.tmp_0.0", "linear_0.w_0")
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	defer exec.Finalize()
	out := exec.MustRun(tensors.FromFlatDataAndDimensions(nhwc, b, hh, w, c))
	f, err := outFlat(t, out)
	if err != nil {
		t.Fatal(err)
	}
	shape := out.Shape().Dimensions
	hw := shape[1]
	encProj := make([]float32, hw*256)
	encFeat := make([]float32, hw*96)
	for i := 0; i < hw; i++ {
		copy(encProj[i*256:(i+1)*256], f[i*352:i*352+256])
		copy(encFeat[i*96:(i+1)*96], f[i*352+256:(i+1)*352])
	}
	seq := pipeline.TableDecode(tw, encProj, encFeat, hw)

	// token 序列
	wantTok, err := os.ReadFile(prefix + ".tokens")
	if err != nil {
		t.Fatalf("读 tokens: %v", err)
	}
	wantSeq := strings.Split(strings.TrimRight(string(wantTok), "\n"), "\n")
	chars := vocabChars(m, tw.Classes)
	var gotSeq []string
	for idx, tok := range seq.Tokens {
		if idx > 0 && tok == tw.EOS {
			break
		}
		if tok == 0 {
			continue
		}
		gotSeq = append(gotSeq, chars[tok])
	}
	if len(gotSeq) != len(wantSeq) {
		t.Errorf("token 步数 = %d, 期望 %d\ngot  = %v\nwant = %v", len(gotSeq), len(wantSeq), gotSeq, wantSeq)
	} else {
		for i := range gotSeq {
			if gotSeq[i] != wantSeq[i] {
				t.Errorf("token[%d] = %q, 期望 %q", i, gotSeq[i], wantSeq[i])
			}
		}
	}

	// softmax 概率与 bbox
	wantProbs := readDumpF32(t, prefix+".probs")
	wantBBox := readDumpF32(t, prefix+".bbox")
	steps := len(seq.Tokens)
	if len(wantBBox) < steps*8 {
		t.Fatalf("bbox dump 步数不足: %d < %d", len(wantBBox)/8, steps)
	}
	maxBox := 0.0
	for i := 0; i < steps; i++ {
		for j := 0; j < 8; j++ {
			if d := math.Abs(float64(seq.Boxes[i][j] - wantBBox[i*8+j])); d > maxBox {
				maxBox = d
			}
		}
	}
	if maxBox > 1e-3 {
		t.Errorf("bbox 最大绝对差 %.3e > 1e-3", maxBox)
	}
	maxProb := compareProbs(seq, wantProbs, steps)
	if maxProb > 1e-3 {
		t.Errorf("softmax 概率最大绝对差 %.3e > 1e-3", maxProb)
	}
	t.Logf("步数 %d,enc HW %d,bbox 最大差 %.3e,概率最大差 %.3e", steps, hw, maxBox, maxProb)
}

func compareProbs(seq *pipeline.TableSeq, want []float32, steps int) float64 {
	max := 0.0
	for i := 0; i < steps; i++ {
		row := append([]float32(nil), seq.Logits[i]...)
		var sum float64
		m := row[0]
		for _, v := range row {
			if v > m {
				m = v
			}
		}
		for j := range row {
			row[j] = float32(math.Exp(float64(row[j] - m)))
			sum += float64(row[j])
		}
		for j := range row {
			if d := math.Abs(float64(row[j]/float32(sum)) - float64(want[i*50+j])); d > max {
				max = d
			}
		}
	}
	return max
}

func outFlat(t *testing.T, tens *tensors.Tensor) ([]float32, error) {
	t.Helper()
	var out []float32
	err := tens.ConstFlatData(func(flat any) {
		out = flat.([]float32)
	})
	return out, err
}

// vocabChars 取模型词表(BOS + character + EOS),与引擎同一逻辑的测试版。
func vocabChars(m *onnx.Model, classes int) []string {
	chars := []string{"sos"}
	if line := m.Metadata["character"]; line != "" {
		for start, i := 0, 0; i <= len(line); i++ {
			if i == len(line) || line[i] == '\n' {
				if i > start {
					chars = append(chars, line[start:i])
				}
				start = i + 1
			}
		}
	}
	chars = append(chars, "eos")
	if len(chars) != classes {
		panic(fmt.Sprintf("词表 %d != %d", len(chars), classes))
	}
	return chars
}
