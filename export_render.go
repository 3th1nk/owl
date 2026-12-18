package owl

// 公共页面渲染：PDF 页面栅格化为位图（internal/pdf/raster 的包装层，
// 不暴露对象层类型）。渲染为 OCR 级保真——保证内容完整可读（文字/
// 图形/图像/渐变/注释，pdf.js 语料全页渲染零失败），色彩管理为近似
// （ICCBased 按分量数映射设备空间）。输入独立重新解析，与 Parse
// 返回的 Document 无关（不延长其内存生命周期）。渲染只产出像素，
// 编码格式（PNG/JPEG/WebP…）由业务层自行选择。

import (
	"context"
	"fmt"
	"image"

	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// RenderPageResult 为单页渲染结果。
type RenderPageResult struct {
	// Image 为不透明白底位图（左上原点）。
	Image *image.RGBA
	// PageW/PageH 为页面显示宽高（pt，经 /CropBox 截切与 /Rotate 归一）；
	// 像素坐标与 pt 的换算 = px × PageW / Image 边界宽。
	PageW float64
	PageH float64
	// Rotate 为页面显示旋转（0/90/180/270），已作用于 Image。
	Rotate int
}

// RenderPage 把 PDF 文档的第 page 页（1 起始）栅格化为位图。data 为
// 完整 PDF 文件字节；分辨率由 WithRenderDPI 控制（缺省 200），加密
// 文档用 WithPassword。渲染为解析 + 栅格化两步，耗时随页面复杂度
// 与 DPI 线性增长。
func RenderPage(ctx context.Context, data []byte, page int, opts ...Option) (*RenderPageResult, error) {
	if len(data) == 0 {
		return nil, ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), o.password)
	if err != nil {
		return nil, err
	}
	root := pdf.Root()
	if root == nil {
		return nil, fmt.Errorf("render: missing document catalog")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return nil, fmt.Errorf("render: missing page tree")
	}
	pages := collectPages(pdf, pagesDict, 0)
	if page < 1 || page > len(pages) {
		return nil, fmt.Errorf("render: page %d out of range (document has %d pages)", page, len(pages))
	}
	pg, err := raster.RenderPage(pdf, pages[page-1], raster.Options{
		DPI:     o.renderDPI,
		Context: pdf.Context(),
	})
	if err != nil {
		return nil, err
	}
	if pg == nil || pg.Image == nil {
		return nil, fmt.Errorf("render: page produced no bitmap")
	}
	return &RenderPageResult{
		Image:  pg.Image,
		PageW:  pg.PageW,
		PageH:  pg.PageH,
		Rotate: pg.Rotate,
	}, nil
}
