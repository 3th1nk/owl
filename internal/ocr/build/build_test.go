package build

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

// tensorFile 为 ort_dump.py 落盘的张量：magic + ndim + dims + float32(NCHW 顺序)。
func readTensorFile(t *testing.T, path string) ([]int, []float32) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("读 %s: %v（参照数据未生成, 见 tools/ocr-bench/ort_dump.py）", path, err)
	}
	if string(data[:7]) != "OWLDMP1" {
		t.Fatalf("%s 魔数不符", path)
	}
	ndim := int(int32(binary.LittleEndian.Uint32(data[7:])))
	dims := make([]int, ndim)
	for i := 0; i < ndim; i++ {
		dims[i] = int(int32(binary.LittleEndian.Uint32(data[11+4*i:])))
	}
	flat := make([]float32, (len(data)-11-4*ndim)/4)
	for i := range flat {
		flat[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[11+4*ndim+4*i:]))
	}
	total := 1
	for _, d := range dims {
		total *= d
	}
	if total != len(flat) {
		t.Fatalf("%s 数据量 %d != 形状 %v", path, len(flat), dims)
	}
	return dims, flat
}

// nchwToNHWC 把 NCHW 顺序的 float32 重排为 NHWC。
func nchwToNHWC(dims []int, data []float32) ([]int, []float32) {
	n, c, h, w := dims[0], dims[1], dims[2], dims[3]
	out := make([]float32, len(data))
	i := 0
	for y := 0; y < n; y++ {
		for hh := 0; hh < h; hh++ {
			for ww := 0; ww < w; ww++ {
				for cc := 0; cc < c; cc++ {
					out[i] = data[((y*c+cc)*h+hh)*w+ww]
					i++
				}
			}
		}
	}
	return []int{n, h, w, c}, out
}

// nhwcToNCHW 把 NHWC 顺序的 float32 重排回 NCHW（比对用）。
func nhwcToNCHW(dims []int, data []float32) []float32 {
	n, h, w, c := dims[0], dims[1], dims[2], dims[3]
	out := make([]float32, len(data))
	i := 0
	for y := 0; y < n; y++ {
		for cc := 0; cc < c; cc++ {
			for hh := 0; hh < h; hh++ {
				for ww := 0; ww < w; ww++ {
					out[i] = data[((y*h+hh)*w+ww)*c+cc]
					i++
				}
			}
		}
	}
	return out
}

