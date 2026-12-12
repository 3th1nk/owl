package pipeline_test

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

// ---- 参照数据读取(E5 pipeline_ref.py / dbg 脚本落盘)----

func readDump(t *testing.T, path string) []float32 {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("无参照 dump %s: %v", path, err)
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		bits := binary.LittleEndian.Uint32(raw[4*i:])
		out[i] = math.Float32frombits(bits)
	}
	return out
}

func toNHWCFromNCHW(nchw []float32, b, c, h, w int) []float32 {
	out := make([]float32, len(nchw))
	for bb := 0; bb < b; bb++ {
		for cc := 0; cc < c; cc++ {
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					out[(((bb*h)+y)*w+x)*c+cc] = nchw[(((bb*c+cc)*h+y)*w)+x]
				}
			}
		}
	}
	return out
}

func imageToRGBT(t *testing.T, path string) *imops.Image {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("读图 %s: %v", path, err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("解码 %s: %v", path, err)
	}
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	out := &imops.Image{W: w, H: h, RGB: make([]uint8, w*h*3)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			o := (y*w + x) * 3
			out.RGB[o] = uint8(r >> 8)
			out.RGB[o+1] = uint8(g >> 8)
			out.RGB[o+2] = uint8(b >> 8)
		}
	}
	return out
}

func compileDetT(t *testing.T, backend compute.Backend, w, h int) *build.Compiled {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("OWL_S0B_MODELS"), "det.onnx"))
	if err != nil {
		t.Skipf("无 det 模型: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("解析: %v", err)
	}
	c, err := build.Compile(backend, m, build.Options{BatchSize: 1, InputNCHW: []int{1, 3, h, w}})
	if err != nil {
		t.Fatalf("编译: %v", err)
	}
	return c
}

// TestRefDetInput 前处理对拍:Go DetPreprocess vs 参照(E5 cv2,布局对齐后逐位比)。
// 参照:/tmp/s0b-probe/det_input_long.bin(detnorm_long.png 的归一化 NCHW 输入)。
func TestRefDetInput(t *testing.T) {
	refF := readDump(t, "/tmp/s0b-probe/det_input_long.bin")
	const C, H, W = 3, 4000, 224
	rgb := imageToRGBT(t, filepath.Join(os.Getenv("OWL_S0B_IMGS"), "detnorm_long.png"))
	in, err := pipeline.DetPreprocess(rgb)
	if err != nil {
		t.Fatal(err)
	}
	if in.W != W || in.H != H {
		t.Fatalf("Go 前处理尺寸 %dx%d 与参照 %dx%d 不符", in.W, in.H, W, H)
	}
	refNHWC := toNHWCFromNCHW(refF, 1, C, H, W)
	var maxd float64
	diff := 0
	for i := range in.Data {
		d := math.Abs(float64(in.Data[i]) - float64(refNHWC[i]))
		if d > maxd {
			maxd = d
		}
		if d > 0 {
			diff++
		}
	}
	t.Logf("det 输入(布局对齐): 元素 %d, 最大绝对差 %g, 非零差 %d (%.3f%%)",
		len(in.Data), maxd, diff, 100*float64(diff)/float64(len(in.Data)))
}

// TestRefDetProb 同输入下 det 概率图对比(Go 引擎,应为逐位一致或极小)。
func TestRefDetProb(t *testing.T) {
	refInput := readDump(t, "/tmp/s0b-probe/det_input_long.bin")
	refProb := readDump(t, "/tmp/s0b-probe/det_prob_long.bin")
	const C, H, W = 3, 4000, 224
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	c := compileDetT(t, backend.(compute.Backend), W, H)
	defer c.Finalize()
	inNHWC := toNHWCFromNCHW(refInput, 1, C, H, W)
	inT := tensors.FromFlatDataAndDimensions(inNHWC, 1, H, W, C)
	out := c.MustRun(inT)
	var goF []float32
	if err := out.ConstFlatData(func(v any) { goF = v.([]float32) }); err != nil {
		t.Fatal(err)
	}
	var maxd float64
	flip := 0
	for i := range goF {
		d := math.Abs(float64(goF[i]) - float64(refProb[i]))
		if d > maxd {
			maxd = d
		}
		if (goF[i] > 0.3) != (refProb[i] > 0.3) {
			flip++
		}
	}
	t.Logf("同输入 det 概率图: 最大绝对差 %g, 翻转 %d", maxd, flip)
}

// TestRefCrop 裁剪对拍:参照框裁剪图 vs 参照落盘(crop6.bin,逐位一致)。
func TestRefCrop(t *testing.T) {
	refB, err := os.ReadFile("/tmp/s0b-probe/crop6.bin")
	if err != nil {
		t.Skip("无参照 crop")
	}
	const H, W = 46, 528
	rgb := imageToRGBT(t, filepath.Join(os.Getenv("OWL_S0B_IMGS"), "detnorm_long.png"))
	poly := [4][2]float64{{169, 618}, {697, 618}, {697, 664}, {169, 664}}
	var pts [][2]float64
	for i := 0; i < 4; i++ {
		pts = append(pts, poly[i])
	}
	c := pipeline.CropLine(rgb, pts)
	if c.W != W || c.H != H {
		t.Fatalf("裁剪尺寸 %dx%d 与参照 %dx%d 不符", c.W, c.H, W, H)
	}
	diff := 0
	for i := 0; i < len(refB); i++ {
		if c.RGB[i] != refB[i] {
			diff++
		}
	}
	t.Logf("crop6: 差异字节 %d / %d", diff, len(refB))
	if diff > 0 {
		t.Errorf("裁剪与 OpenCV 不一致: %d 字节", diff)
	}
}
