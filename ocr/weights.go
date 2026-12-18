package ocr

// Embedded PP-OCRv6 small three-model weights and recognition dictionary (O4).
// Sources and license registration in NOTICE and ATTRIBUTION.md; use
// WithModelDir to load other tiers from an external directory.

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed weights/det.onnx weights/rec.onnx weights/cls.onnx weights/table.onnx weights/dict.txt
var weightsFS embed.FS

// readModel loads a model file by convention name: external directory
// (WithModelDir) takes precedence; otherwise uses embedded weights.
func readModel(dir, name string) ([]byte, error) {
	if dir != "" {
		return os.ReadFile(filepath.Join(dir, name))
	}
	data, err := weightsFS.ReadFile("weights/" + name)
	if err != nil {
		return nil, fmt.Errorf("ocr: embedded weight %s: %w", name, err)
	}
	return data, nil
}

// recDir returns the recognition model source directory: multilingual-specific
// RecModelDir takes precedence over the full ModelDir; empty when both are
// unset (embedded weights).
func (o *Options) recDir() string {
	if o.RecModelDir != "" {
		return o.RecModelDir
	}
	return o.ModelDir
}

// readDict returns the recognition dictionary: dict.txt from the external
// recognition directory first, then ModelDir, finally embedded. Only used when
// the recognition model has no embedded character table.
func (o *Options) readDict() ([]byte, error) {
	if o.RecModelDir != "" {
		if data, err := os.ReadFile(filepath.Join(o.RecModelDir, "dict.txt")); err == nil {
			return data, nil
		}
	}
	return readModel(o.ModelDir, "dict.txt")
}
