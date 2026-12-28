package main

// Models manifest: the embedded models.json lists the downloadable model
// profiles with pinned URLs and SHA-256 checksums. The checksum is the
// integrity authority (upstream repositories are mutable); URLs are pinned to
// tags or commits where upstream offers one, noted per profile in "source".
// This file is the machine-readable counterpart of docs/models.md; keep the
// two in sync when a model changes.

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
)

//go:embed models.json
var modelsManifestData []byte

type modelFile struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"` // expected bytes; 0 = unknown (not size-checked)
}

// layoutManifestJSON mirrors the layout.json schema read by ocr
// (ocr/layout_manifest.go): the same JSON field names and validation rules, so
// a manifest written by "owl models download" passes the reader's strict
// decode. When the reader schema changes, change both.
type layoutManifestJSON struct {
	InputSide      int                `json:"input_side"`
	Labels         []string           `json:"labels"`
	DefaultThresh  float64            `json:"default_threshold"`
	PerClassThresh map[string]float64 `json:"per_class_threshold,omitempty"`
	BoxFormat      string             `json:"box_format"`
	OrderColumns   int                `json:"order_columns"`
}

type modelProfile struct {
	Name           string              `json:"name"`
	Capability     string              `json:"capability"` // ocr | rec | layout | formula
	Description    string              `json:"description"`
	Source         string              `json:"source"`
	License        string              `json:"license"`
	Note           string              `json:"note,omitempty"`
	LayoutManifest *layoutManifestJSON `json:"layout_manifest,omitempty"`
	Files          []modelFile         `json:"files"`
}

type modelsManifest struct {
	Version  int            `json:"version"`
	Profiles []modelProfile `json:"profiles"`
}

var httpClient = &http.Client{}

func loadModelsManifest() (modelsManifest, error) {
	return parseModelsManifest(modelsManifestData)
}

func parseModelsManifest(data []byte) (modelsManifest, error) {
	var m modelsManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("models manifest: %w", err)
	}
	if err := m.validate(); err != nil {
		return m, err
	}
	return m, nil
}

func (m *modelsManifest) validate() error {
	if m.Version != 1 {
		return fmt.Errorf("models manifest: unsupported version %d", m.Version)
	}
	seen := map[string]bool{}
	for i := range m.Profiles {
		p := &m.Profiles[i]
		if p.Name == "" {
			return fmt.Errorf("models manifest: profile %d: empty name", i)
		}
		if seen[p.Name] {
			return fmt.Errorf("models manifest: duplicate profile %q", p.Name)
		}
		seen[p.Name] = true
		if _, ok := capabilityKeys[p.Capability]; !ok {
			return fmt.Errorf("models manifest: profile %q: unknown capability %q", p.Name, p.Capability)
		}
		if p.Capability == "layout" {
			// nil layout_manifest is valid: the directory ships bare
			// layout.onnx and ocr applies its embedded PP-DocLayoutV2 contract.
			if p.LayoutManifest != nil {
				if err := p.LayoutManifest.validate(); err != nil {
					return fmt.Errorf("models manifest: profile %q: %w", p.Name, err)
				}
			}
		} else if p.LayoutManifest != nil {
			return fmt.Errorf("models manifest: profile %q: layout_manifest only applies to layout profiles", p.Name)
		}
		if len(p.Files) == 0 {
			return fmt.Errorf("models manifest: profile %q: no files", p.Name)
		}
		files := map[string]bool{}
		for _, f := range p.Files {
			if f.Name == "" || files[f.Name] {
				return fmt.Errorf("models manifest: profile %q: empty or duplicate file name %q", p.Name, f.Name)
			}
			files[f.Name] = true
			if !isSHA256(f.SHA256) {
				return fmt.Errorf("models manifest: profile %q: file %s: bad sha256", p.Name, f.Name)
			}
			if len(f.URL) < 9 || f.URL[:8] != "https://" {
				return fmt.Errorf("models manifest: profile %q: file %s: url must be https", p.Name, f.Name)
			}
			if f.Size < 0 {
				return fmt.Errorf("models manifest: profile %q: file %s: negative size", p.Name, f.Name)
			}
		}
	}
	return nil
}

// validate mirrors the layout manifest rules enforced by ocr
// (layout_manifest.go) so bad contract data fails at manifest load instead of
// at parse time.
func (lm *layoutManifestJSON) validate() error {
	if lm.InputSide <= 0 {
		return fmt.Errorf("layout manifest: input_side must be positive")
	}
	if len(lm.Labels) == 0 {
		return fmt.Errorf("layout manifest: labels must not be empty")
	}
	if lm.DefaultThresh < 0 || lm.DefaultThresh >= 1 {
		return fmt.Errorf("layout manifest: default_threshold must be in [0,1)")
	}
	for name, t := range lm.PerClassThresh {
		if t < 0 || t >= 1 {
			return fmt.Errorf("layout manifest: per_class_threshold[%s] must be in [0,1)", name)
		}
	}
	switch lm.BoxFormat {
	case "aabb", "quad", "detr":
	default:
		return fmt.Errorf(`layout manifest: box_format must be "aabb", "quad" or "detr"`)
	}
	if lm.OrderColumns < 0 || lm.OrderColumns > 2 {
		return fmt.Errorf("layout manifest: order_columns must be 0, 1 or 2")
	}
	if lm.BoxFormat == "detr" && lm.OrderColumns != 0 {
		return fmt.Errorf(`layout manifest: order_columns must be 0 for box_format "detr"`)
	}
	return nil
}

func (m *modelsManifest) find(name string) *modelProfile {
	for i := range m.Profiles {
		if m.Profiles[i].Name == name {
			return &m.Profiles[i]
		}
	}
	return nil
}

func isSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
