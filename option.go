package owl

// Option 为 Parse 的可选项。
type Option func(*options)

// options 为 Parse 的内部配置。
type options struct {
	ocr OCR
}

// OCR 为扫描件文字识别引擎接口，由可选的 ocr 子包提供实现，
// 核心包不绑定任何具体实现。方法签名在 PDF 渲染与 OCR 子包开工时确定。
type OCR interface{}
