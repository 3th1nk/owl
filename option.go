package owl

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

// Option 为 Parse 的可选项。
type Option func(*options)

// RTL dst 序的处理模式：阿拉伯文连字等单码位 ToUnicode dst（多字
// 符串）在 PDF 生成器中存在两种约定，无法静态判定。
type options struct {
	ocr        OCR
	layout     LayoutEngine      // 版面检测引擎（扫描页区域路由与阅读序）
	formula    FormulaRecognizer // 公式识别引擎（版面 display_formula 区域）
	password   string            // 加密文档的密码
	rtlDstMode string            // RTL 连字 dst 序："visual"（缺省）|"logical"；空串同缺省
	store      ResourceStore     // 媒体二进制外置存储；nil 时 Media.Ref 保持包内路径
	noAltText  bool              // 关闭 Tagged PDF /Alt 替代文本的正文投影（缺省开）
	pdfMedia   bool              // 提取 PDF 内嵌图片（须配 store；缺省关）
	mediaDir   string            // 媒体根目录：库托管按文档隔离的子目录
	pages      string            // PDF 页码选择表达式（"1,3-5"；空 = 全部页）
	renderDPI  float64           // PDF 扫描页栅格化 OCR 的渲染 DPI（0 = 缺省 200）

	mediaSource func(ref string) ([]byte, error) // 写出方向按 Media.Ref 取媒体字节；nil = 从磁盘路径读
	pdfFontPath string                           // PDF 导出 CJK 嵌入字体（TrueType 路径）
}

// LayoutRegion 为版面模型检测出的区域。Box 为原图像素坐标（x1,y1,x2,y2），
// OrderA/OrderB 为阅读序双 key（A 升序、B 降序字典序）。
type LayoutRegion struct {
	Class  string
	Score  float64
	Box    [4]float64
	OrderA float64
	OrderB float64
}

// LayoutEngine 为版面检测引擎接口，由可选的 ocr 子包提供实现（PP-DocLayoutV2，
// 外部权重目录加载）。与 OCR 一同注入（owl.WithLayout）后，扫描页按区域装配。
type LayoutEngine interface {
	// RecognizeLayoutPage 识别整页图像的版面区域。rgb 为 8 位 RGB，行优先
	// H×W×3，坐标与 w/h 同一像素坐标系。
	RecognizeLayoutPage(w, h int, rgb []uint8) ([]LayoutRegion, error)
}

// WithLayout 注入版面检测引擎（扫描页区域路由、标题信号与阅读序）。
func WithLayout(le LayoutEngine) Option {
	return func(o *options) { o.layout = le }
}

// LayoutTableCell 为版面表格区域识别出的逻辑单元格（0 基起点，跨度 ≥1）。
type LayoutTableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Text             string
}

// TableRecognizer 为可选的表格结构识别能力：版面模型圈定表格区域后，
// 裁剪区域图交表格结构模型（SLANet）出逻辑网格。lines 为落在该区域内的
// OCR 行（图像像素坐标），供单元格文本匹配。由 ocr.Engine 实现，解析
// 流程按此可选接口断言。
type TableRecognizer interface {
	RecognizeTableRegion(w, h int, rgb []uint8, box [4]float64, lines []OCRLine) ([]LayoutTableCell, error)
}

// FormulaRecognizer 为可选的公式识别能力：版面模型圈定 display_formula
// 区域后，裁剪区域图交公式识别模型（PP-FormulaNet）出 LaTeX。由 ocr.Engine
// 实现（owl.WithFormulaModelDir 配置），解析流程按此可选接口断言。rgb 为
// 8 位 RGB，行优先 H×W×3，box 为该区域在原图中的像素坐标。
type FormulaRecognizer interface {
	RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error)
}

// TextRegionRecognizer 为可选的区域文字识别能力：版面模型圈定
// inline_formula 区域后，对该区域单独再识别一次文字，用于定位行文本中
// 公式所在的字符区间（把该段字符替换为公式 LaTeX）。由 ocr.Engine 实现，
// 解析流程按此可选接口断言——未注入时行内公式退化为不替换（保留原 OCR
// 文本）。rgb 与 box 口径同 FormulaRecognizer。
type TextRegionRecognizer interface {
	RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error)
}

// WithFormula 注入公式识别引擎（版面 display_formula 区域 → LaTeX）。
func WithFormula(fr FormulaRecognizer) Option {
	return func(o *options) { o.formula = fr }
}

// RTL dst 序模式常量，供 WithRTLDstOrder 使用。
const (
	// RTLDstVisual 为缺省模式：dst 按视觉序处理，RTL 行反转时 dst
	// 段内字符一并反转（跟随 poppler 行为）。
	RTLDstVisual = "visual"
	// RTLDstLogical 按逻辑序直出 dst 段（跟随 PDFBox/Docling 与
	// ISO 32000 9.10.3 的规范约定，修复 lam-alef 连字颠倒）。
	RTLDstLogical = "logical"
)

// WithRTLDstOrder 指定 RTL 连字等单码位 ToUnicode dst 的顺序约定。
// 生成器分歧无法从文档静态判定：主流渲染器（poppler/MuPDF/PDFium/
// pdf.js）按视觉序反转，PDFBox/Docling 按 dst 直出（规范逻辑序）。
// 缺省 visual。
func WithRTLDstOrder(mode string) Option {
	return func(o *options) { o.rtlDstMode = mode }
}

