package pipeline_test

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/ocr"
)

// TestO7Eval 端到端 O7 对拍:Go 管线 vs 官方管线参照(pipeline_ref.py 产出)。
// 环境变量:OWL_S0B_MODELS(模型目录,含 dict.txt)、OWL_S0B_REF(ref.json)、
// OWL_S0B_IMGS(测试图目录)。
// 指标:IoU≥0.5 配对率、配对框 IoU 均值、文本完全一致率、未配对框率。
func TestO7Eval(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	refPath := os.Getenv("OWL_S0B_REF")
	imgDir := os.Getenv("OWL_S0B_IMGS")
	if models == "" || refPath == "" || imgDir == "" {
		t.Skip("需要 OWL_S0B_MODELS/OWL_S0B_REF/OWL_S0B_IMGS")
	}
	data, err := os.ReadFile(refPath)
	if err != nil {
		t.Fatalf("读参照: %v", err)
	}
	var refs []struct {
		Image  string    `json:"image"`
		Polys  [][][]int `json:"polys"`
		Texts  []string  `json:"texts"`
		Scores []float64 `json:"scores"`
		Angles []int     `json:"angles"`
	}
	if err := json.Unmarshal(data, &refs); err != nil {
		t.Fatalf("解析参照: %v", err)
	}

	opts := []ocr.Option{ocr.WithModelDir(models)}
	if os.Getenv("OWL_S0B_NO_CLS") != "" {
		opts = append(opts, ocr.WithTextlineOrientation(false))
	}
	engine, err := ocr.New(opts...)
	if err != nil {
		t.Fatalf("引擎: %v", err)
	}
	defer engine.Close()

	var totalRef, totalGot, totalMatched int
	var iouSum float64
	var textSame, textTotal int
	for _, ref := range refs {
		base := filepath.Base(ref.Image)
		raw, err := os.ReadFile(filepath.Join(imgDir, base))
		if err != nil {
			t.Fatalf("读图 %s: %v", base, err)
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("解码 %s: %v", base, err)
		}
		rgb := imageToRGB(img)
		lines, err := engine.Recognize(rgb)
		if err != nil {
			t.Errorf("%s: 识别失败: %v", base, err)
			continue
		}
		totalRef += len(ref.Polys)
		totalGot += len(lines)
		// 贪心配对(IoU 最大优先)
		used := make([]bool, len(lines))
		matched := make([]int, len(ref.Polys))
		for i := range matched {
			matched[i] = -1
		}
		type pair struct {
			i, j int
			iou  float64
		}
		var pairs []pair
		for i, rp := range ref.Polys {
			var rp2 [][2]float64
			for k, p := range rp {
				if k < 4 {
					rp2 = append(rp2, [2]float64{float64(p[0]), float64(p[1])})
				}
			}
			for j := range lines {
				v := polyIoU(rp2, lines[j].Poly)
				if v >= 0.5 {
					pairs = append(pairs, pair{i, j, v})
				}
			}
		}
		for _, p := range pairs {
			if matched[p.i] != -1 || used[p.j] {
				continue
			}
			matched[p.i] = p.j
			used[p.j] = true
			iouSum += p.iou
			totalMatched++
			textTotal++
			if ref.Texts[p.i] == lines[p.j].Text {
				textSame++
			} else {
				t.Logf("%s 框 %d 文本不同: ref=%q got=%q", base, p.i, ref.Texts[p.i], lines[p.j].Text)
			}
		}
		if os.Getenv("OWL_S0B_VERBOSE") != "" {
			for i, l := range lines {
				t.Logf("  got[%d] score=%.3f text=%q poly=%v", i, l.Score, l.Text, l.Poly)
			}
			for i, rp := range ref.Polys {
				t.Logf("  ref[%d] %v %q", i, rp, ref.Texts[i])
			}
			t.Logf("  ref angles=%v", ref.Angles)
		}
		t.Logf("%s: 参照 %d 框, Go %d 框, 配对 %d", base, len(ref.Polys), len(lines), func() int {
			n := 0
			for _, m := range matched {
				if m != -1 {
					n++
				}
			}
			return n
		}())
	}
	if totalRef == 0 {
		t.Fatal("无参照框")
	}
	paired := float64(totalMatched) / float64(totalRef)
	avgIou := 0.0
	if totalMatched > 0 {
		avgIou = iouSum / float64(totalMatched)
	}
	textRate := 1.0
	if textTotal > 0 {
		textRate = float64(textSame) / float64(textTotal)
	}
	unpaired := 1.0
	if totalRef > 0 {
		unpaired = 1 - paired
	}
	t.Logf("O7: 配对率 %.4f, 配对框 IoU 均值 %.4f, 文本一致率 %.4f(%d/%d), 未配对率 %.4f",
		paired, avgIou, textRate, textSame, textTotal, unpaired)
	if paired < 0.95 {
		t.Errorf("配对率 %.4f < 0.95(未达 O7 的 0.9 界,先看差异)", paired)
	}
	if avgIou < 0.99 {
		t.Logf("配对框 IoU 均值 %.4f(O7 目标 ≥0.99)", avgIou)
	}
	if textRate < 0.999 {
		t.Logf("文本一致率 %.4f(O7 目标 ≥99.9%%)", textRate)
	}
}

func polyIoU(a [][2]float64, b [4][2]float64) float64 {
	pa := a
	var pb [][2]float64
	for _, p := range b {
		pb = append(pb, [2]float64{p[0], p[1]})
	}
	aa := shoelace(pa)
	ab := shoelace(pb)
	if aa <= 0 || ab <= 0 {
		return 0
	}
	// 凸多边形交:Sutherland–Hodgman 用 a 裁 b
	inter := clipConvex(pb, pa)
	if len(inter) < 3 {
		return 0
	}
	ai := shoelace(inter)
	return ai / (aa + ab - ai)
}

func shoelace(p [][2]float64) float64 {
	var s float64
	for i := range p {
		j := (i + 1) % len(p)
		s += p[i][0]*p[j][1] - p[j][0]*p[i][1]
	}
	return math.Abs(s) / 2
}

func clipConvex(subject, clip [][2]float64) [][2]float64 {
	out := subject
	n := len(clip)
	for i := 0; i < n && len(out) >= 3; i++ {
		a1, a2 := clip[i], clip[(i+1)%n]
		in := make([]bool, len(out))
		for k, p := range out {
			in[k] = cross(a1, a2, p) >= 0
		}
		var next [][2]float64
		for k := 0; k < len(out); k++ {
			cur, nxt := out[k], out[(k+1)%len(out)]
			if in[k] {
				next = append(next, cur)
			}
			if in[k] != in[(k+1)%len(out)] {
				next = append(next, lineX(a1, a2, cur, nxt))
			}
		}
		out = next
	}
	return out
}

func cross(a, b, p [2]float64) float64 {
	return (b[0]-a[0])*(p[1]-a[1]) - (b[1]-a[1])*(p[0]-a[0])
}

func lineX(a1, a2, c1, c2 [2]float64) [2]float64 {
	d1 := cross(a1, a2, c1)
	d2 := cross(a1, a2, c2)
	t := d1 / (d1 - d2)
	return [2]float64{c1[0] + t*(c2[0]-c1[0]), c1[1] + t*(c2[1]-c1[1])}
}

func imageToRGB(img image.Image) *imops.Image {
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
