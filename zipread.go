package owl

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
)

// zipPackage 为 EPUB/ODF/OFD 共用的 zip 读取封装：路径归一、大小上限与
// 累计读取上限（对齐 OOXML 包读取的防护口径）。
type zipPackage struct {
	files    map[string]*zip.File
	lower    map[string]string
	order    []string
	maxPart  int64
	maxTotal int64
	read     int64
}

// openZipPackage 打开 zip 字节流。maxEntries 超限拒绝。
func openZipPackage(data []byte, maxEntries int, maxPart, maxTotal int64) (*zipPackage, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: open: %w", err)
	}
	if len(zr.File) > maxEntries {
		return nil, fmt.Errorf("zip: entry count %d exceeds cap %d", len(zr.File), maxEntries)
	}
	z := &zipPackage{
		files:    make(map[string]*zip.File, len(zr.File)),
		lower:    make(map[string]string, len(zr.File)),
		maxPart:  maxPart,
		maxTotal: maxTotal,
	}
	for _, f := range zr.File {
		key := normalizeZipName(f.Name)
		if _, dup := z.files[key]; dup {
			continue
		}
		z.files[key] = f
		z.lower[strings.ToLower(key)] = key
		z.order = append(z.order, key)
	}
	return z, nil
}

// normalizeZipName 归一 zip 路径：反斜杠转斜杠、去前导斜杠、path.Clean。
func normalizeZipName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return ""
	}
	return path.Clean(name)
}

// lookup 先精确后不区分大小写查找条目（EPUB 规范大小写敏感，但实际
// 生成器大小写不一的样本常见，兜底容错）。
func (z *zipPackage) lookup(name string) *zip.File {
	key := normalizeZipName(name)
	if f, ok := z.files[key]; ok {
		return f
	}
	if k, ok := z.lower[strings.ToLower(key)]; ok {
		return z.files[k]
	}
	return nil
}

// Has 报告条目是否存在。
func (z *zipPackage) Has(name string) bool { return z.lookup(name) != nil }

// Read 读取条目字节，受单部件与累计上限约束。
func (z *zipPackage) Read(name string) ([]byte, error) {
	f := z.lookup(name)
	if f == nil {
		return nil, fmt.Errorf("zip: entry not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("zip: open entry %s: %w", name, err)
	}
	defer rc.Close()
	limit := z.maxPart
	if remain := z.maxTotal - z.read; remain < limit {
		limit = remain
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("zip: read entry %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("zip: entry exceeds size cap: %s", name)
	}
	z.read += int64(len(data))
	return data, nil
}

// Names 返回归一条目名列表。
func (z *zipPackage) Names() []string { return z.order }

// decodeXMLCharset 按 UTF-8/BOM 处理 XML 字节；非 UTF-8 时按 UTF-16 BOM
// 或回退 UTF-8（EPUB/ODF 规范要求 UTF-8/UTF-16）。
func decodeXMLCharset(data []byte) []byte {
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		if out := decodeUTF16(data); out != nil {
			return out
		}
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// decodeUTF16 解码带 BOM 的 UTF-16 LE/BE。
func decodeUTF16(data []byte) []byte {
	if len(data) < 2 {
		return nil
	}
	little := data[0] == 0xFF && data[1] == 0xFE
	data = data[2:]
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	u := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if little {
			u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u = append(u, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return []byte(string(utf16.Decode(u)))
}
