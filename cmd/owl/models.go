package main

// "owl models" — download, register, inspect and remove the optional model
// profiles listed in models.json. `download` fetches and SHA-256-verifies
// files into <root>/<profile>/ without touching the config; `use` is the only
// command that writes config.json (precedence: flag > config > default); `ls`
// shows what is available, installed and effective; `rm` removes a profile
// directory and any config key pointing into it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
)

// recPacksInstalled lists immediate subdirectories of root containing
// rec.onnx (the layout accepted by ocr.WithRecModelRoot), sorted by name.
func recPacksInstalled(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var packs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if fi, err := os.Stat(filepath.Join(root, e.Name(), "rec.onnx")); err == nil && !fi.IsDir() {
			packs = append(packs, e.Name())
		}
	}
	sort.Strings(packs)
	return packs
}

func runModels(args []string) {
	if len(args) == 0 {
		modelsUsage()
		os.Exit(2)
	}
	var err error
	switch args[0] {
	case "download":
		err = modelsDownload(args[1:], loadModelsOrDie())
	case "use":
		err = modelsUse(args[1:], loadModelsOrDie())
	case "ls":
		err = modelsLs(args[1:], loadModelsOrDie())
	case "rm":
		err = modelsRm(args[1:], loadModelsOrDie())
	case "-h", "-help", "help":
		modelsUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "owl: models: unknown command %q\n", args[0])
		modelsUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: models: %v\n", err)
		os.Exit(1)
	}
}

// loadModelsOrDie loads the embedded manifest for the verb implementations;
// a corrupt manifest is a build error, so it fails hard.
func loadModelsOrDie() modelsManifest {
	m, err := loadModelsManifest()
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: models: %v\n", err)
		os.Exit(1)
	}
	return m
}

func modelsUsage() {
	fmt.Fprintf(os.Stderr, `usage: owl models download [-dir root] <profile>...
       owl models use [-dir root] [-unset] <profile-or-capability>...
       owl models ls
       owl models rm [-dir root] <profile>...

Download, register, inspect or remove the optional model profiles listed in
docs/models.md. The root defaults to $OWL_HOME/models (~/.owl/models); 'owl
models ls' lists the profile names. 'owl models use rec-root' enables automatic
script routing across every installed recognition pack under the models root
(config key ocr-rec-model-root); use a rec-* profile for single-model
recognition instead (config key ocr-rec-model-dir).
`)
}

// resolveRoot maps the -dir flag to the models root; the default is
// $OWL_HOME/models.
func resolveRoot(dirFlag string) (string, error) {
	if dirFlag == "" {
		home, err := owlHome()
		if err != nil {
			return "", err
		}
		return modelsRoot(home), nil
	}
	abs, err := filepath.Abs(dirFlag)
	if err != nil {
		return "", fmt.Errorf("resolve -dir: %w", err)
	}
	return filepath.Clean(abs), nil
}

func modelsDownload(args []string, m modelsManifest) error {
	fs := flag.NewFlagSet("owl models download", flag.ExitOnError)
	dir := fs.String("dir", "", "models root directory (default $OWL_HOME/models)")
	fs.Parse(args)
	if fs.NArg() == 0 {
		modelsUsage()
		os.Exit(2)
	}
	root, err := resolveRoot(*dir)
	if err != nil {
		return err
	}
	useHint := "owl models use " + strings.Join(fs.Args(), " ")
	if *dir != "" {
		useHint = "owl models use -dir " + root + " " + strings.Join(fs.Args(), " ")
	}
	failed := false
	for _, name := range fs.Args() {
		p := m.find(name)
		if p == nil {
			fmt.Fprintf(os.Stderr, "owl: models: unknown profile %q (see 'owl models ls')\n", name)
			failed = true
			continue
		}
		if err := downloadProfile(root, p); err != nil {
			fmt.Fprintf(os.Stderr, "owl: models: download %s: %v\n", name, err)
			failed = true
			continue
		}
		pdir := filepath.Join(root, name)
		fmt.Printf("profile %s ready at %s\n", name, pdir)
		fmt.Printf("  use with: owl -%s %q ...\n", capabilityKeys[p.Capability], pdir)
		fmt.Printf("  or set as default: %s\n", useHint)
		if p.Capability == "rec" {
			rootHint := "owl models use rec-root"
			if *dir != "" {
				rootHint = "owl models use -dir " + root + " rec-root"
			}
			fmt.Printf("  automatic script routing across installed rec-* packs: %s\n", rootHint)
		}
	}
	if failed {
		return fmt.Errorf("download failed for one or more profiles")
	}
	return nil
}

