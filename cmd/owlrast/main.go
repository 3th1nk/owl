// owlrast renders PDF pages to bitmaps for visual regression work.
// Modes:
//
//	render (default): rasterize up to -pages pages per corpus file at -dpi
//	  into -out as PNGs plus a metrics manifest (manifest.jsonl: dimensions,
//	  pixel SHA-256, duration) for A/B comparison across binaries.
//	-cmp old new: diff two render output directories; changed entries get
//	  pixel-level metrics (mean/max per-channel delta, share of changed
//	  pixels) and a ranked report for human inspection.
//	-census: report per-file color-space feature usage (ICCBased/CalRGB/
//	  CalGray/Lab/Indexed/Separation/DeviceN) by walking page resources
//	  structurally, without rendering; scopes color-management work to
//	  real corpus prevalence.
//
// Usage:
//
//	owlrast [-out dir] [-pages 3] [-dpi 150] [-P n] [-timeout sec] [-ext .pdf] <corpus dir>
//	owlrast -cmp old new
//	owlrast -census [-P n] <corpus dir>
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// censusRow is one corpus file's color-space feature counts.
type censusRow struct {
	File     string `json:"file"`
	Pages    int    `json:"pages"`
	ICCBased int    `json:"iccbased"`
	ICCGray  int    `json:"iccgray"`
	ICCMulti int    `json:"iccmulti"` // ICCBased with N not in 1/3
	CalRGB   int    `json:"calrgb"`
	CalGray  int    `json:"calgray"`
	Lab      int    `json:"lab"`
	Indexed  int    `json:"indexed"`
	Separ    int    `json:"separation"`
	DeviceN  int    `json:"devicen"`
	Err      string `json:"err,omitempty"`
}

