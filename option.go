package owl

// Option 为 Parse 的可选项。
type Option func(*options)

// RTL dst 序的处理模式：阿拉伯文连字等单码位 ToUnicode dst（多字
// 符串）在 PDF 生成器中存在两种约定，无法静态判定。
type options struct {
	ocr        OCR
	password   string        // 加密文档的密码
	rtlDstMode string        // RTL 连字 dst 序："visual"（缺省）|"logical"；空串同缺省
	store      ResourceStore // 媒体二进制外置存储；nil 时 Media.Ref 保持包内路径
	noAltText  bool          // 关闭 Tagged PDF /Alt 替代文本的正文投影（缺省开）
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
func WithResourceStore(store ResourceStore) Option {
	return func(o *options) { o.store = store }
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