func downloadProfile(root string, p *modelProfile) error {
	pdir := filepath.Join(root, p.Name)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		return err
	}
	for i := range p.Files {
		f := &p.Files[i]
		dest := filepath.Join(pdir, f.Name)
		if err := verifyFile(dest, f.SHA256, f.Size); err == nil {
			fmt.Fprintf(os.Stderr, "owl: models: %s/%s: up to date\n", p.Name, f.Name)
			continue
		}
		if err := downloadFile(context.Background(), pdir, dest, f); err != nil {
			return err
		}
	}
	if p.LayoutManifest != nil {
		data, err := json.MarshalIndent(p.LayoutManifest, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(pdir, "layout.json"), append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	if p.Note != "" {
		fmt.Fprintf(os.Stderr, "owl: models: %s: note: %s\n", p.Name, p.Note)
	}
	return nil
}

// downloadFile fetches f.URL into dest (an atomic temp-file rename in the
// profile directory), verifying size and SHA-256 before the rename.
func downloadFile(ctx context.Context, pdir, dest string, f *modelFile) error {
	entries, _ := filepath.Glob(filepath.Join(pdir, ".part-*"))
	for _, e := range entries {
		os.Remove(e)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: unexpected status %s", f.URL, resp.Status)
	}
	if resp.ContentLength > 0 && f.Size > 0 && resp.ContentLength != f.Size {
		return fmt.Errorf("%s: content-length %d does not match the manifest size %d", f.URL, resp.ContentLength, f.Size)
	}
	tmp, err := os.CreateTemp(pdir, ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), resp.Body)
	if err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if f.Size > 0 && n != f.Size {
		return fmt.Errorf("%s: downloaded %d bytes, expected %d", f.URL, n, f.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("%s: sha256 mismatch: got %s, want %s", f.URL, got, f.SHA256)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "owl: models: %s: downloaded (%s)\n", filepath.Base(dest), humanSize(n))
	return nil
}

// verifyFile checks an existing file against the manifest entry (size when
// known, then SHA-256).
func verifyFile(path, shaHex string, size int64) error {
	fh, err := os.Open(path)
	if err != nil {
		return err
	}
	defer fh.Close()
	if size > 0 {
		st, err := fh.Stat()
		if err != nil {
			return err
		}
		if st.Size() != size {
			return fmt.Errorf("size mismatch: %d bytes on disk, %d expected", st.Size(), size)
		}
	}
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != shaHex {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, shaHex)
	}
	return nil
}

func humanSize(n int64) string {
	const mib = 1 << 20
	if n >= mib {
		return fmt.Sprintf("%.1f MiB", float64(n)/mib)
	}
	const kib = 1 << 10
	if n >= kib {
		return fmt.Sprintf("%.1f KiB", float64(n)/kib)
	}
	return fmt.Sprintf("%d B", n)
}

// installedStatus verifies every file of the profile on disk: all verified,
// some verified or none.
func installedStatus(root string, p *modelProfile) string {
	ok, total := 0, 0
	for i := range p.Files {
		f := &p.Files[i]
		total++
		if err := verifyFile(filepath.Join(root, p.Name, f.Name), f.SHA256, f.Size); err == nil {
			ok++
		}
	}
	switch {
	case total > 0 && ok == total:
		return "installed"
	case ok > 0:
		return "partial"
	default:
		return "-"
	}
}

