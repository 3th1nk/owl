package syntax

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"io"
	"strings"
)

// decodeFilters 按 /Filter 链解码流数据。支持 FlateDecode 与
// ASCIIHexDecode；其余滤镜原样返回（文本路径可继续容忍）。
func decodeFilters(raw []byte, dict *Dict, resolve func(Object) Object) []byte {
	filters := filterNames(dict, resolve)
	out := raw
	for _, f := range filters {
		switch f {
		case "FlateDecode", "Fl":
			out = flateDecode(out)
		case "ASCIIHexDecode", "AHx":
			out = asciiHexDecode(out)
		default:
			// 未知滤镜：返回当前结果，消费方按内容自行降级。
			return out
		}
	}
	return out
}

// filterNames 取 /Filter 为单一名字或数组的情况，按应用顺序。
func filterNames(dict *Dict, resolve func(Object) Object) []string {
	v := dict.Get("Filter")
	if resolve != nil {
		v = resolve(v)
	}
	switch t := v.(type) {
	case Name:
		return []string{string(t)}
	case Array:
		var out []string
		for _, item := range t {
			if n, ok := item.(Name); ok {
				out = append(out, string(n))
			}
		}
		return out
	}
	return nil
}

// flateDecode 解压 zlib 流；损坏时返回已解出的前缀。
func flateDecode(raw []byte) []byte {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	defer zr.Close()
	var out bytes.Buffer
	_, _ = io.Copy(&out, zr) // 截断容错：保留已解出部分
	return out.Bytes()
}

// asciiHexDecode 解码十六进制流（'>' 结束，空白忽略，尾半字节补 0）。
func asciiHexDecode(raw []byte) []byte {
	end := bytes.IndexByte(raw, '>')
	if end >= 0 {
		raw = raw[:end]
	}
	clean := make([]byte, 0, len(raw))
	for _, c := range raw {
		if !strings.ContainsRune(" \t\r\n\f\x00", rune(c)) {
			clean = append(clean, c)
		}
	}
	if len(clean)%2 == 1 {
		clean = append(clean, '0')
	}
	out := make([]byte, hex.DecodedLen(len(clean)))
	if _, err := hex.Decode(out, clean); err != nil {
		return nil
	}
	return out
}
