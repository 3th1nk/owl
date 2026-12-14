// 版面模型（PP-DocLayoutV2）与 onnxruntime 的数值对拍（M1/M2 模式）：
// 参照由 dump 脚本落盘（单页一次前向），Go 侧 CompileLayout 全图编译，
// 对齐 [N,8] 检测行（class/score/框/阅读序 key）与 [B] 逐页框数。
// 门控环境变量：
//
//	OWL_LAYOUT_REF  参照 dump 前缀（.image/.imshape/.scale/.dets/.counts）
//	OWL_LAYOUT_MODEL 版面 ONNX 路径（缺省 /tmp/layout-onnx/pp_doc_layoutv2.onnx，
//	                 官方 Apache-2.0 权重，获取方式见 AGENTS.md 版面模型批条目）
package build_test

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

func readF32(t *testing.T, path string) []float32 {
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

func TestLayoutReferenceCompare(t *testing.T) {
	prefix := os.Getenv("OWL_LAYOUT_REF")
	if prefix == "" {
		t.Skip("未设 OWL_LAYOUT_REF(参照 dump 前缀),跳过")
	}
	modelPath := os.Getenv("OWL_LAYOUT_MODEL")
	if modelPath == "" {
		modelPath = "/tmp/layout-onnx/pp_doc_layoutv2.onnx"
	}
	nchw := readF32(t, prefix+".image")
	imShape := readF32(t, prefix+".imshape")
	scale := readF32(t, prefix+".scale")
	wantDets := readF32(t, prefix+".dets")
	rawCounts, err := os.ReadFile(prefix + ".counts")
	if err != nil {
		t.Skipf("无 counts: %v", err)
	}
	const b, c, hh, w = 1, 3, 800, 800
	if len(nchw) != b*c*hh*w {
		t.Fatalf("image dump 尺寸 %d != %d", len(nchw), b*c*hh*w)
	}
	nhwc := make([]float32, len(nchw))
	for cc := 0; cc < c; cc++ {
		for y := 0; y < hh; y++ {
			for x := 0; x < w; x++ {
				nhwc[(((y)*w)+x)*c+cc] = nchw[(((cc)*hh+y)*w)+x]
			}
		}
	}

	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("后端: %v", err)
	}
	data, err := os.ReadFile(modelPath)
	if err != nil {
		t.Skipf("无模型: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("解析: %v", err)
	}
	exec, err := build.CompileLayout(backend, m, build.Options{BatchSize: 1})
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	defer exec.Finalize()
	// 输入按图声明序（im_shape/image/scale_factor）；image 物理 NHWC。
	outs := exec.MustRunLayout(
		tensors.FromFlatDataAndDimensions(imShape, 1, 2),
		tensors.FromFlatDataAndDimensions(nhwc, b, hh, w, c),
		tensors.FromFlatDataAndDimensions(scale, 1, 2),
	)
	if len(outs) != 2 {
		t.Fatalf("输出 %d != 2", len(outs))
	}
	var gotDets []float32
	if err := outs[0].ConstFlatData(func(v any) { gotDets = v.([]float32) }); err != nil {
		t.Fatal(err)
	}
	if len(gotDets) != len(wantDets) {
		t.Fatalf("dets 元素数 %d != %d", len(gotDets), len(wantDets))
	}
	// 集合配对对拍：行序由 TopK/argsort 平局决定（owl 侧按 order key 重排，
	// 行序无关），逐行贪心配对后比 L∞ 距离。
	// 1e-2：跨引擎浮点累积差（gomlx vs ort 归约顺序），阅读序排序间隔
	// 实测 ≥2.7e-2，远大于该阈值
	const tol = 1e-2
	cols := outs[0].Shape().Dimensions[1]
	rows := len(wantDets) / cols
	type pair struct {
		d    float64
		g, w int
	}
	var pairs []pair
	for i := 0; i < rows; i++ {
		for j := 0; j < rows; j++ {
			m := 0.0
			for k := 0; k < cols; k++ {
				if d := math.Abs(float64(gotDets[i*cols+k] - wantDets[j*cols+k])); d > m {
					m = d
				}
			}
			pairs = append(pairs, pair{m, i, j})
		}
	}
	sort.Slice(pairs, func(a, b int) bool { return pairs[a].d < pairs[b].d })
	usedG := map[int]bool{}
	usedW := map[int]bool{}
	maxDiff := 0.0
	unmatched := 0
	gotDist := map[int]float64{}
	for _, p := range pairs {
		if usedG[p.g] || usedW[p.w] {
			continue
		}
		usedG[p.g] = true
		usedW[p.w] = true
		gotDist[p.g] = p.d
		if p.d > maxDiff {
			maxDiff = p.d
		}
		if p.d > tol {
			unmatched++
		}
	}
	var gotCounts []int32
	if err := outs[1].ConstFlatData(func(v any) {
		switch x := v.(type) {
		case []int32:
			gotCounts = x
		case []int64:
			gotCounts = make([]int32, len(x))
			for i, y := range x {
				gotCounts[i] = int32(y)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	wantCounts := make([]int32, len(rawCounts)/4)
	for i := range wantCounts {
		wantCounts[i] = int32(binary.LittleEndian.Uint32(rawCounts[4*i:]))
	}
	okCounts := len(gotCounts) == len(wantCounts)
	if okCounts {
		for i := range wantCounts {
			if gotCounts[i] != wantCounts[i] {
				okCounts = false
			}
		}
	}
	if unmatched > 0 || !okCounts {
		// 诊断：配对超阈行的逐列差模式（找系统性偏移）
		badList := []int{}
		for i := 0; i < rows; i++ {
			if gotDist[i] > tol {
				badList = append(badList, i)
			}
		}
		// 最差 4 行优先
		sort.Slice(badList, func(a, b int) bool { return gotDist[badList[a]] > gotDist[badList[b]] })
		for _, i := range badList {
			if len(badList) > 0 && i != badList[0] && i != badList[1] && i != badList[2] && i != badList[3] {
				continue
			}
			bestJ, bestD := -1, math.Inf(1)
			for j := 0; j < rows; j++ {
				m := 0.0
				for k := 0; k < cols; k++ {
					if d := math.Abs(float64(gotDets[i*cols+k] - wantDets[j*cols+k])); d > m {
						m = d
					}
				}
				if m < bestD {
					bestD, bestJ = m, j
				}
			}
			var cols80 []string
			for k := 0; k < cols; k++ {
				cols80 = append(cols80, fmt.Sprintf("c%d:%.3f/%.3f", k, gotDets[i*cols+k], wantDets[bestJ*cols+k]))
			}
			t.Logf("unmatched got行%d vs want行%d (L∞=%.3f): %v", i, bestJ, bestD, cols80)
			if i > 12 {
				break
			}
		}
		t.Errorf("配对超阈 %d/%d，配对最大差 %.3e，counts 一致=%v", unmatched, rows, maxDiff, okCounts)
	}
	t.Logf("dets %d 行集合配对，配对最大差 %.3e，超阈 %d，counts 一致=%v", rows, maxDiff, unmatched, okCounts)
}
