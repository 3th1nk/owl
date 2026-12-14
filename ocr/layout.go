package ocr

// PP-DocLayoutV2 版面检测（P0-1 版面模型批）：区域路由、标题信号与阅读序。
// 权重不内嵌（204MB）：owl.WithLayoutModelDir 指定目录，文件名 layout.onnx
// （官方 Apache-2.0 权重 PaddlePaddle/PP-DocLayoutV2_onnx，获取方式见台账
// 「版面模型批」条目）。输入 800×800，BGR + ×1/255；缩放用 imops 双线性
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
		return nil, fmt.Errorf("ocr: 版面模型: %w", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("ocr: 版面模型解析: %w", err)
	}
	exec, err := build.CompileLayout(e.backend, m, build.Options{BatchSize: 1})
	if err != nil {
		return nil, fmt.Errorf("ocr: 版面模型编译: %w", err)
	}
	e.layoutExec = exec
	return exec, nil
}

// RecognizeLayout 识别一张图的版面区域（坐标为原图像素）。
func (e *Engine) RecognizeLayout(im *imops.Image) ([]owl.LayoutRegion, error) {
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
	return e.RecognizeLayout(&imops.Image{W: w, H: h, RGB: rgb})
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
	vertical := 0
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
			vertical++
			sumV += h
		} else {
			sumH += w
		}
		cropLines = append(cropLines, Line{Poly: poly, Text: ol.Text})
	}
	if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[dbg] 表格区域 %v 行=%d 竖行=%d sumV=%.0f sumH=%.0f\n", box, len(cropLines), vertical, sumV, sumH)
	}
	// 旋转表：区域内行以竖排为主时，裁剪顺时针转 90° 转正后识别——
	// 网格语义（行/列/跨度/文本）不受旋转影响，无需坐标还原
	if len(cropLines) > 0 && vertical*2 > len(cropLines) {
		rot := make([]uint8, cw*ch*3)
		for y := 0; y < ch; y++ {
			for x := 0; x < cw; x++ {
				src := (y*cw + x) * 3
				dst := (x*ch + (ch - 1 - y)) * 3 // 顺时针 90°
				rot[dst] = crop[src]
				rot[dst+1] = crop[src+1]
				rot[dst+2] = crop[src+2]
			}
		}
		crop = rot
		cw, ch = ch, cw
		for i := range cropLines {
			for j := range cropLines[i].Poly {
				px, py := cropLines[i].Poly[j][0], cropLines[i].Poly[j][1]
				// cw 换轴后即旧高度：顺时针 90° 下新 x = 旧高-1-旧 y。
				// Poly 是定长数组，必须写回元素本身（局部拷贝改了等于没改）
				cropLines[i].Poly[j][0], cropLines[i].Poly[j][1] = float64(cw)-1-py, px
			}
		}
	}
	res, err := e.RecognizeTable(&imops.Image{W: cw, H: ch, RGB: crop}, cropLines)
	if err != nil || res == nil {
		return nil, err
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
