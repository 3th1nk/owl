package owl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"unicode"
)

// MediaRef 为节点对媒体资源的引用，二进制内容不进入 IR。
type MediaRef struct {
	Index int    `json:"index"`          // 在 Document.Media 中的下标
	Desc  string `json:"desc,omitempty"` // 替代文本，如 Markdown 图片的 alt
}

// Media 为媒体资源的元数据。Ref 为外置存储位置：由后端写入 ResourceStore
// 后回填，或直接为外部引用（如 HTML 与 Markdown 里的图片 URL）。
type Media struct {
	Ref      string `json:"ref,omitempty"`  // 外部 URL 或 ResourceStore 返回的引用名
	Name     string `json:"name,omitempty"` // 原始文件名
	MIMEType string `json:"mime,omitempty"`
	Size     int64  `json:"size,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// ResourceStore 为媒体二进制的外置存储，由调用方实现并传入，
// 库本身不落盘。同一引用名多次写入的行为由实现方决定。
type ResourceStore interface {
	Put(ctx context.Context, name string, r ReadSeeker) (ref string, err error)
}

// ReadSeeker 为媒体写入所需的读取能力。
type ReadSeeker interface {
	Read(p []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
}

// mimeByExt 按扩展名返回常见图片 MIME；未知返回空串。
func mimeByExt(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".webp":
		return "image/webp"
	case ".emf":
		return "image/emf"
	case ".wmf":
		return "image/x-wmf"
	}
	return ""
}

// storeMedia 把媒体字节写入 ResourceStore 并回填 m 的 Ref 与元数据
// （Name/MIME/Size/SHA256）。store 为 nil 或写入失败时保持原 Ref
// （包内路径或外部 URL）。ref 为包内路径时以基名作为 Name。
func storeMedia(ctx context.Context, store ResourceStore, m *Media, ref string, data []byte) {
	if store == nil || len(data) == 0 {
		return
	}
	sum := sha256.Sum256(data)
	m.SHA256 = hex.EncodeToString(sum[:])
	m.Size = int64(len(data))
	if m.MIMEType == "" {
		m.MIMEType = mimeByExt(ref)
	}
	if m.Name == "" {
		m.Name = path.Base(ref)
	}
	if newRef, err := store.Put(ctx, m.Name, bytes.NewReader(data)); err == nil {
		m.Ref = newRef
	}
}

// mediaScope 计算媒体子目录作用域名："<净化文档名>-<内容摘要前8>"。
// 净化保留字母/数字/CJK 与 _-.，其余字符替换为下划线并裁掉首尾分隔
// 字符、截断到 64 rune；文档名为空时用 "doc"。内容摘要后缀保证不同
// 文件不碰撞、同一文件重复解析落同一目录（幂等）。
func mediaScope(src *Source) string {
	base := path.Base(strings.ReplaceAll(src.Name, "\\", "/"))
	if base == "." || base == "/" || base == "" {
		base = "doc"
	}
	if ext := path.Ext(base); ext != "" && ext != base {
		base = strings.TrimSuffix(base, ext)
	}
	var b strings.Builder
	n := 0
	for _, r := range base {
		if n >= 64 {
			break
		}
		switch {
		case r >= 0x80, unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_':
			b.WriteRune(r)
			n++
		default:
			b.WriteByte('_')
			n++
		}
	}
	stem := strings.Trim(b.String(), "._-")
	if stem == "" {
		stem = "doc"
	}
	hash := src.SHA256
	if len(hash) > 8 {
		hash = hash[:8]
	}
	return stem + "-" + hash
}
