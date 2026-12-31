package main

// Persistent configuration: $OWL_HOME/config.json (default ~/.owl/config.json).
// The config holds machine state only (model directories, inference backend);
// per-invocation choices stay on the command line. Precedence is
// flag > config > built-in default, and only `owl models use` / `--unset`
// / `owl models rm` write this file. Decoding is strict (unknown fields are
// rejected) so typos fail loudly instead of silently not applying.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// owlConfig is the on-disk configuration. JSON keys mirror the CLI flag names
// of the same meaning. All fields are optional; an absent key means "not set".
type owlConfig struct {
	OCRModelDir     string `json:"ocr-model-dir,omitempty"`
	OCRRecModelDir  string `json:"ocr-rec-model-dir,omitempty"`
	OCRRecModelRoot string `json:"ocr-rec-model-root,omitempty"`
	OCRBackend      string `json:"ocr-backend,omitempty"`
	LayoutModelDir  string `json:"layout-model-dir,omitempty"`
	FormulaModelDir string `json:"formula-model-dir,omitempty"`
}

// set assigns the field behind a config key; ok is false for unknown keys.
func (c *owlConfig) set(key, val string) bool {
	switch key {
	case "ocr-model-dir":
		c.OCRModelDir = val
	case "ocr-rec-model-dir":
		c.OCRRecModelDir = val
	case "ocr-rec-model-root":
		c.OCRRecModelRoot = val
	case "ocr-backend":
		c.OCRBackend = val
	case "layout-model-dir":
		c.LayoutModelDir = val
	case "formula-model-dir":
		c.FormulaModelDir = val
	default:
		return false
	}
	return true
}

// get returns the current value behind a config key.
func (c *owlConfig) get(key string) string {
	switch key {
	case "ocr-model-dir":
		return c.OCRModelDir
	case "ocr-rec-model-dir":
		return c.OCRRecModelDir
	case "ocr-rec-model-root":
		return c.OCRRecModelRoot
	case "ocr-backend":
		return c.OCRBackend
	case "layout-model-dir":
		return c.LayoutModelDir
	case "formula-model-dir":
		return c.FormulaModelDir
	}
	return ""
}

// capabilityKeys maps manifest capabilities to the config key they fill.
// rec-root is a virtual capability: it points the config at the models root
// so all installed rec packs participate in automatic script routing.
var capabilityKeys = map[string]string{
	"ocr":      "ocr-model-dir",
	"rec":      "ocr-rec-model-dir",
	"rec-root": "ocr-rec-model-root",
	"layout":   "layout-model-dir",
	"formula":  "formula-model-dir",
}

// owlHome resolves the persistent root: $OWL_HOME if set (absolute), else
// ~/.owl via the OS user home directory (the same rule on Linux, macOS and
// Windows, where os.UserHomeDir returns %USERPROFILE%).
func owlHome() (string, error) {
	if v := os.Getenv("OWL_HOME"); v != "" {
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("OWL_HOME must be an absolute path, got %q", v)
		}
		return filepath.Clean(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory (set OWL_HOME to override): %w", err)
	}
	return filepath.Join(home, ".owl"), nil
}

func configFile(home string) string { return filepath.Join(home, "config.json") }

func modelsRoot(home string) string { return filepath.Join(home, "models") }

// loadConfig reads the config file; a missing or empty file yields the zero
// config. Values must be absolute (a leading ~ expands to the user home).
func loadConfig() (owlConfig, string, error) {
	home, err := owlHome()
	if err != nil {
		return owlConfig{}, "", fmt.Errorf("owl: %w", err)
	}
	path := configFile(home)
	userHome, uerr := os.UserHomeDir()
	if uerr != nil {
		userHome = home
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return owlConfig{}, path, nil
	}
	if err != nil {
		return owlConfig{}, path, fmt.Errorf("owl: read config: %w", err)
	}
	var cfg owlConfig
	if len(bytes.TrimSpace(data)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return owlConfig{}, path, fmt.Errorf("owl: config %s: %w", path, err)
		}
	}
	for _, key := range configKeys() {
		v := cfg.get(key)
		if v == "" || key == "ocr-backend" { // backend is a name, not a path
			continue
		}
		exp, err := expandPath(v, userHome)
		if err != nil {
			return owlConfig{}, path, fmt.Errorf("owl: config %s: %s: %w", path, key, err)
		}
		if !filepath.IsAbs(exp) {
			return owlConfig{}, path, fmt.Errorf("owl: config %s: %s: relative paths are not allowed", path, key)
		}
		cfg.set(key, filepath.Clean(exp))
	}
	return cfg, path, nil
}

// saveConfig writes the config atomically (temp file + rename in the same
// directory).
func saveConfig(cfg owlConfig) (string, error) {
	home, err := owlHome()
	if err != nil {
		return "", fmt.Errorf("owl: %w", err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", fmt.Errorf("owl: create config directory: %w", err)
	}
	path := configFile(home)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return path, err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(home, ".config-*.json.tmp")
	if err != nil {
		return path, fmt.Errorf("owl: write config: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return path, fmt.Errorf("owl: write config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return path, fmt.Errorf("owl: write config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return path, fmt.Errorf("owl: write config: %w", err)
	}
	return path, nil
}

func configKeys() []string {
	return []string{"ocr-model-dir", "ocr-rec-model-dir", "ocr-rec-model-root", "ocr-backend", "layout-model-dir", "formula-model-dir"}
}

// applyModelConfig fills unset flags from the config (flag > config
// precedence) and reports each value taken from the config on stderr, so
// behavior that depends on machine state stays observable.
func applyModelConfig(cfg owlConfig, cfgPath string, flags map[string]*string) {
	for _, key := range configKeys() {
		ptr, ok := flags[key]
		if !ok || *ptr != "" {
			continue
		}
		if v := cfg.get(key); v != "" {
			*ptr = v
			fmt.Fprintf(os.Stderr, "owl: config: %s = %s (from %s)\n", key, v, cfgPath)
		}
	}
}

// expandPath expands a leading ~ to the user home directory and leaves other
// paths unchanged.
func expandPath(p, home string) (string, error) {
	if p == "~" {
		return home, nil
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}
