package main

// owl upgrade self-updates the CLI binary to the latest GitHub release.
// Assets follow the release workflow contract: owl-<tag>-<os>-<arch>.tar.gz
// (windows: .zip) plus a SHA256SUMS manifest covering the archives. Both the
// manifest and the archive checksum are verified before the running binary is
// replaced: the old binary is renamed aside, the new one is moved in place
// (with rollback on failure), and a windows binary locked by the running
// process is left behind with a note.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const releaseAPI = "https://api.github.com/repos/3th1nk/owl/releases/latest"

type releaseInfo struct {
	TagName string  `json:"tag_name"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func runUpgrade(args []string) {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "owl: upgrade takes no arguments")
		os.Exit(2)
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: upgrade: locate executable: %v\n", err)
		os.Exit(1)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		fmt.Fprintf(os.Stderr, "owl: upgrade: resolve executable path: %v\n", err)
		os.Exit(1)
	}
	if err := upgrade(releaseAPI, exe, version); err != nil {
		fmt.Fprintf(os.Stderr, "owl: upgrade: %v\n", err)
		os.Exit(1)
	}
}

func upgrade(api, exe, current string) error {
	// Short timeout for the JSON API, a generous one for the release asset:
	// archives are tens of megabytes and slow links can legitimately take
	// tens of minutes.
	apiClient := &http.Client{Timeout: 30 * time.Second}
	dlClient := &http.Client{Timeout: 60 * time.Minute}
	rel, err := fetchLatest(apiClient, api)
	if err != nil {
		return err
	}
	if rel.TagName == "" {
		return fmt.Errorf("latest release has no tag")
	}
	if rel.TagName == current {
		fmt.Printf("owl is up to date (%s)\n", current)
		return nil
	}
	if current == "devel" {
		fmt.Println("current build is not version-stamped; installing " + rel.TagName)
	}
	name := archiveName(rel.TagName)
	a, err := pickAsset(rel, name)
	if err != nil {
		return err
	}
	fmt.Printf("latest release: %s\ndownloading %s\n", rel.TagName, a.Name)
	archData, err := download(dlClient, a.BrowserDownloadURL)
	if err != nil {
		return fmt.Errorf("download %s: %w", a.Name, err)
	}
	sums, err := fetchSums(apiClient, rel)
	if err != nil {
		return err
	}
	want, ok := sums[a.Name]
	if !ok {
		return fmt.Errorf("SHA256SUMS has no entry for %s", a.Name)
	}
	got := sha256.Sum256(archData)
	if !strings.EqualFold(hex.EncodeToString(got[:]), want) {
		return fmt.Errorf("checksum mismatch for %s: SHA256SUMS says %s, downloaded archive hashes to %x",
			a.Name, want, got)
	}
	bin, err := extractBinary(archData, runtime.GOOS == "windows")
	if err != nil {
		return err
	}
	if err := installBinary(exe, bin); err != nil {
		return err
	}
	fmt.Printf("downloaded %s (%.1f MiB), checksum ok\nupgraded owl to %s (%s)\n",
		a.Name, float64(len(archData))/(1<<20), rel.TagName, exe)
	return nil
}

func archiveName(tag string) string {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("owl-%s-%s-%s%s", tag, runtime.GOOS, runtime.GOARCH, ext)
}

func fetchLatest(client *http.Client, api string) (*releaseInfo, error) {
	data, err := get(client, api, true)
	if err != nil {
		return nil, fmt.Errorf("query latest release: %w", err)
	}
	var rel releaseInfo
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("decode latest release: %w", err)
	}
	return &rel, nil
}

func pickAsset(rel *releaseInfo, name string) (*asset, error) {
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			return &rel.Assets[i], nil
		}
	}
	return nil, fmt.Errorf("release %s has no asset %s", rel.TagName, name)
}

func fetchSums(client *http.Client, rel *releaseInfo) (map[string]string, error) {
	a, err := pickAsset(rel, "SHA256SUMS")
	if err != nil {
		return nil, fmt.Errorf("checksum manifest unavailable: %w", err)
	}
	data, err := download(client, a.BrowserDownloadURL)
	if err != nil {
		return nil, fmt.Errorf("download SHA256SUMS: %w", err)
	}
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if _, err := hex.DecodeString(fields[0]); err != nil {
			continue
		}
		sums[fields[1]] = strings.ToLower(fields[0])
	}
	if len(sums) == 0 {
		return nil, fmt.Errorf("SHA256SUMS is empty or unparsable")
	}
	return sums, nil
}

func get(client *http.Client, url string, api bool) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if api {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		snippet := string(data)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, fmt.Errorf("%s: %s: %s", url, resp.Status, snippet)
	}
	return data, nil
}

func download(client *http.Client, url string) ([]byte, error) {
	return get(client, url, false)
}

// extractBinary pulls the owl binary out of the downloaded archive; the
// archive wraps it in a single owl-<tag>-<os>-<arch>/ directory, so the entry
// is located by its base name.
func extractBinary(data []byte, isZip bool) ([]byte, error) {
	base := "owl"
	if runtime.GOOS == "windows" {
		base = "owl.exe"
	}
	if isZip {
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("open archive: %w", err)
		}
		for _, f := range r.File {
			if filepath.Base(f.Name) == base {
				rc, err := f.Open()
				if err != nil {
					return nil, fmt.Errorf("read %s: %w", f.Name, err)
				}
				defer rc.Close()
				b, err := io.ReadAll(rc)
				if err != nil {
					return nil, fmt.Errorf("read %s: %w", f.Name, err)
				}
				return b, nil
			}
		}
		return nil, fmt.Errorf("no %s entry in archive", base)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == base {
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", hdr.Name, err)
			}
			return b, nil
		}
	}
	return nil, fmt.Errorf("no %s entry in archive", base)
}

// installBinary atomically replaces the running executable: the new binary is
// written next to the old one, the old one is renamed aside (the only way to
// move a new file over a running executable on windows), the new one is moved
// in place, and any failure between the two renames rolls back.
func installBinary(exe string, bin []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".owl-upgrade-*")
	if err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return fmt.Errorf("write new binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}
	if err := os.Chmod(name, 0o755); err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("move current binary aside: %w", err)
	}
	if err := os.Rename(name, exe); err != nil {
		if rb := os.Rename(old, exe); rb != nil {
			return fmt.Errorf("install: %v (rollback also failed: %v; previous binary left at %s)", err, rb, old)
		}
		if os.IsPermission(err) {
			return fmt.Errorf("install: %w (try running with elevated privileges)", err)
		}
		return fmt.Errorf("install: %w", err)
	}
	// Best-effort cleanup; on windows the running process keeps the old file
	// locked until it exits.
	_ = os.Remove(old)
	return nil
}
