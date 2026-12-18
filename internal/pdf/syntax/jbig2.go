package syntax

import (
	"bytes"

	"github.com/dkrisman/gobig2"
)

// jbig2Decode 解码 JBIG2Decode 流（PDF 嵌入式段流，可选 JBIG2Globals）。
// gobig2 的打包页位图每行 MSB 在前、源位 1=墨/0=纸；PDF 图像样本约定
// 缺省 Decode [0 1] 下位 0=黑、1=白，故取反后输出行对齐的 1bpp 数据。
// 解码失败或超出 maxOut 返回 nil（调用方跳过该图像）。
func jbig2Decode(raw, globals []byte, maxOut int64) []byte {
	dec, err := gobig2.NewDecoderEmbedded(bytes.NewReader(raw), globals)
	if err != nil {
		return nil
	}
	pp, err := dec.DecodePacked()
	if err != nil {
		return nil
	}
	if pp.Width <= 0 || pp.Height <= 0 || pp.Stride <= 0 {
		return nil
	}
	rowBytes := (pp.Width + 7) / 8
	if pp.Stride < rowBytes {
		return nil
	}
	total := int64(rowBytes) * int64(pp.Height)
	if total <= 0 || total > maxOut {
		return nil
	}
	out := make([]byte, total)
	for y := 0; y < pp.Height; y++ {
		src := pp.Data[y*pp.Stride:]
		dst := out[y*rowBytes:]
		for x := 0; x < rowBytes; x++ {
			dst[x] = ^src[x]
		}
	}
	return out
}

// jbig2Globals 取滤镜链第 idx 个滤镜的 /DecodeParms 中 /JBIG2Globals 对象。
func jbig2Globals(dict *Dict, resolve func(Object) Object, idx int) Object {
	get := func(v Object) Object {
		if resolve != nil {
			return resolve(v)
		}
		return v
	}
	parms := get(dict.Get("DecodeParms"))
	var pd *Dict
	switch t := parms.(type) {
	case *Dict:
		pd = t
	case Array:
		if idx < len(t) {
			pd, _ = get(t[idx]).(*Dict)
		}
	}
	if pd == nil {
		return nil
	}
	return pd.Get("JBIG2Globals")
}
