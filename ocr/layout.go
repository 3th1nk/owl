package ocr

// PP-DocLayoutV2 版面检测（P0-1 版面模型批）：区域路由、标题信号与阅读序。
// 权重不内嵌（204MB）：owl.WithLayoutModelDir 指定目录，文件名 layout.onnx
// （官方 Apache-2.0 权重 PaddlePaddle/PP-DocLayoutV2_onnx，来源与 SHA-256
// 见 docs/models.md）。输入 800×800，BGR + ×1/255；缩放用 imops 双线性
// （MinerU 用 Lanczos，降采样差异对 mAP 影响可忽略）。坐标在图内已按
// scale_factor 还原到原图尺度，无需后处理缩放。

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// layoutSide 为版面模型固定输入边长。
const layoutSide = 800

// layoutLabels 为 PP-DocLayoutV2 的 25 类版面类别（inference.yml 原文序）。
var layoutLabels = [...]string{
	"abstract", "algorithm", "aside_text", "chart", "content", "display_formula",
	"doc_title", "figure_title", "footer", "footer_image", "footnote", "formula_number",
	"header", "header_image", "image", "inline_formula", "number", "paragraph_title",
	"reference", "reference_content", "seal", "table", "text", "vertical_text",
	"vision_footnote",
}

// layoutThresh 为逐类准入阈值（随 MinerU 缺省：摘要 0.5，正文/标题/行间公式/
// 竖排文本 0.4，其余 0.45）。
var layoutThresh = map[int]float64{
	0: 0.5, 5: 0.4, 6: 0.4, 17: 0.4, 22: 0.4, 23: 0.4,
}

const layoutDefaultThresh = 0.45

// layout 惰性编译版面模型（外部目录加载）。
func (e *Engine) layout() (*build.LayoutCompiled, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.layoutExec != nil {
		return e.layoutExec, nil
	}
	if e.opts.LayoutModelDir == "" {
		return nil, errInvalid("版面模型未配置: 需 WithLayoutModelDir 指定 layout.onnx 所在目录")
	}
	data, err := readModel(e.opts.LayoutModelDir, "layout.onnx")
	if err != nil {
		return nil, fmt.Errorf("ocr: layout model: %w", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("ocr: parse layout model: %w", err)
	}
	exec, err := build.CompileLayout(e.backend, m, build.Options{BatchSize: 1, DwGrouped: e.dwGrouped})
	if err != nil {
		return nil, fmt.Errorf("ocr: compile layout model: %w", err)
	}
	e.layoutExec = exec
	return exec, nil
}

// RecognizeLayout 识别一张图的版面区域（坐标为原图像素）。rgb 为
// 8 位 RGB，行优先 H×W×3。
func (e *Engine) RecognizeLayout(w, h int, rgb []uint8) ([]owl.LayoutRegion, error) {
	im := &imops.Image{W: w, H: h, RGB: rgb}
	exec, err := e.layout()
	if err != nil {
		return nil, err
	}
	// 前处理：双线性缩放到 800×800，RGB→BGR，×1/255，NHWC 物理
	sm := imops.ResizeF32(im, layoutSide, layoutSide)
	arr := make([]float32, layoutSide*layoutSide*3)
	for i := 0; i < layoutSide*layoutSide; i++ {
		arr[i*3+0] = sm[i*3+2] / 255
		arr[i*3+1] = sm[i*3+1] / 255
		arr[i*3+2] = sm[i*3+0] / 255
	}
	imShape := []float32{layoutSide, layoutSide}
	scale := []float32{float32(layoutSide) / float32(im.H), float32(layoutSide) / float32(im.W)}
	if p := os.Getenv("OWL_LAYOUT_DUMP"); p != "" {
		os.WriteFile(p+"_rgb.raw", im.RGB, 0644)
		b := make([]byte, len(arr)*4)
		for i, v := range arr {
			binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
		}
		os.WriteFile(p+"_arr.f32", b, 0644)
		os.WriteFile(p+"_meta.txt", []byte(fmt.Sprintf("%d %d\n", im.W, im.H)), 0644)
	}
	outs := exec.MustRunLayout(
		tensors.FromFlatDataAndDimensions(imShape, 1, 2),
		tensors.FromFlatDataAndDimensions(arr, 1, layoutSide, layoutSide, 3),
		tensors.FromFlatDataAndDimensions(scale, 1, 2),
	)
	var dets []float32
	if err := outs[0].ConstFlatData(func(v any) {
		if f, ok := v.([]float32); ok {
			dets = f
		}
	}); err != nil {
		return nil, err
	}
	const cols = 8
	rows := len(dets) / cols
	out := make([]owl.LayoutRegion, 0, 32)
	for i := 0; i < rows; i++ {
		if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			cid := int(dets[i*cols+0])
			if cid < len(layoutLabels) && dets[i*cols+1] > 0.4 {
				fmt.Printf("[dbg-region] %s %.2f box=%v\n", layoutLabels[cid], dets[i*cols+1],
					[4]float64{float64(dets[i*cols+2]), float64(dets[i*cols+3]), float64(dets[i*cols+4]), float64(dets[i*cols+5])})
			}
		}
		cid := int(dets[i*cols+0])
		score := float64(dets[i*cols+1])
		th := layoutDefaultThresh
		if t, ok := layoutThresh[cid]; ok {
			th = t
		}
		if score < th || cid >= len(layoutLabels) {
			continue
		}
		out = append(out, owl.LayoutRegion{
			Class:  layoutLabels[cid],
			Score:  score,
			Box:    [4]float64{float64(dets[i*cols+2]), float64(dets[i*cols+3]), float64(dets[i*cols+4]), float64(dets[i*cols+5])},
			OrderA: float64(dets[i*cols+6]),
			OrderB: float64(dets[i*cols+7]),
		})
	}
	return out, nil
}