// renderRow is one rendered page's manifest entry (render mode output).
type renderRow struct {
	File   string `json:"file"`
	Page   int    `json:"page"`
	PNG    string `json:"png"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	SHA256 string `json:"sha256"`
	MS     int64  `json:"ms"`
	Err    string `json:"err,omitempty"`
}

// cmpRow is one changed page's diff metrics (-cmp output).
type cmpRow struct {
	File    string  `json:"file"`
	Page    int     `json:"page"`
	MeanD   float64 `json:"mean_delta"` // mean |delta| per channel over all pixels (0-255)
	MaxD    int     `json:"max_delta"`  // max per-channel delta
	PctDiff float64 `json:"pct_diff"`   // share of pixels with any channel delta > 16
	Reason  string  `json:"reason,omitempty"`
}

func main() {
	outDir := flag.String("out", "", "output directory for PNGs + manifest.jsonl (render mode)")
	pages := flag.Int("pages", 3, "pages to render per file (first N)")
	dpi := flag.Int("dpi", 150, "render DPI")
	password := flag.String("password", "", "password for encrypted documents")
	timeoutSec := flag.Int("timeout", 60, "per-file watchdog timeout in seconds")
	parallel := flag.Int("P", runtime.NumCPU(), "parallel workers")
	exts := flag.String("ext", ".pdf", "extensions to process, comma separated")
	census := flag.Bool("census", false, "report color-space usage per file (no rendering)")
	cmpDirs := flag.String("cmp", "", "compare two render output directories: -cmp old new")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owlrast: render pages, diff renders, or census color-space usage\n\nUsage: owlrast [-out dir] [-pages n] [-dpi n] [-P n] <corpus dir>\n       owlrast -cmp old new\n       owlrast -census <corpus dir>\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *cmpDirs != "" {
		parts := strings.Fields(*cmpDirs)
		if len(parts) != 2 {
			fmt.Fprintln(os.Stderr, "owlrast: -cmp expects two directory paths")
			os.Exit(2)
		}
		if err := compareDirs(parts[0], parts[1]); err != nil {
			fmt.Fprintf(os.Stderr, "owlrast: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	dir := flag.Arg(0)

	var paths, rels []string
	{
		extSet := map[string]bool{}
		for _, e := range strings.Split(*exts, ",") {
			if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
				extSet["."+strings.TrimPrefix(e, ".")] = true
			}
		}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && extSet[strings.ToLower(filepath.Ext(d.Name()))] {
				rel, err := filepath.Rel(dir, p)
				if err != nil {
					return err
				}
				paths = append(paths, p)
				rels = append(rels, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "owlrast: read corpus directory: %v\n", err)
			os.Exit(1)
		}
		if len(paths) == 0 {
			fmt.Fprintf(os.Stderr, "owlrast: no corpus files matching -ext %s\n", *exts)
			os.Exit(1)
		}
		// Sort by relative path, keeping paths aligned.
		idx := make([]int, len(paths))
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return rels[idx[a]] < rels[idx[b]] })
		sortedPaths := make([]string, len(paths))
		sortedRels := make([]string, len(paths))
		for i, j := range idx {
			sortedPaths[i], sortedRels[i] = paths[j], rels[j]
		}
		paths, rels = sortedPaths, sortedRels
	}

	switch {
	case *census:
		runCensus(paths, rels, *password, *timeoutSec, *parallel)
	case *outDir != "":
		runRender(paths, rels, *outDir, *pages, *dpi, *password, *timeoutSec, *parallel)
	default:
		fmt.Fprintln(os.Stderr, "owlrast: render mode needs -out; or use -census / -cmp")
		os.Exit(2)
	}
}

func runCensus(paths, rels []string, password string, timeoutSec, parallel int) {
	rows := make([]censusRow, len(paths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
			defer cancel()
			rows[i] = censusOne(paths[i], rels[i], password, ctx)
		}(i)
	}
	wg.Wait()

	var affected int
	var totals censusRow
	for _, r := range rows {
		if r.Err != "" {
			fmt.Printf("%-52s error: %s\n", r.File, r.Err)
			continue
		}
		if r.ICCBased+r.CalRGB+r.CalGray+r.Lab+r.Indexed+r.Separ+r.DeviceN > 0 {
			affected++
			fmt.Printf("%-52s pages=%-3d icc=%d(gray=%d multi=%d) calrgb=%d calgray=%d lab=%d indexed=%d sep=%d devicen=%d\n",
				r.File, r.Pages, r.ICCBased, r.ICCGray, r.ICCMulti, r.CalRGB, r.CalGray, r.Lab, r.Indexed, r.Separ, r.DeviceN)
		}
		totals.ICCBased += r.ICCBased
		totals.ICCGray += r.ICCGray
		totals.ICCMulti += r.ICCMulti
		totals.CalRGB += r.CalRGB
		totals.CalGray += r.CalGray
		totals.Lab += r.Lab
		totals.Indexed += r.Indexed
		totals.Separ += r.Separ
		totals.DeviceN += r.DeviceN
	}
	fmt.Printf("\nfiles with calibrated/ICC features: %d / %d\n", affected, len(rows))
	fmt.Printf("totals: icc=%d (gray=%d multi=%d) calrgb=%d calgray=%d lab=%d indexed=%d sep=%d devicen=%d\n",
		totals.ICCBased, totals.ICCGray, totals.ICCMulti, totals.CalRGB, totals.CalGray, totals.Lab, totals.Indexed, totals.Separ, totals.DeviceN)
}

// censusOne walks one file's page resources and counts color-space features.
func censusOne(path, rel, password string, ctx context.Context) (row censusRow) {
	row.File = rel
	data, err := os.ReadFile(path)
	if err != nil {
		row.Err = err.Error()
		return row
	}
	doc, err := openDoc(ctx, data, password)
	if err != nil {
		row.Err = err.Error()
		return row
	}
	defer func() {
		if r := recover(); r != nil {
			row.Err = fmt.Sprintf("internal panic: %v", r)
		}
	}()
	root := doc.Root()
	if root == nil {
		row.Err = "missing catalog"
		return row
	}
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		row.Err = "missing page tree"
		return row
	}
	pgs := collectRenderPages(doc, pagesDict, 0)
	row.Pages = len(pgs)
	for _, pg := range pgs {
		walkResourcesCensus(doc, pg, &row)
	}
	return row
}

// walkResourcesCensus scans one page's resources: /ColorSpace entries, image
// /ColorSpace, form XObject resources, pattern and ExtGState dictionaries,
// plus annotation appearance resources. Depth is bounded by recursion caps.
func walkResourcesCensus(doc *syntax.Document, pg *syntax.Dict, row *censusRow) {
	if grp, _ := doc.Resolve(pg.Get("Group")).(*syntax.Dict); grp != nil {
		if cs := doc.Resolve(grp.Get("CS")); cs != nil {
			classifyCensus(doc, cs, row, 0)
		}
	}
	res, _ := doc.Resolve(pg.Get("Resources")).(*syntax.Dict)
	if res == nil {
		return
	}
	if csDict, _ := doc.Resolve(res.Get("ColorSpace")).(*syntax.Dict); csDict != nil {
		for _, v := range dictValues(csDict) {
			classifyCensus(doc, doc.Resolve(v), row, 0)
		}
	}
	if xo, _ := doc.Resolve(res.Get("XObject")).(*syntax.Dict); xo != nil {
		for _, v := range dictValues(xo) {
			stm, ok := doc.Resolve(v).(*syntax.Stream)
			if !ok {
				continue
			}
			switch stringOf(doc.Resolve(stm.Dict.Get("Subtype"))) {
			case "Image":
				if cs := doc.Resolve(stm.Dict.Get("ColorSpace")); cs != nil {
					classifyCensus(doc, cs, row, 0)
				}
			case "Form":
				if g, _ := doc.Resolve(stm.Dict.Get("Group")).(*syntax.Dict); g != nil {
					if cs := doc.Resolve(g.Get("CS")); cs != nil {
						classifyCensus(doc, cs, row, 0)
					}
				}
				if sub, _ := doc.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); sub != nil {
					walkResourceDictCensus(doc, sub, row, 0)
				}
			}
		}
	}
	if sh, _ := doc.Resolve(res.Get("Shading")).(*syntax.Dict); sh != nil {
		for _, v := range dictValues(sh) {
			sd, ok := doc.Resolve(v).(*syntax.Dict)
			if !ok {
				continue
			}
			if cs := doc.Resolve(sd.Get("ColorSpace")); cs != nil {
				classifyCensus(doc, cs, row, 0)
			}
		}
	}
	if pat, _ := doc.Resolve(res.Get("Pattern")).(*syntax.Dict); pat != nil {
		for _, v := range dictValues(pat) {
			pd, ok := doc.Resolve(v).(*syntax.Dict)
			if !ok {
				continue
			}
			if cs := doc.Resolve(pd.Get("ColorSpace")); cs != nil {
				classifyCensus(doc, cs, row, 0)
			}
			if sub, _ := doc.Resolve(pd.Get("Resources")).(*syntax.Dict); sub != nil {
				walkResourceDictCensus(doc, sub, row, 0)
			}
		}
	}
	if eg, _ := doc.Resolve(res.Get("ExtGState")).(*syntax.Dict); eg != nil {
		for _, v := range dictValues(eg) {
			gs, ok := doc.Resolve(v).(*syntax.Dict)
			if !ok {
				continue
			}
			if sm, _ := doc.Resolve(gs.Get("SMask")).(*syntax.Dict); sm != nil {
				if g, _ := doc.Resolve(sm.Get("G")).(*syntax.Dict); g != nil {
					if cs := doc.Resolve(g.Get("CS")); cs != nil {
						classifyCensus(doc, cs, row, 0)
					}
				}
			}
		}
	}
	if anns, _ := doc.Resolve(pg.Get("Annots")).(syntax.Array); anns != nil {
		for _, a := range anns {
			ad, ok := doc.Resolve(a).(*syntax.Dict)
			if !ok {
				continue
			}
			ap, _ := doc.Resolve(ad.Get("AP")).(*syntax.Dict)
			if ap == nil {
				continue
			}
			for _, k := range []string{"N", "R", "D"} {
				stm, ok := doc.Resolve(ap.Get(k)).(*syntax.Stream)
				if !ok {
					continue
				}
				if sub, _ := doc.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); sub != nil {
					walkResourceDictCensus(doc, sub, row, 0)
				}
			}
		}
	}
}

// walkResourceDictCensus is walkResourcesCensus for a nested /Resources dict.
func walkResourceDictCensus(doc *syntax.Document, res *syntax.Dict, row *censusRow, depth int) {
	if depth > 4 || res == nil {
		return
	}
	if csDict, _ := doc.Resolve(res.Get("ColorSpace")).(*syntax.Dict); csDict != nil {
		for _, v := range dictValues(csDict) {
			classifyCensus(doc, doc.Resolve(v), row, 0)
		}
	}
	if xo, _ := doc.Resolve(res.Get("XObject")).(*syntax.Dict); xo != nil {
		for _, v := range dictValues(xo) {
			stm, ok := doc.Resolve(v).(*syntax.Stream)
			if !ok {
				continue
			}
			switch stringOf(doc.Resolve(stm.Dict.Get("Subtype"))) {
			case "Image":
				if cs := doc.Resolve(stm.Dict.Get("ColorSpace")); cs != nil {
					classifyCensus(doc, cs, row, 0)
				}
			case "Form":
				if sub, _ := doc.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); sub != nil {
					walkResourceDictCensus(doc, sub, row, depth+1)
				}
			}
		}
	}
}

// classifyCensus counts one colorspace object's feature kind (arrays only;
// device names are exact and not tracked).
func classifyCensus(doc *syntax.Document, obj syntax.Object, row *censusRow, depth int) {
	if depth > 6 {
		return
	}
	arr, ok := obj.(syntax.Array)
	if !ok || len(arr) == 0 {
		return
	}
	switch stringOf(doc.Resolve(arr[0])) {
	case "ICCBased":
		row.ICCBased++
		if len(arr) >= 2 {
			if stm, ok := doc.Resolve(arr[1]).(*syntax.Stream); ok {
				n := intOf64(doc.Resolve(stm.Dict.Get("N")))
				switch n {
				case 1:
					row.ICCGray++
				case 3:
				default:
					row.ICCMulti++
				}
			}
		}
	case "CalRGB":
		row.CalRGB++
	case "CalGray":
		row.CalGray++
	case "Lab":
		row.Lab++
	case "Indexed":
		row.Indexed++
		if len(arr) >= 2 {
			classifyCensus(doc, doc.Resolve(arr[1]), row, depth+1)
		}
	case "Separation":
		row.Separ++
		if len(arr) >= 3 {
			classifyCensus(doc, doc.Resolve(arr[2]), row, depth+1)
		}
	case "DeviceN":
		row.DeviceN++
		if len(arr) >= 3 {
			classifyCensus(doc, doc.Resolve(arr[2]), row, depth+1)
		}
	}
}

func stringOf(v syntax.Object) string {
	if n, ok := v.(syntax.Name); ok {
		return string(n)
	}
	return ""
}

// dictValues iterates a dictionary's values in key order.
func dictValues(d *syntax.Dict) []syntax.Object {
	if d == nil {
		return nil
	}
	keys := d.Keys()
	sort.Strings(keys)
	out := make([]syntax.Object, 0, len(keys))
	for _, k := range keys {
		out = append(out, d.Get(k))
	}
	return out
}

func intOf64(v syntax.Object) int64 {
	switch t := v.(type) {
	case syntax.Int:
		return int64(t)
	case syntax.Real:
		return int64(t)
	}
	return 0
}

// openDoc parses one document with the parse work on a goroutine so the
// watchdog timeout stays effective for panics as well.
func openDoc(ctx context.Context, data []byte, password string) (*syntax.Document, error) {
	type outcome struct {
		doc *syntax.Document
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{err: fmt.Errorf("internal panic: %v", r)}
			}
		}()
		doc, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), password)
		ch <- outcome{doc, err}
	}()
	select {
	case o := <-ch:
		return o.doc, o.err
	case <-ctx.Done():
		return nil, fmt.Errorf("parse timeout")
	}
}

func runRender(paths, rels []string, outDir string, pages, dpi int, password string, timeoutSec, parallel int) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "owlrast: %v\n", err)
		os.Exit(1)
	}
	manifest, err := os.Create(filepath.Join(outDir, "manifest.jsonl"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "owlrast: %v\n", err)
		os.Exit(1)
	}
	defer manifest.Close()
	w := bufio.NewWriter(manifest)
	defer w.Flush()
	var mu sync.Mutex

	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
			defer cancel()
			rows := renderOne(paths[i], rels[i], outDir, pages, dpi, password, ctx)
			mu.Lock()
			for _, r := range rows {
				b, _ := json.Marshal(r)
				w.Write(append(b, '\n'))
			}
			w.Flush()
			mu.Unlock()
		}(i)
	}
	wg.Wait()
}

func renderOne(path, rel, outDir string, pages, dpi int, password string, ctx context.Context) (rows []renderRow) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "PANIC %s: %v\n", rel, r)
			debug.PrintStack()
			rows = []renderRow{{File: rel, Err: fmt.Sprintf("internal panic: %v", r)}}
		}
	}()
	data, err := os.ReadFile(path)
	if err != nil {
		return []renderRow{{File: rel, Err: err.Error()}}
	}
	doc, err := openDoc(ctx, data, password)
	if err != nil {
		return []renderRow{{File: rel, Err: err.Error()}}
	}
	root := doc.Root()
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return []renderRow{{File: rel, Err: "missing page tree"}}
	}
	pgs := collectRenderPages(doc, pagesDict, 0)
	n := pages
	if n > len(pgs) {
		n = len(pgs)
	}
	base := safeName(rel)
	for i := 0; i < n; i++ {
		start := time.Now()
		pg, err := raster.RenderPage(doc, pgs[i], raster.Options{DPI: float64(dpi), Context: ctx})
		if err != nil || pg == nil || pg.Image == nil {
			rows = append(rows, renderRow{File: rel, Page: i + 1, Err: fmt.Sprintf("render page %d: %v", i+1, err)})
			continue
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, pg.Image); err != nil {
			rows = append(rows, renderRow{File: rel, Page: i + 1, Err: err.Error()})
			continue
		}
		sum := sha256.Sum256(buf.Bytes())
		name := fmt.Sprintf("%s-p%d.png", base, i+1)
		if err := os.WriteFile(filepath.Join(outDir, name), buf.Bytes(), 0o644); err != nil {
			rows = append(rows, renderRow{File: rel, Page: i + 1, Err: err.Error()})
			continue
		}
		rows = append(rows, renderRow{
			File: rel, Page: i + 1, PNG: name,
			W:      pg.Image.Bounds().Dx(),
			H:      pg.Image.Bounds().Dy(),
			SHA256: hex.EncodeToString(sum[:]),
			MS:     time.Since(start).Milliseconds(),
		})
	}
	return rows
}

// safeName flattens a corpus-relative path into a collision-resistant file prefix.
func safeName(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	base := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)))
	if len(base) > 40 {
		base = base[:40]
	}
	return fmt.Sprintf("%s-%s", base, hex.EncodeToString(sum[:6]))
}

// compareDirs diffs two render output directories by their manifests.
func compareDirs(oldDir, newDir string) error {
	oldRows, err := readManifest(filepath.Join(oldDir, "manifest.jsonl"))
	if err != nil {
		return err
	}
	newRows, err := readManifest(filepath.Join(newDir, "manifest.jsonl"))
	if err != nil {
		return err
	}
	oldByKey := map[string]renderRow{}
	for _, r := range oldRows {
		if r.Err == "" {
			oldByKey[manifestKey(r)] = r
		}
	}
	newByKey := map[string]renderRow{}
	for _, r := range newRows {
		if r.Err == "" {
			newByKey[manifestKey(r)] = r
		}
	}

	var identical, dimMismatch int
	var changed, missingNew, missingOld []cmpRow
	for key, nr := range newByKey {
		or, ok := oldByKey[key]
		if !ok {
			missingOld = append(missingOld, cmpRow{File: nr.File, Page: nr.Page, Reason: "missing-old"})
			continue
		}
		if nr.SHA256 == or.SHA256 {
			identical++
			continue
		}
		if nr.W != or.W || nr.H != or.H {
			dimMismatch++
			changed = append(changed, cmpRow{File: nr.File, Page: nr.Page, Reason: "dim"})
			continue
		}
		cr, err := diffPNG(filepath.Join(oldDir, or.PNG), filepath.Join(newDir, nr.PNG))
		if err != nil {
			return err
		}
		cr.File, cr.Page = nr.File, nr.Page
		changed = append(changed, cr)
	}
	for key, or := range oldByKey {
		if _, ok := newByKey[key]; !ok {
			missingNew = append(missingNew, cmpRow{File: or.File, Page: or.Page, Reason: "missing-new"})
		}
	}

	sort.Slice(changed, func(i, j int) bool { return changed[i].MeanD > changed[j].MeanD })
	fmt.Printf("entries: %d identical, %d changed (%d dim mismatch), %d old-only, %d new-only\n",
		identical, len(changed), dimMismatch, len(missingOld), len(missingNew))
	if len(changed) > 0 {
		fmt.Printf("%-44s %5s %9s %6s %8s\n", "sample", "page", "mean", "max", "pct>16")
		for i, c := range changed {
			if i >= 40 {
				fmt.Printf("  ... and %d more\n", len(changed)-40)
				break
			}
			if c.Reason != "" {
				fmt.Printf("%-44s %5d %s\n", c.File, c.Page, c.Reason)
				continue
			}
			fmt.Printf("%-44s %5d %9.2f %6d %7.2f%%\n", c.File, c.Page, c.MeanD, c.MaxD, c.PctDiff*100)
		}
	}
	for _, c := range missingOld {
		fmt.Printf("old-only: %s p%d\n", c.File, c.Page)
	}
	for _, c := range missingNew {
		fmt.Printf("new-only: %s p%d\n", c.File, c.Page)
	}
	return nil
}

func manifestKey(r renderRow) string { return fmt.Sprintf("%s#%d", r.File, r.Page) }

func readManifest(path string) ([]renderRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []renderRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r renderRow
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, fmt.Errorf("manifest %s: %w", path, err)
		}
		rows = append(rows, r)
	}
	return rows, sc.Err()
}

// diffPNG compares two same-size PNGs pixel-wise and returns summary metrics.
func diffPNG(pathA, pathB string) (cmpRow, error) {
	fa, err := os.Open(pathA)
	if err != nil {
		return cmpRow{}, err
	}
	defer fa.Close()
	imgA, err := png.Decode(fa)
	if err != nil {
		return cmpRow{}, fmt.Errorf("decode %s: %w", pathA, err)
	}
	fb, err := os.Open(pathB)
	if err != nil {
		return cmpRow{}, err
	}
	defer fb.Close()
	imgB, err := png.Decode(fb)
	if err != nil {
		return cmpRow{}, fmt.Errorf("decode %s: %w", pathB, err)
	}
	a, okA := imgA.(*image.RGBA)
	b, okB := imgB.(*image.RGBA)
	if !okA || !okB {
		return cmpRow{}, fmt.Errorf("png not RGBA")
	}
	if a.Bounds() != b.Bounds() {
		return cmpRow{Reason: "dim"}, nil
	}
	var sumD int64
	var maxD int
	var nDiff int
	n := len(a.Pix) / 4
	for i := 0; i < len(a.Pix); i += 4 {
		for c := 0; c < 3; c++ { // skip alpha (always 255)
			d := int(a.Pix[i+c]) - int(b.Pix[i+c])
			if d < 0 {
				d = -d
			}
			if d > 0 {
				sumD += int64(d)
				if d > maxD {
					maxD = d
				}
			}
		}
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			nDiff++
		}
	}
	cr := cmpRow{MaxD: maxD}
	cr.MeanD = float64(sumD) / float64(int64(n)*3)
	cr.PctDiff = float64(nDiff) / float64(n)
	return cr, nil
}

// collectRenderPages walks the page tree like the library's collectPages,
// inheriting MediaBox/Resources into child nodes.
func collectRenderPages(pdf *syntax.Document, node *syntax.Dict, depth int) []*syntax.Dict {
	if depth > 32 || node == nil {
		return nil
	}
	if stringOf(pdf.Resolve(node.Get("Type"))) == "Page" {
		return []*syntax.Dict{node}
	}
	var out []*syntax.Dict
	kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array)
	if !ok {
		return nil
	}
	for _, k := range kids {
		if kid, ok := pdf.Resolve(k).(*syntax.Dict); ok {
			inheritForRender(kid, node, "MediaBox")
			inheritForRender(kid, node, "Resources")
			out = append(out, collectRenderPages(pdf, kid, depth+1)...)
		}
	}
	return out
}

func inheritForRender(child, parent *syntax.Dict, name string) {
	if !child.Has(name) {
		child.Set(name, parent.Get(name))
	}
}
