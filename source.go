package owl

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
)

// Source 为解析输入：既是 Parse 的入参，解析后也作为元数据进入 Document。
// Name 之外的字段由 Parse 在读入与探测后回填。
type Source struct {
	Name   string `json:"name"`             // 文件名，可为空
	MIME   string `json:"mime,omitempty"`   // 探测所得的 MIME 类型
	Size   int64  `json:"size,omitempty"`   // 字节数
	SHA256 string `json:"sha256,omitempty"` // 内容摘要，hex 编码

	r    io.Reader // 原始输入，不参与序列化
	data []byte    // 已读入的内容，不参与序列化
}

// NewSource 用文件名与内容构造解析输入。
func NewSource(name string, r io.Reader) *Source {
	return &Source{Name: name, r: r}
}

// ReadAll 读入全部内容，回填 Size 与 SHA256。重复调用返回首次读入的内容。
func (s *Source) ReadAll() ([]byte, error) {
	if s.data != nil {
		return s.data, nil
	}
	if s.r == nil {
		return nil, ErrEmptySource
	}
	data, err := io.ReadAll(s.r)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, ErrEmptySource
	}
	sum := sha256.Sum256(data)
	s.data = data
	s.Size = int64(len(data))
	s.SHA256 = hex.EncodeToString(sum[:])
	return data, nil
}
