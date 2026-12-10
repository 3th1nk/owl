package owl

import "context"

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
