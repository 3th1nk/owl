package owl

// TestSampleManifest enforces the sample-intake rule that every committed file
// under testdata/ is pinned in testdata/samples.sha256 (README.md and the
// manifest itself are exempt rule files). An unregistered or modified sample,
// or a stale manifest entry, fails here. Regenerate the manifest with
// tools/gen-testdata-manifest.sh.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSampleManifest(t *testing.T) {
	raw, err := os.ReadFile("testdata/samples.sha256")
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		hash, path, found := strings.Cut(line, "  ")
		if !found || hash == "" || path == "" {
			t.Fatalf("malformed manifest line: %q", line)
		}
		if _, dup := entries[path]; dup {
			t.Fatalf("duplicate manifest entry: %s", path)
		}
		entries[path] = hash
	}

	var walked []string
	err = filepath.WalkDir("testdata", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		if name == "README.md" || name == "samples.sha256" {
			return nil
		}
		walked = append(walked, filepath.ToSlash(path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range walked {
		want, listed := entries[path]
		if !listed {
			t.Errorf("unregistered sample %s -- add it to testdata/samples.sha256 (tools/gen-testdata-manifest.sh)", path)
			continue
		}
		delete(entries, path)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("hash mismatch for %s: manifest %s, actual %s (regenerate via tools/gen-testdata-manifest.sh)", path, want, got)
		}
	}
	for path := range entries {
		t.Errorf("stale manifest entry %s (file does not exist)", path)
	}
}
