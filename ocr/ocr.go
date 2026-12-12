// Package ocr 提供纯 Go 的 OCR 引擎（PP-OCRv6 small 三件套，gomlx 推理），
// 是本库唯一的公开子包：依赖重，仅在业务方需要处理扫描件时引入。
//
// 设计方案见 docs/design.md 第八章。引擎构造、选项面与推理管线随 S0-b 的
// M1–M2 里程碑逐步落地；当前仅提供构建核级别的报告。
//
// 性能前提：gomlx 的 SIMD 卷积核以 GOEXPERIMENT=simd 构建标志门控，不设置时
// 被静默编译掉（无任何告警，速度慢一到两个数量级）。非 SIMD 构建同样可用
// （缺省不报错），用 Capabilities 判断当前生效的核级别。
package ocr

// FeatureLevel 描述当前构建生效的核级别。
type FeatureLevel struct {
	// SIMD 表示是否以 GOEXPERIMENT=simd 构建（gomlx SIMD 核生效）。
	SIMD bool
}

// Capabilities 返回当前构建生效的核级别。
func Capabilities() FeatureLevel {
	return FeatureLevel{SIMD: simdEnabled}
}