func modelsUse(args []string, m modelsManifest) error {
	fs := flag.NewFlagSet("owl models use", flag.ExitOnError)
	dir := fs.String("dir", "", "models root directory (default $OWL_HOME/models)")
	unset := fs.Bool("unset", false, "unset the given capability keys (arguments are capabilities: ocr, rec, layout, formula, backend)")
	fs.Parse(args)
	if fs.NArg() == 0 {
		modelsUsage()
		os.Exit(2)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	if *unset {
		for _, capName := range fs.Args() {
			if capName == "backend" {
				cfg.set("ocr-backend", "")
				fmt.Println("ocr-backend unset")
				continue
			}
			key, ok := capabilityKeys[capName]
			if !ok {
				return fmt.Errorf("unknown capability %q (ocr, rec, rec-root, layout, formula, backend)", capName)
			}
			cfg.set(key, "")
			fmt.Printf("%s unset\n", key)
		}
		if _, err := saveConfig(cfg); err != nil {
			return err
		}
		return nil
	}
	root, err := resolveRoot(*dir)
	if err != nil {
		return err
	}
	// Verify every profile before mutating the config (all-or-nothing).
	wantRoot := false
	for _, name := range fs.Args() {
		if name == "rec-root" {
			wantRoot = true
		}
	}
	dirs := make([]struct{ key, dir string }, 0, len(fs.Args()))
	for _, name := range fs.Args() {
		if name == "rec-root" {
			packs := recPacksInstalled(root)
			if len(packs) == 0 {
				return fmt.Errorf("rec-root: no installed recognition packs with rec.onnx under %s (run 'owl models download rec-...')", root)
			}
			dirs = append(dirs, struct{ key, dir string }{capabilityKeys["rec-root"], root})
			continue
		}
		p := m.find(name)
		if p == nil {
			return fmt.Errorf("unknown profile %q (see 'owl models ls')", name)
		}
		if p.Capability == "rec" && wantRoot {
			return fmt.Errorf("rec-root cannot be combined with single recognition profile %q", name)
		}
		pdir := filepath.Join(root, p.Name)
		for i := range p.Files {
			f := &p.Files[i]
			if err := verifyFile(filepath.Join(pdir, f.Name), f.SHA256, f.Size); err != nil {
				return fmt.Errorf("profile %s: %s: %v (run 'owl models download %s')", name, f.Name, err, name)
			}
		}
		dirs = append(dirs, struct{ key, dir string }{capabilityKeys[p.Capability], pdir})
	}
	for _, d := range dirs {
		cfg.set(d.key, d.dir)
		switch d.key {
		case "ocr-rec-model-root":
			if cfg.OCRRecModelDir != "" {
				cfg.set("ocr-rec-model-dir", "")
				fmt.Println("ocr-rec-model-dir unset (script routing enabled)")
			}
		case "ocr-rec-model-dir":
			if cfg.OCRRecModelRoot != "" {
				cfg.set("ocr-rec-model-root", "")
				fmt.Println("ocr-rec-model-root unset (single recognition model selected)")
			}
		}
		fmt.Printf("%s = %s\n", d.key, d.dir)
	}
	if _, err := saveConfig(cfg); err != nil {
		return err
	}
	return nil
}

func modelsLs(args []string, m modelsManifest) error {
	if len(args) > 0 {
		modelsUsage()
		os.Exit(2)
	}
	home, err := owlHome()
	if err != nil {
		return err
	}
	root := modelsRoot(home)
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	fmt.Println("models root:", root)
	fmt.Println("config:", cfgPath)
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROFILE\tCAPABILITY\tSTATUS\tCONFIG")
	for i := range m.Profiles {
		p := &m.Profiles[i]
		key := capabilityKeys[p.Capability]
		configVal := "-"
		if v := cfg.get(key); v != "" {
			configVal = key + "=" + v
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.Capability, installedStatus(root, p), configVal)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if cfg.OCRRecModelRoot != "" {
		packs := recPacksInstalled(cfg.OCRRecModelRoot)
		if len(packs) == 0 {
			packs = []string{"none"}
		}
		fmt.Printf("\nscript routing: ocr-rec-model-root = %s (%d packs: %s)\n", cfg.OCRRecModelRoot, len(recPacksInstalled(cfg.OCRRecModelRoot)), strings.Join(packs, ", "))
	}
	return nil
}

func modelsRm(args []string, m modelsManifest) error {
	fs := flag.NewFlagSet("owl models rm", flag.ExitOnError)
	dir := fs.String("dir", "", "models root directory (default $OWL_HOME/models)")
	fs.Parse(args)
	if fs.NArg() == 0 {
		modelsUsage()
		os.Exit(2)
	}
	root, err := resolveRoot(*dir)
	if err != nil {
		return err
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	failed := false
	changed := false
	for _, name := range fs.Args() {
		if m.find(name) == nil {
			fmt.Fprintf(os.Stderr, "owl: models: unknown profile %q (see 'owl models ls')\n", name)
			failed = true
			continue
		}
		pdir := filepath.Join(root, name)
		if _, err := os.Stat(pdir); err != nil {
			fmt.Fprintf(os.Stderr, "owl: models: %s: not installed (%v)\n", name, err)
			failed = true
			continue
		}
		for _, key := range configKeys() {
			if cfg.get(key) == pdir {
				cfg.set(key, "")
				changed = true
				fmt.Printf("config: unset %s (pointed to the removed profile)\n", key)
			}
		}
		if err := os.RemoveAll(pdir); err != nil {
			fmt.Fprintf(os.Stderr, "owl: models: remove %s: %v\n", name, err)
			failed = true
			continue
		}
		fmt.Printf("removed %s\n", pdir)
	}
	if cfg.OCRRecModelRoot != "" && len(recPacksInstalled(cfg.OCRRecModelRoot)) == 0 {
		cfg.set("ocr-rec-model-root", "")
		changed = true
		fmt.Println("config: unset ocr-rec-model-root (no recognition packs remain)")
	}
	if failed {
		return fmt.Errorf("remove failed for one or more profiles")
	}
	if changed {
		if _, err := saveConfig(cfg); err != nil {
			return err
		}
	}
	return nil
}
