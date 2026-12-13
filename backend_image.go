package owl

// 图片格式后端：单帧图像（JPEG/PNG/BMP/TIFF/WebP）解码后作为整页图像走
// OCR，识别行投影正文层。图片天然无文本层，必须经 owl.WithOCR 注入引擎，
// 未注入时报错——整份内容就是图像，静默输出空文档只会误导下游。
// 像素转换与溯源装配复用 PDF 扫描页路径（backend_pdf_ocr.go）。
// 首版不处理 JPEG EXIF 方向（手机拍摄的 90° 照片会横竖颠倒）与多帧
// TIFF（取首帧），见仓库欠账记录。

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"

	_ "image/jpeg" // 注册解码器
	_ "image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// parseImage 解码图片并经 OCR 产出单页文档。页面尺寸单位为像素；溯源
// BBox 为像素坐标（原点左上），与 PDF 路径的底部原点用户空间不同。
func parseImage(doc *Document, data []byte, o parseOptions) error {
	if o.ocr == nil {
		return fmt.Errorf("owl: 图片格式需要 OCR 引擎（经 owl.WithOCR 注入）")
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("owl: 图片解码失败: %w", err)
	}
	doc.Source.MIME = "image/" + format
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	rgb, ok := imageToRGB(img)
	if !ok {
		return fmt.Errorf("owl: 图片尺寸无效")
	}
	doc.Pages = append(doc.Pages, Page{Width: float64(w), Height: float64(h)})

	lines, err := o.ocr.RecognizePage(w, h, rgb)
	if err != nil {
		return fmt.Errorf("owl: 图片 OCR: %w", err)
	}
	lineNum := 0
	for _, ol := range lines {
		text := strings.TrimSpace(ol.Text)
		if text == "" {
			continue
		}
		lineNum++
		x0, x1 := math.Inf(1), math.Inf(-1)
		y0, y1 := math.Inf(1), math.Inf(-1)
		for _, pt := range ol.Poly {
			x0 = math.Min(x0, pt[0])
			x1 = math.Max(x1, pt[0])
			y0 = math.Min(y0, pt[1])
			y1 = math.Max(y1, pt[1])
		}
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"image.part": "ocr"}
		n.Prov = []Provenance{{
			Page:     1,
			BBox:     &Rect{X0: x0, Y0: y0, X1: x1, Y1: y1},
			Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(lineNum)}},
		}}
		doc.AddChild(doc.Root, id)
	}
	return nil
}
