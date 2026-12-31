package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shaOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// testManifest builds a one-profile manifest around a real file on disk so
// the use/rm flows can verify it without network access.
func testManifest(t *testing.T, pdir string) modelsManifest {
	t.Helper()
	content := []byte("recognition weights")
	if err := os.WriteFile(filepath.Join(pdir, "rec.onnx"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"version":1,"profiles":[{"name":"rec-test","capability":"rec","files":[
		{"name":"rec.onnx","url":"https://example/rec.onnx","sha256":%q,"size":%d}]}]}`,
		shaOf(content), len(content))
	m, err := parseModelsManifest([]byte(data))
	if err != nil {
		t.Fatalf("test manifest: %v", err)
	}
	return m
}

func TestVerifyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	content := []byte("hello")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyFile(path, shaOf(content), int64(len(content))); err != nil {
		t.Fatalf("valid file rejected: %v", err)
	}
	if err := verifyFile(path, strings.Repeat("0", 64), int64(len(content))); err == nil {
		t.Fatal("wrong sha accepted")
	}
	if err := verifyFile(path, shaOf(content), int64(len(content))+1); err == nil {
		t.Fatal("size mismatch accepted")
	}
	if err := verifyFile(filepath.Join(dir, "missing"), shaOf(content), 0); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestDownloadFile(t *testing.T) {
	content := []byte("model weights for download testing")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer ts.Close()

	pdir := t.TempDir()
	dest := filepath.Join(pdir, "model.onnx")
	entry := &modelFile{Name: "model.onnx", URL: ts.URL + "/model.onnx", SHA256: shaOf(content), Size: int64(len(content))}

	if err := downloadFile(context.Background(), pdir, dest, entry); err != nil {
		t.Fatalf("download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(content) {
		t.Fatalf("dest content wrong: %v", err)
	}
	if parts, _ := filepath.Glob(filepath.Join(pdir, ".part-*")); len(parts) != 0 {
		t.Fatalf("stale part files left behind: %v", parts)
	}

	// A corrupt destination is replaced by the verified download.
	os.WriteFile(dest, []byte("corrupted"), 0o644)
	if err := downloadFile(context.Background(), pdir, dest, entry); err != nil {
		t.Fatalf("re-download: %v", err)
	}

	// Manifest hash mismatch must not leave the file behind.
	bad := &modelFile{Name: "bad.onnx", URL: ts.URL + "/model.onnx", SHA256: strings.Repeat("0", 64), Size: int64(len(content))}
	if err := downloadFile(context.Background(), pdir, filepath.Join(pdir, "bad.onnx"), bad); err == nil {
		t.Fatal("hash mismatch accepted")
	}
	if _, err := os.Stat(filepath.Join(pdir, "bad.onnx")); !os.IsNotExist(err) {
		t.Fatal("hash mismatch left a file behind")
	}

	// Size mismatch is caught before hashing.
	sized := &modelFile{Name: "sized.onnx", URL: ts.URL + "/model.onnx", SHA256: shaOf(content), Size: int64(len(content)) + 1}
	if err := downloadFile(context.Background(), pdir, filepath.Join(pdir, "sized.onnx"), sized); err == nil {
		t.Fatal("size mismatch accepted")
	}
}

func TestDownloadProfileWritesLayoutManifest(t *testing.T) {
	content := []byte("layout onnx")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer ts.Close()

	root := t.TempDir()
	// Built as a struct literal: the test server URL is http, which manifest
	// validation correctly rejects for production profiles.
	m := modelsManifest{Version: 1, Profiles: []modelProfile{{
		Name: "layout-test", Capability: "layout",
		LayoutManifest: &layoutManifestJSON{InputSide: 800, Labels: []string{"a", "b"}, DefaultThresh: 0.3, BoxFormat: "detr", OrderColumns: 0},
		Files:          []modelFile{{Name: "layout.onnx", URL: ts.URL + "/layout.onnx", SHA256: shaOf(content), Size: int64(len(content))}},
	}}}
	p := m.find("layout-test")
	if p == nil {
		t.Fatal("profile missing")
	}
	if err := downloadProfile(root, p); err != nil {
		t.Fatalf("downloadProfile: %v", err)
	}
	lmData, err := os.ReadFile(filepath.Join(root, "layout-test", "layout.json"))
	if err != nil {
		t.Fatalf("layout.json not written: %v", err)
	}
	lm, err := parseModelsManifestLayoutOnly(lmData)
	if err != nil {
		t.Fatalf("written layout.json does not decode: %v", err)
	}
	if lm.BoxFormat != "detr" || lm.OrderColumns != 0 || lm.DefaultThresh != 0.3 {
		t.Fatalf("layout.json content mismatch: %+v", lm)
	}
	if st := installedStatus(root, p); st != "installed" {
		t.Fatalf("status after download: %q", st)
	}
}

func TestUseAndRmFlow(t *testing.T) {
	home := testHome(t)
	root := modelsRoot(home)
	pdir := filepath.Join(root, "rec-test")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := testManifest(t, pdir)

	// use registers the profile directory under the capability key
	if err := modelsUse([]string{"rec-test"}, m); err != nil {
		t.Fatalf("use: %v", err)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OCRRecModelDir != pdir {
		t.Fatalf("config not registered: %+v", cfg)
	}

	// a corrupt file blocks use and leaves the config untouched
	os.WriteFile(filepath.Join(pdir, "rec.onnx"), []byte("corrupt"), 0o644)
	if err := modelsUse([]string{"rec-test"}, m); err == nil {
		t.Fatal("use accepted a corrupt profile")
	}
	if cfg, _, _ = loadConfig(); cfg.OCRRecModelDir != pdir {
		t.Fatalf("failed use must not change the config: %+v", cfg)
	}

	// rm removes the directory and cleans the config key
	os.WriteFile(filepath.Join(pdir, "rec.onnx"), []byte("recognition weights"), 0o644)
	if err := modelsRm([]string{"rec-test"}, m); err != nil {
		t.Fatalf("rm: %v", err)
	}
	if _, err := os.Stat(pdir); !os.IsNotExist(err) {
		t.Fatal("rm left the profile directory behind")
	}
	if cfg, _, _ = loadConfig(); cfg.OCRRecModelDir != "" {
		t.Fatalf("rm must clear the config key: %+v", cfg)
	}

	// rm of a missing profile fails (the reason is printed to stderr)
	if err := modelsRm([]string{"rec-test"}, m); err == nil {
		t.Fatal("rm of missing profile must fail")
	}

	// unknown profile names are rejected
	if err := modelsUse([]string{"nope"}, m); err == nil || !strings.Contains(err.Error(), "unknown profile") {
		t.Fatalf("use of unknown profile: %v", err)
	}

	// --unset clears keys; unknown capabilities are rejected
	if err := modelsUse([]string{"--unset", "layout", "backend"}, m); err != nil {
		t.Fatalf("unset: %v", err)
	}
	if err := modelsUse([]string{"--unset", "nope"}, m); err == nil {
		t.Fatal("unset accepted an unknown capability")
	}
}

func TestInstalledStatus(t *testing.T) {
	home := testHome(t)
	root := modelsRoot(home)
	pdir := filepath.Join(root, "rec-test")
	os.MkdirAll(pdir, 0o755)
	m := testManifest(t, pdir)
	p := m.find("rec-test")
	if st := installedStatus(root, p); st != "installed" {
		t.Fatalf("fully installed: %q", st)
	}
	os.Remove(filepath.Join(pdir, "rec.onnx"))
	if st := installedStatus(root, p); st != "-" {
		t.Fatalf("nothing installed: %q", st)
	}
	os.WriteFile(filepath.Join(pdir, "rec.onnx"), []byte("corrupt"), 0o644)
	if st := installedStatus(root, p); st != "-" {
		t.Fatalf("corrupt file must not count as installed: %q", st)
	}
}

// TestModelsUseRecRoot checks the virtual rec-root capability: it points
// ocr-rec-model-root at the models root, clears a single rec-model selection,
// and switches back cleanly; single rec profiles stay mutually exclusive.
func TestModelsUseRecRoot(t *testing.T) {
	home := testHome(t)
	root := modelsRoot(home)
	content := []byte("recognition weights")
	m := modelsManifest{Version: 1, Profiles: []modelProfile{
		{Name: "rec-a", Capability: "rec", Files: []modelFile{{Name: "rec.onnx", URL: "https://example/rec.onnx", SHA256: shaOf(content), Size: int64(len(content))}}},
		{Name: "rec-b", Capability: "rec", Files: []modelFile{{Name: "rec.onnx", URL: "https://example/rec.onnx", SHA256: shaOf(content), Size: int64(len(content))}}},
	}}
	// No packs installed under a fresh root: rec-root errors before mutating config.
	if err := modelsUse([]string{"rec-root"}, m); err == nil || !strings.Contains(err.Error(), "no installed recognition packs") {
		t.Fatalf("rec-root without packs: %v", err)
	}
	for _, name := range []string{"rec-a", "rec-b"} {
		pdir := filepath.Join(root, name)
		if err := os.MkdirAll(pdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pdir, "rec.onnx"), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := modelsUse([]string{"rec-a"}, m); err != nil {
		t.Fatalf("single rec use: %v", err)
	}
	if err := modelsUse([]string{"rec-root"}, m); err != nil {
		t.Fatalf("rec-root use: %v", err)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OCRRecModelRoot != root || cfg.OCRRecModelDir != "" {
		t.Fatalf("rec-root config = %+v, want root %q and single dir empty", cfg, root)
	}
	if err := modelsUse([]string{"rec-a"}, m); err != nil {
		t.Fatalf("switch back to single rec: %v", err)
	}
	cfg, _, _ = loadConfig()
	if cfg.OCRRecModelDir != filepath.Join(root, "rec-a") || cfg.OCRRecModelRoot != "" {
		t.Fatalf("single rec config = %+v, want single dir and root empty", cfg)
	}
	if err := modelsUse([]string{"rec-root", "rec-a"}, m); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("rec-root + rec profile: %v", err)
	}
	if err := modelsUse([]string{"rec-root"}, m); err != nil {
		t.Fatalf("rec-root again: %v", err)
	}
	if err := modelsUse([]string{"--unset", "rec-root"}, m); err != nil {
		t.Fatalf("unset rec-root: %v", err)
	}
	cfg, _, _ = loadConfig()
	if cfg.OCRRecModelRoot != "" {
		t.Fatalf("unset rec-root left %+v", cfg)
	}
	// Removing the last recognition pack clears a rec-root pointing at no packs.
	if err := modelsUse([]string{"rec-root"}, m); err != nil {
		t.Fatalf("rec-root before rm: %v", err)
	}
	if err := modelsRm([]string{"rec-a", "rec-b"}, m); err != nil {
		t.Fatalf("rm packs: %v", err)
	}
	cfg, _, _ = loadConfig()
	if cfg.OCRRecModelRoot != "" {
		t.Fatalf("rm last pack left rec-root %+v", cfg)
	}
}

// parseModelsManifestLayoutOnly decodes a standalone layout.json (the file
// written by downloadProfile) with the same strictness as the ocr reader:
// unknown fields rejected, all required keys present.
func parseModelsManifestLayoutOnly(data []byte) (layoutManifestJSON, error) {
	var lm layoutManifestJSON
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&lm); err != nil {
		return lm, err
	}
	return lm, lm.validate()
}
