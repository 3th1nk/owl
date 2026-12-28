package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OWL_HOME", home)
	return home
}

func TestConfigRoundTrip(t *testing.T) {
	home := testHome(t)
	cfg := owlConfig{OCRModelDir: "/opt/models/ocr", OCRBackend: "cuda", FormulaModelDir: "/opt/models/f"}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	got, path, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if path != filepath.Join(home, "config.json") {
		t.Fatalf("unexpected config path %q", path)
	}
	if got != cfg {
		t.Fatalf("round trip mismatch: got %+v, want %+v", got, cfg)
	}
}

func TestConfigMissingIsEmpty(t *testing.T) {
	testHome(t)
	cfg, _, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig on missing file: %v", err)
	}
	if cfg != (owlConfig{}) {
		t.Fatalf("expected zero config, got %+v", cfg)
	}
	// An existing but empty file is also the zero config.
	if err := os.MkdirAll(os.Getenv("OWL_HOME"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("OWL_HOME"), "config.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg, _, err = loadConfig(); err != nil || cfg != (owlConfig{}) {
		t.Fatalf("empty file: cfg %+v err %v", cfg, err)
	}
}

func TestConfigStrict(t *testing.T) {
	home := testHome(t)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config.json")

	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"unknown-key": "x"}`)
	if _, _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field: expected strict rejection, got %v", err)
	}

	write(`{invalid`)
	if _, _, err := loadConfig(); err == nil {
		t.Fatal("invalid JSON: expected error")
	}

	write(`{"ocr-model-dir": "relative/path"}`)
	if _, _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "relative paths are not allowed") {
		t.Fatalf("relative path: expected rejection, got %v", err)
	}

	// A leading ~ expands to the OS user home directory.
	write(`{"layout-model-dir": "~/models/layout-v4"}`)
	cfg, _, err := loadConfig()
	if err != nil {
		t.Fatalf("tilde path: %v", err)
	}
	osHome, _ := os.UserHomeDir()
	if want := filepath.Join(osHome, "models", "layout-v4"); cfg.LayoutModelDir != want {
		t.Fatalf("tilde expansion: got %q, want %q", cfg.LayoutModelDir, want)
	}
}

func TestApplyModelConfig(t *testing.T) {
	cfg := owlConfig{OCRBackend: "cuda", LayoutModelDir: "/opt/layout"}
	layoutFlag := "/given/on/command/line"
	ocrFlag := ""
	applyModelConfig(cfg, "/cfg.json", map[string]*string{
		"layout-model-dir": &layoutFlag,
		"ocr-backend":      &ocrFlag,
	})
	if layoutFlag != "/given/on/command/line" {
		t.Fatalf("flag value must win, got %q", layoutFlag)
	}
	if ocrFlag != "cuda" {
		t.Fatalf("unset flag must take the config value, got %q", ocrFlag)
	}
}
