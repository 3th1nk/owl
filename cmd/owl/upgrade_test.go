package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func binaryBase() string {
	if runtime.GOOS == "windows" {
		return "owl.exe"
	}
	return "owl"
}

func tarGzArchive(t *testing.T, dir, base string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: dir, Typeflag: tar.TypeDir}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: dir + "/" + base, Size: int64(len(content)), Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipArchive(t *testing.T, dir, base string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(dir + "/" + base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sumsFile(name string, data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

// upgradeServer spins up an httptest server answering the GitHub API shape:
// /latest with a release whose assets are /asset (the archive for this
// platform) and /sums (SHA256SUMS for it).
func upgradeServer(t *testing.T, tag string, archData []byte, archName string, sums string, withArchive bool) (*httptest.Server, *int) {
	t.Helper()
	assetHits := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		// browser_download_url is absolute in the real API.
		base := "http://" + r.Host
		assets := []asset{{Name: "SHA256SUMS", BrowserDownloadURL: base + "/sums"}}
		if withArchive {
			assets = append([]asset{{Name: archName, BrowserDownloadURL: base + "/asset"}}, assets...)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(releaseInfo{TagName: tag, Assets: assets})
	})
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) {
		assetHits++
		w.Write(archData)
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(sums))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &assetHits
}

func TestUpgradeReplacesBinary(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "owl")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	newBin := []byte("new-binary-content")
	tag := "v9.9.9"
	name := archiveName(tag)
	dirName := "owl-" + tag + "-" + runtime.GOOS + "-" + runtime.GOARCH
	archData := tarGzArchive(t, dirName, binaryBase(), newBin)
	srv, hits := upgradeServer(t, tag, archData, name, sumsFile(name, archData), true)

	if err := upgrade(srv.URL+"/latest", exe, "v0.1.0"); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Fatalf("binary not replaced: got %q", got)
	}
	if *hits != 1 {
		t.Fatalf("asset downloaded %d times, want 1", *hits)
	}
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatalf("old binary not cleaned up: %v", err)
	}
}

func TestUpgradeUpToDate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "owl")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	tag := "v9.9.9"
	name := archiveName(tag)
	archData := tarGzArchive(t, "d", binaryBase(), []byte("new"))
	srv, hits := upgradeServer(t, tag, archData, name, sumsFile(name, archData), true)

	if err := upgrade(srv.URL+"/latest", exe, tag); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if *hits != 0 {
		t.Fatalf("asset downloaded %d times, want 0", *hits)
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, []byte("old-binary")) {
		t.Fatalf("binary modified on up-to-date no-op")
	}
}

func TestUpgradeChecksumMismatchAborts(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "owl")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	tag := "v9.9.9"
	name := archiveName(tag)
	archData := tarGzArchive(t, "d", binaryBase(), []byte("new"))
	badSums := sumsFile(name, []byte("tampered"))
	srv, _ := upgradeServer(t, tag, archData, name, badSums, true)

	if err := upgrade(srv.URL+"/latest", exe, "v0.1.0"); err == nil {
		t.Fatal("upgrade succeeded with a wrong checksum, want error")
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, []byte("old-binary")) {
		t.Fatalf("binary modified despite checksum failure")
	}
}

func TestUpgradeMissingAsset(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "owl")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	archData := tarGzArchive(t, "d", binaryBase(), []byte("new"))
	srv, _ := upgradeServer(t, "v9.9.9", archData, "unrelated.zip", sumsFile("unrelated.zip", archData), false)

	if err := upgrade(srv.URL+"/latest", exe, "v0.1.0"); err == nil {
		t.Fatal("upgrade succeeded without a matching asset, want error")
	}
}

func TestExtractBinaryZip(t *testing.T) {
	want := []byte("zip-binary")
	data := zipArchive(t, "owl-v9.9.9-test-x-y", binaryBase(), want)
	got, err := extractBinary(data, true)
	if err != nil {
		t.Fatalf("extractBinary: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("extracted %q, want %q", got, want)
	}
}
