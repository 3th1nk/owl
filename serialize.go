package owl

import (
	"encoding/json"
	"fmt"
)

// MarshalJSON serializes a document to JSON. The JSON form of the IR is a
// public contract and round-trips losslessly.
func MarshalJSON(doc *Document) ([]byte, error) {
	if doc == nil {
		return nil, ErrEmptySource
	}
	return json.Marshal(doc)
}

// UnmarshalJSON restores a document from JSON and validates the schema version.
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