// RecognizeLayoutPage 实现 owl.LayoutEngine 接口。
func (e *Engine) RecognizeLayoutPage(w, h int, rgb []uint8) ([]owl.LayoutRegion, error) {
	return e.RecognizeLayout(w, h, rgb)
}

// RecognizeTableRegion 实现 owl.TableRecognizer 接口：裁剪版面表格区域，
// 区域内 OCR 行随裁剪平移后交 SLANet 做单元格文本匹配，出逻辑网格单元格。
func (e *Engine) RecognizeTableRegion(w, h int, rgb []uint8, box [4]float64, lines []owl.OCRLine) ([]owl.LayoutTableCell, error) {
	x0 := int(math.Floor(math.Max(0, box[0])))
	y0 := int(math.Floor(math.Max(0, box[1])))
	x1 := int(math.Ceil(math.Min(float64(w), box[2])))
	y1 := int(math.Ceil(math.Min(float64(h), box[3])))
	cw, ch := x1-x0, y1-y0
	if cw < 60 || ch < 60 {
		return nil, nil
	}
	crop := make([]uint8, cw*ch*3)
	for y := 0; y < ch; y++ {
		srcBase := (y0+y)*w + x0
		dstBase := y * cw * 3
		for x := 0; x < cw; x++ {
			crop[dstBase+x*3] = rgb[(srcBase+x)*3]
			crop[dstBase+x*3+1] = rgb[(srcBase+x)*3+1]
			crop[dstBase+x*3+2] = rgb[(srcBase+x)*3+2]
		}
	}
	var cropLines []Line
	sumV, sumH := 0.0, 0.0
	for _, ol := range lines {
		inside := true
		poly := ol.Poly
		for i := range poly {
			px, py := poly[i][0]-float64(x0), poly[i][1]-float64(y0)
			if px < 0 || py < 0 || px > float64(cw) || py > float64(ch) {
				inside = false
				break
			}
			poly[i][0], poly[i][1] = px, py
		}
		if !inside {
			continue
		}
		// 方向统计：包围盒高 > 2×宽 的行计为竖行；另累计两个方向的
		// 总长度（sumV/sumH）供判据与调试使用
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, pt := range poly {
			minx = math.Min(minx, pt[0])
			miny = math.Min(miny, pt[1])
			maxx = math.Max(maxx, pt[0])
			maxy = math.Max(maxy, pt[1])
		}
		w, h := maxx-minx, maxy-miny
		if h > 2*w {
			sumV += h
		} else {
			sumH += w
		}
		cropLines = append(cropLines, Line{Poly: poly, Text: ol.Text})
	}
	if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[dbg] 表格区域 %v 行=%d 竖行=%d sumV=%.0f sumH=%.0f\n", box, len(cropLines), countVerticalLines(cropLines), sumV, sumH)
	}
	// 旋转表与 wire-less 表兜底统一由 RecognizeTableCrop 处理
	res, err := e.RecognizeTableCrop(cw, ch, crop, cropLines)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	out := make([]owl.LayoutTableCell, 0, len(res.Cells))
	for _, c := range res.Cells {
		if c.Text == "" {
			continue
		}
		out = append(out, owl.LayoutTableCell{
			Row: c.Row, Col: c.Col, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Text: c.Text,
		})
	}
	return out, nil
}

