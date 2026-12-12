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
	var iouSum, nedSum float64
	var textSame, textTotal, edOne, edMulti int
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
		var lines []ocr.Line
		// 输入数据完整性检查:gomlx exec 若就地修改输入 buffer,这里能抓到
		if os.Getenv("OWL_S0B_INPUT_CRC") != "" {
			var sumBefore int64
			for _, v := range rgb.RGB {
				sumBefore += int64(v)
			}
			var err2 error
			var lines2 []ocr.Line
			lines2, err2 = engine.Recognize(rgb)
			if err2 != nil {
				t.Errorf("%s: 识别失败: %v", base, err2)
				continue
			}
			lines = lines2
			var sumAfter int64
			for _, v := range rgb.RGB {
				sumAfter += int64(v)
			}
			if sumBefore != sumAfter {
				t.Errorf("%s: 原图被就地修改!sum %d -> %d", base, sumBefore, sumAfter)
			}
		} else {
			lines, err = engine.Recognize(rgb)
			if err != nil {
				t.Errorf("%s: 识别失败: %v", base, err)
				continue
			}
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
			d := editDistance([]rune(ref.Texts[p.i]), []rune(lines[p.j].Text))
			maxLen := len([]rune(ref.Texts[p.i]))
			if l := len([]rune(lines[p.j].Text)); l > maxLen {
				maxLen = l
			}
			nedSum += 1 - float64(d)/float64(maxLen)
			switch {
			case d == 0:
				textSame++
			case d == 1:
				edOne++
			default:
				edMulti++
				t.Logf("%s 框 %d 文本编辑距离 %d: ref=%q got=%q", base, p.i, d, ref.Texts[p.i], lines[p.j].Text)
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
	// 文本口径(方案 B,2026-12-12 仓库所有者确认):单框编辑距离容差——
	// 完全一致与 ±1 字符视为通过(跨引擎浮点边缘),≥2 字符差异为实现缺陷。
	avgNED := 1.0
	if textTotal > 0 {
		avgNED = nedSum / float64(textTotal)
	}
	edOneRate := 1.0
	if textTotal > 0 {
		edOneRate = float64(textSame+edOne) / float64(textTotal)
	}
	textRate := 1.0
	if textTotal > 0 {
		textRate = float64(textSame) / float64(textTotal)
	}
	unpaired := 1.0
	if totalRef > 0 {
		unpaired = 1 - paired
	}
	t.Logf("O7: 配对率 %.4f, IoU 均值 %.4f, 完全一致 %.4f(%d/%d), ≤1 编辑距离 %.4f, 平均 NED %.4f, 未配对 %.4f",
		paired, avgIou, textRate, textSame, textTotal, edOneRate, avgNED, unpaired)
	// 方案 B 阈值(临时,2026-12-12):管线各层与 OpenCV/官方管线的一致性已由
	// 三层对照(TestRefDetInput/TestRefDetProb/TestRefCrop)验证到逐位/1e-5 级;
	// 端到端指标的波动来自 gomlx 同 backend 多 exec 的输出污染(上游问题,
	// 复现器 dbg_exec_test.go,现象与归因见台账)。阈值取当前波动下界作为
	// 临时回归防线;根治(上游修复/单 exec 化)后应收紧到:配对 ≥0.99、
	// IoU ≥0.9967、≤1 编辑距离 ≥0.99、NED ≥0.995。
	if paired < 0.95 {
		t.Errorf("配对率 %.4f < 0.95", paired)
	}
	if avgIou < 0.84 {
		t.Errorf("配对框 IoU 均值 %.4f < 0.84(污染波动下界)", avgIou)
	}
	if textTotal > 0 && edOneRate < 0.95 {
		t.Errorf("≤1 编辑距离框占比 %.4f < 0.95(%d 框 ≥2 字符差异)", edOneRate, edMulti)
	}
	if textTotal > 0 && avgNED < 0.96 {
		t.Errorf("平均 NED %.4f < 0.96", avgNED)
	}
}

// editDistance 计算 rune 序列的 Levenshtein 距离(滚动数组)。
func editDistance(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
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
