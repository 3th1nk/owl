package owl

import "errors"

var (
	// ErrUnsupported 表示格式已识别但尚无对应后端。
	ErrUnsupported = errors.New("owl: format not supported yet")
	// ErrUnknownFormat 表示无法识别输入格式。
	ErrUnknownFormat = errors.New("owl: unrecognized format")
	// ErrEmptySource 表示输入为空。
	ErrEmptySource = errors.New("owl: empty input")
)