// RecognizeTableCrop 识别一张表格区域裁剪图与其内文本行（坐标为 im
// 像素系）。含方向归正：行以竖排为主（包围盒高>2×宽者过半）时，顺/逆
// 时针各试一次转正后识别，方向取严格匹配行数高者（方向正确时行落格率
// 高，错误方向竖条与横格交叠接近零），平局取顺时针。网格语义（行/列/
// 跨度/文本）不受旋转影响，无需坐标还原。对齐 MinerU 的 0/90/270° 口径。
//
// wire-less 表（无格线、点线或空白分列）由 RecognizeTable 内部的几何
// 兜底处理（见 table_geo.go）。
func (e *Engine) RecognizeTableCrop(w, h int, rgb []uint8, lines []Line) (*TableResult, error) {
	if w <= 0 || h <= 0 || len(rgb) == 0 {
		return nil, nil
	}
	im := &imops.Image{W: w, H: h, RGB: rgb}
	vertical := countVerticalLines(lines)
	if len(lines) > 0 && vertical*2 > len(lines) {
		bestScore := -1
		var dbgScores [2]int
		var res *TableResult
		for di, cwDir := range [2]bool{true, false} {
			rc, rw, rh := rotCrop(im.RGB, im.W, im.H, cwDir)
			rl := rotLines(lines, im.W, im.H, cwDir)
			r2, err := e.RecognizeTable(rw, rh, rc, rl)
			if err != nil || r2 == nil {
				continue
			}
			dbgScores[di] = rotMatchScore(r2.Cells, rl)
			if dbgScores[di] > bestScore {
				res, bestScore = r2, dbgScores[di]
			}
		}
		if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "[dbg] 旋转试选 cw=%d ccw=%d\n", dbgScores[0], dbgScores[1])
		}
		return res, nil
	}
	return e.RecognizeTable(im.W, im.H, im.RGB, lines)
}

// countVerticalLines 统计竖排行数（包围盒高 > 2×宽）——旋转表的判据。
func countVerticalLines(lines []Line) int {
	n := 0
	for _, l := range lines {
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, p := range l.Poly {
			minx = math.Min(minx, p[0])
			miny = math.Min(miny, p[1])
			maxx = math.Max(maxx, p[0])
			maxy = math.Max(maxy, p[1])
		}
		if maxy-miny > 2*(maxx-minx) {
			n++
		}
	}
	return n
}

// rotCrop 裁剪图旋转 90°：cwDir=顺时针（新 row=x、col=旧高-1-y），
// 否则逆时针（新 row=旧宽-1-x、col=y）；新图宽高恒为 (旧高, 旧宽)。
func rotCrop(crop []uint8, cw, ch int, cwDir bool) ([]uint8, int, int) {
	rot := make([]uint8, len(crop))
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			src := (y*cw + x) * 3
			var dst int
			if cwDir {
				dst = (x*ch + (ch - 1 - y)) * 3
			} else {
				dst = ((cw-1-x)*ch + y) * 3
			}
			rot[dst] = crop[src]
			rot[dst+1] = crop[src+1]
			rot[dst+2] = crop[src+2]
		}
	}
	return rot, ch, cw
}

// rotLines 行框随裁剪同向旋转。Poly 是定长数组，先逐行值拷贝再改
// （直接改会污染原切片，第二个方向会拿到已旋转的坐标）。
func rotLines(lines []Line, cw, ch int, cwDir bool) []Line {
	out := make([]Line, len(lines))
	for i := range lines {
		out[i] = lines[i]
		for j := range out[i].Poly {
			px, py := out[i].Poly[j][0], out[i].Poly[j][1]
			if cwDir {
				out[i].Poly[j][0], out[i].Poly[j][1] = float64(ch)-1-py, px
			} else {
				out[i].Poly[j][0], out[i].Poly[j][1] = py, float64(cw)-1-px
			}
		}
	}
	return out
}

// rotMatchScore 严格匹配行数：行 AABB 与某单元格 Box（裁剪图原尺寸
// 系）IoU ≥ 0.5 计一格。抗虚假匹配：虚假对齐只能给出低 IoU 的部分
// 交叠，达不到了 0.5。
func rotMatchScore(cells []TableCell, lines []Line) int {
	n := 0
	for _, ln := range lines {
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, pt := range ln.Poly {
			minx = math.Min(minx, pt[0])
			miny = math.Min(miny, pt[1])
			maxx = math.Max(maxx, pt[0])
			maxy = math.Max(maxy, pt[1])
		}
		la := [4]float64{minx, miny, maxx, maxy}
		for _, c := range cells {
			if iouAABB(la, boxAABB(c.Box)) >= 0.5 {
				n++
				break
			}
		}
	}
	return n
}

// boxAABB 四角点取包围盒。
func boxAABB(b [8]float64) [4]float64 {
	minx, miny := math.Inf(1), math.Inf(1)
	maxx, maxy := math.Inf(-1), math.Inf(-1)
	for i := 0; i < 8; i += 2 {
		minx = math.Min(minx, b[i])
		maxx = math.Max(maxx, b[i])
		miny = math.Min(miny, b[i+1])
		maxy = math.Max(maxy, b[i+1])
	}
	return [4]float64{minx, miny, maxx, maxy}
}

// iouAABB 两个包围盒的 IoU。
func iouAABB(a, b [4]float64) float64 {
	iw := math.Min(a[2], b[2]) - math.Max(a[0], b[0])
	ih := math.Min(a[3], b[3]) - math.Max(a[1], b[1])
	if iw <= 0 || ih <= 0 {
		return 0
	}
	inter := iw * ih
	return inter / ((a[2]-a[0])*(a[3]-a[1]) + (b[2]-b[0])*(b[3]-b[1]) - inter)
}
