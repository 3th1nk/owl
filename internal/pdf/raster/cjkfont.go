package raster

import (
	_ "embed"
	"sync"
)

// DroidSansFallback 为非嵌入字体的替代字形来源：非嵌入 CID/Type0 字体
// 的 CJK/符号字形（GS 与 MuPDF 的 CIDFSubst 回退用同一款字体，行为
// 口径对齐），并覆盖非嵌入 Symbol/ZapfDingbats 的大部分符号区字形。
// 字体为 Apache License 2.0（The Android Open Source Project，见
// NOTICE），经 ghostpdl CIDFSubst 分发版本登记 SHA-256。
//
//go:embed data/DroidSansFallback.ttf
var droidSansFallback []byte

var (
	droidOnce sync.Once
	droidSF   *sfntFont
)

// droidSFNT 返回内嵌 Droid Sans Fallback 的解析结果（懒加载；解析
// 失败返回 nil，调用方按无替代字形处理）。
func droidSFNT() *sfntFont {
	droidOnce.Do(func() {
		if sf, err := newSFNT(droidSansFallback); err == nil {
			droidSF = sf
		}
	})
	return droidSF
}
