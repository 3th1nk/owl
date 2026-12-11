package owl

// Option 为 Parse 的可选项。
type Option func(*options)

// options 为 Parse 的内部配置。
type options struct {
	ocr      OCR
	password string // 加密文档的密码
}

// WithPassword 设置加密文档的密码（空密码文档传空串即可自动处理）。
func WithPassword(password string) Option {
	return func(o *options) { o.password = password }
}

// OCR 为扫描件文字识别引擎接口，由可选的 ocr 子包提供实现，
// 核心包不绑定任何具体实现。方法签名在 PDF 渲染与 OCR 子包开工时确定。
type OCR interface{}