// TestRealModelForward 整模型前向对拍 onnxruntime（M1 验收：最大绝对差 ≤ 1e-3）。
// 环境变量：OWL_S0B_MODELS=模型目录、OWL_S0B_DUMP=参照目录（ort_dump.py 生成）。
// 参照缺：det 1,3,1248,1760；rec 6,3,48,320；cls 1,3,80,160。
func TestRealModelForward(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	dump := os.Getenv("OWL_S0B_DUMP")
	if models == "" || dump == "" {
		t.Skip("未设 OWL_S0B_MODELS/OWL_S0B_DUMP，跳过整模型对拍")
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("后端: %v", err)
	}
	cases := []struct {
		name string
		file []string // ModelScope 原名 / 本机短名
		in   []int    // 逻辑 NCHW 输入形状
		tol  float64
	}{
		{"cls", []string{"ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx", "cls_x1.onnx"}, []int{1, 3, 80, 160}, 1e-3},
		{"rec", []string{"PP-OCRv6_rec_small.onnx", "v6_rec_small.onnx"}, []int{6, 3, 48, 320}, 1e-3},
		{"det", []string{"PP-OCRv6_det_small.onnx", "v6_det_small.onnx"}, []int{1, 3, 1248, 1760}, 1e-3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			for _, n := range tc.file {
				if _, err := os.Stat(filepath.Join(models, n)); err == nil {
					path = filepath.Join(models, n)
					break
				}
			}
			if path == "" {
				t.Skipf("无 %v", tc.file)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Skipf("读模型: %v", err)
			}
			m, err := onnx.Parse(data)
			if err != nil {
				t.Fatalf("解析模型: %v", err)
			}
			inDims, inData := readTensorFile(t, filepath.Join(dump, tc.name, "input.bin"))
			expDims, expData := readTensorFile(t, filepath.Join(dump, tc.name, "expect.bin"))
			for i := range inDims {
				if inDims[i] != tc.in[i] {
					t.Fatalf("参照输入 %v 与用例 %v 不符", inDims, tc.in)
				}
			}

			compiled, err := Compile(backend.(compute.Backend), m, Options{
				BatchSize: tc.in[0],
				InputNCHW: tc.in,
			})
			if err != nil {
				t.Fatalf("编译: %v", err)
			}
			defer compiled.Finalize()

			physDims, physData := nchwToNHWC(tc.in, inData)
			in := tensors.FromFlatDataAndDimensions(physData, physDims...)
			out := compiled.MustRun(in)
			var outData []float32
			if err := out.ConstFlatData(func(flat any) {
				outData = flat.([]float32)
			}); err != nil {
				t.Fatalf("读输出: %v", err)
			}
			// 输出已是逻辑 NCHW 布局（Compile 约定），直接比对
			got := outData
			if out.Shape().Size() != len(expData) {
				t.Fatalf("输出元素数 %d 与参照 %d 不符", out.Shape().Size(), len(expData))
			}
			if out.Rank() == 4 {
				d := out.Shape().Dimensions
				if d[0] != expDims[0] || d[1] != expDims[1] || d[2] != expDims[2] || d[3] != expDims[3] {
					t.Fatalf("输出形状 %v 与参照 %v 不符", d, expDims)
				}
			}
			var maxDiff float64
			var argmaxMiss int
			for i := range got {
				diff := math.Abs(float64(got[i]) - float64(expData[i]))
				if diff > maxDiff {
					maxDiff = diff
				}
			}
			// greedy argmax 逐位置一致性（rec 的 CTC 解码等价于沿类轴 argmax）
			if out.Rank() >= 2 && out.Rank() <= 3 && len(got) == len(expData) {
				last := expDims[len(expDims)-1]
				for b := 0; b*last < len(got); b++ {
					bg, be := got[b*last:(b+1)*last], expData[b*last:(b+1)*last]
					ag, ae := argmaxF(bg), argmaxF(be)
					if ag != ae {
						argmaxMiss++
					}
				}
			}
			if maxDiff > tc.tol {
				t.Errorf("最大绝对差 %g > %g", maxDiff, tc.tol)
			}
			if argmaxMiss > 0 {
				t.Errorf("argmax 不一致位置 %d", argmaxMiss)
			}
			t.Logf("%s: 最大绝对差 %g, argmax 不一致 %d", tc.name, maxDiff, argmaxMiss)
		})
	}
}

func argmaxF(v []float32) int {
	best, bi := float32(math.Inf(-1)), 0
	for i, x := range v {
		if x > best {
			best, bi = x, i
		}
	}
	return bi
}

var _ = fmt.Sprintf

