package main

import (
	"strings"
	"testing"
)

func TestParseModelsManifestEmbedded(t *testing.T) {
	m, err := loadModelsManifest()
	if err != nil {
		t.Fatalf("embedded models.json does not validate: %v", err)
	}
	if len(m.Profiles) != 19 {
		t.Fatalf("expected 19 profiles, got %d", len(m.Profiles))
	}

	v4 := m.find("layout-v4")
	if v4 == nil || v4.Capability != "layout" {
		t.Fatalf("layout-v4 profile missing or mistyped: %+v", v4)
	}
	lm := v4.LayoutManifest
	if lm == nil || lm.BoxFormat != "detr" || lm.OrderColumns != 0 || lm.InputSide != 800 || len(lm.Labels) != 25 {
		t.Fatalf("layout-v4 contract mismatch: %+v", lm)
	}

	v2 := m.find("layout-v2")
	if v2 == nil || v2.LayoutManifest != nil {
		t.Fatalf("layout-v2 must carry no manifest (embedded V2 contract applies), got %+v", v2)
	}

	tiny := m.find("ocr-tiny")
	if tiny == nil || len(tiny.Files) != 4 {
		t.Fatalf("ocr-tiny must list det/rec/cls/dict, got %+v", tiny)
	}
	if got := tiny.Files[3]; got.Name != "dict.txt" || !strings.HasPrefix(got.SHA256, "c5cbe34e") {
		t.Fatalf("ocr-tiny dictionary entry wrong: %+v", got)
	}

	for i := range m.Profiles {
		p := &m.Profiles[i]
		if _, ok := capabilityKeys[p.Capability]; !ok {
			t.Errorf("profile %s: bad capability %q", p.Name, p.Capability)
		}
		for _, f := range p.Files {
			if !strings.HasPrefix(f.URL, "https://") {
				t.Errorf("profile %s: non-https url", p.Name)
			}
		}
	}
}

func TestParseModelsManifestStrict(t *testing.T) {
	cases := map[string]string{
		"unknown field": `{"version":1,"extra":true,"profiles":[]}`,
		"bad version":   `{"version":2,"profiles":[]}`,
		"bad sha": `{"version":1,"profiles":[{"name":"p","capability":"rec","files":[
			{"name":"rec.onnx","url":"https://e/x","sha256":"zz","size":1}]}]}`,
		"duplicate profile": `{"version":1,"profiles":[
			{"name":"p","capability":"rec","files":[{"name":"r","url":"https://e/x","sha256":"` + strings.Repeat("a", 64) + `"}]},
			{"name":"p","capability":"rec","files":[{"name":"r","url":"https://e/x","sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
		"layout manifest on non-layout": `{"version":1,"profiles":[{"name":"p","capability":"rec","layout_manifest":{"input_side":800,"labels":["a"],"default_threshold":0.4,"box_format":"aabb","order_columns":0},
			"files":[{"name":"r","url":"https://e/x","sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
		"detr with order columns": `{"version":1,"profiles":[{"name":"p","capability":"layout","layout_manifest":{"input_side":800,"labels":["a"],"default_threshold":0.4,"box_format":"detr","order_columns":1},
			"files":[{"name":"l","url":"https://e/x","sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
		"bad box format": `{"version":1,"profiles":[{"name":"p","capability":"layout","layout_manifest":{"input_side":800,"labels":["a"],"default_threshold":0.4,"box_format":"circle","order_columns":0},
			"files":[{"name":"l","url":"https://e/x","sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
	}
	for name, data := range cases {
		if _, err := parseModelsManifest([]byte(data)); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}