// WithResourceStore 设置媒体二进制的外置存储：DOCX/PPTX 的图片
// 部件写入 store 后 Media.Ref 回填为 store 返回的引用名（并补全
// Name/MIME/Size/SHA256）；未设置时 Media.Ref 保持包内部件路径。
// 这是高级出口：命名与多文档隔离由实现方负责（并发解析多份文档
// 共享同一存储时须自行按文档分桶或内容寻址）。多数场景用
// WithMediaDir 即可，库托管子目录。
func WithResourceStore(store ResourceStore) Option {
	return func(o *options) { o.store = store }
}

// WithPDFFont 设置 PDF 导出的 CJK 嵌入字体（TrueType 单字体文件路
// 径）：文档含非拉丁文本时必须提供，否则导出报错。导出时按用到的
// 字形做稠密子集嵌入（含复合字形依赖，重建 cmap/度量；无 glyf 表
// 的字体回退整字体嵌入）。西文走 base14 标准字体零嵌入。
func WithPDFFont(path string) Option {
	return func(o *options) { o.pdfFontPath = path }
}

// WithMediaSource 设置写出方向（EPUB/DOCX/PDF 导出）的媒体字节读取
// 源：按 Media.Ref 返回内容。缺省从磁盘路径读（WithMediaDir 模式下
// Ref 即文件路径）；自定义存储（S3 等）注入此函数。
func WithMediaSource(fn func(ref string) ([]byte, error)) Option {
	return func(o *options) { o.mediaSource = fn }
}

// WithPages 设置 PDF 页码选择（仅 PDF 后端生效）："1,3-5"（1 基原
// 文档页码，逗号分隔，段可用连字符）。选中的页整页解析、未选中的页
// 连同 OCR 推理一并跳过；IR 页码保持原文档页码不重排（RAG 溯源口
// 径），书签与结构树页定位不受影响。非法表达式返回错误。
func WithPages(spec string) Option {
	return func(o *options) { o.pages = spec }
}

// WithRenderDPI 设置 PDF 扫描页栅格化（图文混排/多图页渲染）的 OCR
// 分辨率，单位 DPI；缺省 200（design.md 7.3：OCR 级 150–200 DPI）。
// 仅对需要整页渲染的页面生效——规整的整页单图仍直接使用原始像素。
func WithRenderDPI(dpi int) Option {
	return func(o *options) {
		if dpi > 0 {
			o.renderDPI = float64(dpi)
		}
	}
}

// WithMediaDir 设置媒体根目录（友好模式）：库在其下按文档托管子
// 目录 "<root>/<净化文档名>-<内容摘要前8位>/"——多文档并发解析互
// 不干扰，同一文件重复解析落同一子目录（幂等）。与 WithResourceStore
// 同时设置时后者优先（更明确的意图）。PDF 图片提取（WithPDFMedia）
// 与 DOCX/PPTX 图片落盘均经此目录。
func WithMediaDir(root string) Option {
	return func(o *options) { o.mediaDir = root }
}

// WithPassword 设置加密文档的密码（空密码文档传空串即可自动处理）。
func WithPassword(password string) Option {
	return func(o *options) { o.password = password }
}

// WithOCR 设置扫描页文字识别引擎：PDF 页面无文本层且存在整页图像
// 时，对该页图像做 OCR 并把识别出的文本行作为页面正文产出（数字版
// 页面不受影响）。引擎由 ocr 子包的 Engine 实现。
func WithOCR(engine OCR) Option {
	return func(o *options) { o.ocr = engine }
}

// WithAltText 控制 Tagged PDF /Alt 替代文本（图像/公式的可读描述，
// 如 Word 导出的公式图片 Alt）是否作为正文文本产出：缺省开启——
// pdftotext 类纯文本工具不提取替代文本，但对 RAG 检索它是目标内容；
// 对文本保真敏感的下游可关闭。
func WithAltText(enabled bool) Option {
	return func(o *options) { o.noAltText = !enabled }
}

// WithPDFMedia 控制 PDF 内嵌图片的提取（缺省关）：图像 XObject 经
// ResourceStore 落盘（JPEG 字节透传，其余已解滤镜位图转 PNG），按
// 放置位置产出图片节点参与阅读序，紧贴下缘的正文行关联为说明文本
// （Attrs pdf.caption，content_list 的 image_caption 读取）。须与
// WithResourceStore 一同注入，未设置存储时不提取。对齐 MinerU 的
// img_path 形态（content_list 的 image 块）。
func WithPDFMedia(enabled bool) Option {
	return func(o *options) { o.pdfMedia = enabled }
}

// DirStore 为基于目录的 ResourceStore：Put 把内容写入 <dir>/<name>
// （取 name 基名防路径穿越），返回该路径作为引用名。
type DirStore struct {
	Dir string
}

// Put 实现 ResourceStore：内容写入目录文件。
func (s *DirStore) Put(ctx context.Context, name string, r ReadSeeker) (string, error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(s.Dir, filepath.Base(name))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, r); err != nil {
		return "", err
	}
	return path, nil
}

// OCRLine 为 OCR 识别出的一行文本。Poly 为四角点（原图像素坐标），
// Text 为行文本。
type OCRLine struct {
	Poly [4][2]float64
	Text string
}

// OCR 为扫描件文字识别引擎接口，由可选的 ocr 子包提供实现，核心包
// 不绑定任何具体实现。
type OCR interface {
	// RecognizePage 识别整页图像并返回按阅读顺序排列的文本行。rgb
	// 为 8 位 RGB，行优先 H×W×3，坐标与 w/h 同一像素坐标系。
	RecognizePage(w, h int, rgb []uint8) ([]OCRLine, error)
}
