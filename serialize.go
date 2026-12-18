package owl

import (
	"encoding/json"
	"fmt"
)

// MarshalJSON 把文档序列化为 JSON。IR 的 JSON 形态是公共契约，可无损往返。
func MarshalJSON(doc *Document) ([]byte, error) {
	if doc == nil {
		return nil, ErrEmptySource
	}
	return json.Marshal(doc)
}

// UnmarshalJSON 从 JSON 还原文档，并校验 schema 版本。
func UnmarshalJSON(data []byte) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Schema != SchemaVersion {
		return nil, fmt.Errorf("owl: schema version mismatch, want %d, got %d", SchemaVersion, doc.Schema)
	}
	return &doc, nil
}