// TestDumpNode 分层对拍用：以指定节点为输出跑前向，把物理数据落盘
// （OWL_S0B_NODE=节点名，OWL_S0B_OUT=输出文件，OWL_S0B_DUMP 取输入）。
func TestDumpNode(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	dump := os.Getenv("OWL_S0B_DUMP")
	node := os.Getenv("OWL_S0B_NODE")
	outPath := os.Getenv("OWL_S0B_OUT")
	if models == "" || dump == "" || node == "" || outPath == "" {
		t.Skip("需要 OWL_S0B_MODELS/OWL_S0B_DUMP/OWL_S0B_NODE/OWL_S0B_OUT")
	}
	cases := map[string]struct {
		files []string
		in    []int
	}{
		"det": {[]string{"PP-OCRv6_det_small.onnx", "v6_det_small.onnx"}, []int{1, 3, 1248, 1760}},
		"rec": {[]string{"PP-OCRv6_rec_small.onnx", "v6_rec_small.onnx"}, []int{6, 3, 48, 320}},
		"cls": {[]string{"ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx", "cls_x1.onnx"}, []int{1, 3, 80, 160}},
	}
	tc, ok := cases[os.Getenv("OWL_S0B_MODEL")]
	if !ok {
		t.Skip("OWL_S0B_MODEL 须为 det/rec/cls")
	}
	var path string
	for _, n := range tc.files {
		if _, err := os.Stat(filepath.Join(models, n)); err == nil {
			path = filepath.Join(models, n)
			break
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读模型: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("解析: %v", err)
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("后端: %v", err)
	}
	inDims, inData := readTensorFile(t, filepath.Join(dump, os.Getenv("OWL_S0B_MODEL"), "input.bin"))
	compiled, err := Compile(backend, m, Options{BatchSize: tc.in[0], InputNCHW: tc.in, DebugOutput: node})
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	defer compiled.Finalize()
	physDims, physData := nchwToNHWC(tc.in, inData)
	_ = inDims
	out := compiled.MustRun(tensors.FromFlatDataAndDimensions(physData, physDims...))
	var od []float32
	if err := out.ConstFlatData(func(f any) { od = f.([]float32) }); err != nil {
		t.Fatalf("读输出: %v", err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("写: %v", err)
	}
	defer f.Close()
	binary.Write(f, binary.LittleEndian, uint32(len(out.Shape().Dimensions)))
	for _, d := range out.Shape().Dimensions {
		binary.Write(f, binary.LittleEndian, uint32(d))
	}
	for _, v := range od {
		binary.Write(f, binary.LittleEndian, v)
	}
	t.Logf("节点 %s 形状 %v -> %s", node, out.Shape().Dimensions, outPath)
}

// TestBenchModel 整模型延迟（M1 性能防回退；正式验收在 Linux 测试机）。
// OWL_S0B_MODELS/OWL_S0B_DUMP 环境变量同 TestRealModelForward。
func TestBenchModel(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	dump := os.Getenv("OWL_S0B_DUMP")
	if models == "" || dump == "" {
		t.Skip("未设 OWL_S0B_MODELS/OWL_S0B_DUMP，跳过性能基线")
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("后端: %v", err)
	}
	cases := []struct {
		name string
		file []string
		in   []int
	}{
		{"cls", []string{"ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx", "cls_x1.onnx"}, []int{1, 3, 80, 160}},
		{"rec", []string{"PP-OCRv6_rec_small.onnx", "v6_rec_small.onnx"}, []int{6, 3, 48, 320}},
		{"det", []string{"PP-OCRv6_det_small.onnx", "v6_det_small.onnx"}, []int{1, 3, 1248, 1760}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			for _, n := range tc.file {
				if _, err := os.Stat(filepath.Join(models, n)); err == nil {
					path = filepath.Join(models, n)
					break
				}
			}
			if path == "" {
				t.Skipf("无 %v", tc.file)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读模型: %v", err)
			}
			m, err := onnx.Parse(data)
			if err != nil {
				t.Fatalf("解析: %v", err)
			}
			compiled, err := Compile(backend, m, Options{BatchSize: tc.in[0], InputNCHW: tc.in})
			if err != nil {
				t.Fatalf("编译: %v", err)
			}
			defer compiled.Finalize()
			_, inData := readTensorFile(t, filepath.Join(dump, tc.name, "input.bin"))
			physDims, physData := nchwToNHWC(tc.in, inData)
			in := tensors.FromFlatDataAndDimensions(physData, physDims...)
			compiled.MustRun(in) // 预热（含编译）
			t0 := time.Now()
			iters := 0
			for time.Since(t0) < 1500*time.Millisecond {
				compiled.MustRun(in)
				iters++
			}
			ms := float64(time.Since(t0).Microseconds()) / 1000 / float64(iters)
			t.Logf("%s: %.1f ms/次（%d 次）", tc.name, ms, iters)
		})
	}
}
