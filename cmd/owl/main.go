// owl command line tool: parses documents and exports text, Markdown, HTML, EPUB,
// DOCX, XLSX, PDF, content_list, retrieval chunks or IR JSON.
// Usage: owl [-format text|md|html|epub|docx|xlsx|pdf|content_list|json|json-slices|jsonl|csv|tsv|info|debug|chunks] [-entry id|path] [-password pwd] [-rtl-dst visual|logical] [-ocr] [-o out] <input>
//
//	owl models download|use|ls|rm ...  manage optional model profiles ("owl models -h")
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

// cliFormats lists the accepted -format values with their one-line help. The
// flag help, the usage banner and the unknown-format error all read this one
// table, so the three surfaces an agent may read cannot drift apart.
var cliFormats = []struct{ name, desc string }{
	{"text", "plain text projection (default)"},
	{"md", "Markdown projection"},
	{"html", "semantic HTML projection"},
	{"epub", "EPUB 3 container (media embedded, use with -media-dir)"},
	{"docx", "content-faithful DOCX export (headings/lists/tables/images, formulas as latex text)"},
	{"xlsx", "extracted tables as a XLSX workbook (one sheet per table; PDF table-cell images placed into their cells)"},
	{"pdf", "PDF export (with layout geometry: in-place placement; otherwise reflow with auto pagination; Latin text via base14 with zero embedding; CJK requires -pdf-font)"},
	{"content_list", "MinerU-compatible block-level JSON (type+bbox)"},
	{"json", "IR serialization"},
	{"json-slices", "IR sharded into a directory (manifest.json + slice-N.json; -o is the output directory; workbooks slice per worksheet, slide decks per slide, PDF/OFD per page, EPUB per chapter, other flow documents a single slice; generated from the streaming backends when available)"},
	{"jsonl", "newline-delimited content blocks (ContentList entries, one per line, for streaming consumers)"},
	{"csv", "extracted tables as CSV (RFC 4180), blank-line separated"},
	{"tsv", "extracted tables as tab-separated values, blank-line separated"},
	{"info", "lightweight inspection JSON (format/metadata/encryption/counts/attachments; no content parsing)"},
	{"debug", "offline debug view (self-contained HTML: page bitmaps with block/reading-order/table-grid overlays, captions, diagnostics)"},
	{"chunks", "retrieval passages with heading paths and provenance, one JSON object per line (use with -chunk-budget)"},
}

// cliFormatNames returns the accepted -format values joined by "|".
func cliFormatNames() string {
	names := make([]string, len(cliFormats))
	for i, f := range cliFormats {
		names[i] = f.name
	}
	return strings.Join(names, "|")
}

// cliFormatHelp renders the usage banner's Formats section from the same table.
func cliFormatHelp() string {
	var b strings.Builder
	for _, f := range cliFormats {
		fmt.Fprintf(&b, "  %-13s %s\n", f.name, f.desc)
	}
	return b.String()
}

// parseRegionSpec parses a -region value "page:x0,y0,x1,y1" (pt, top-left origin).
func parseRegionSpec(s string) (int, owl.Rect, error) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, owl.Rect{}, fmt.Errorf("region spec must be page:x0,y0,x1,y1, got %q", s)
	}
	page, err := strconv.Atoi(parts[0])
	if err != nil || page < 1 {
		return 0, owl.Rect{}, fmt.Errorf("region page must be a positive integer, got %q", parts[0])
	}
	coords := strings.Split(parts[1], ",")
	if len(coords) != 4 {
		return 0, owl.Rect{}, fmt.Errorf("region needs 4 coordinates x0,y0,x1,y1, got %q", parts[1])
	}
	var v [4]float64
	for i, c := range coords {
		f, ferr := strconv.ParseFloat(strings.TrimSpace(c), 64)
		if ferr != nil {
			return 0, owl.Rect{}, fmt.Errorf("region coordinate %q: %v", c, ferr)
		}
		v[i] = f
	}
	return page, owl.Rect{X0: v[0], Y0: v[1], X1: v[2], Y1: v[3]}, nil
}

// version is stamped at release builds via -ldflags -X; "devel" means a
// source build, where the toolchain-recorded VCS revision is reported instead.
var version = "devel"

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "models" {
		runModels(os.Args[2:])
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "upgrade" {
		runUpgrade(os.Args[2:])
		return
	}
	runParse(os.Args[1:])
}

func runParse(args []string) {
	fs := flag.NewFlagSet("owl", flag.ExitOnError)
	format := fs.String("format", "text", "export format: "+cliFormatNames())
	out := fs.String("o", "", "output file (default stdout)")
	password := fs.String("password", "", "password for encrypted documents (PDF, OOXML and legacy Office encryption)")
	rtlDst := fs.String("rtl-dst", "visual", "RTL ligature dst order: visual (reverse like poppler) | logical (emit spec logical order, fixes lam-alef reversal)")
	useOCR := fs.Bool("ocr", false, "enable OCR for scanned pages (pages without a text layer; full-page images use raw pixels, mixed/multi-image pages are fully rasterized)")
	renderDPI := fs.Int("render-dpi", 0, "rasterization DPI for scanned-page OCR (default 200; only applies to mixed/multi-image pages needing full-page rendering)")
	ocrModelDir := fs.String("ocr-model-dir", "", "OCR model directory (det.onnx/rec.onnx/cls.onnx/dict.txt; default uses embedded small weights)")
	ocrRecModelDir := fs.String("ocr-rec-model-dir", "", "recognition model directory (rec.onnx; for multilingual recognition, takes precedence over the rec.onnx in -ocr-model-dir; the model carries its own character table so no dict.txt is needed; det/cls keep embedded weights)")
	ocrRecModelRoot := fs.String("ocr-rec-model-root", "", "root directory of multilingual recognition packs (one subdirectory per language/script containing rec.onnx); routes each page by script fit with per-line overrides; mutually exclusive with -ocr-rec-model-dir")
	ocrBackend := fs.String("ocr-backend", "", "OCR inference backend (compute registered name, e.g. mps, cuda; default go=gobackend CPU)")
	layoutModelDir := fs.String("layout-model-dir", "", "layout model directory (layout.onnx, official PP-DocLayoutV2 ONNX; when set, scanned pages/images are assembled by layout region: region routing, heading promotion, reading order)")
	formulaModelDir := fs.String("formula-model-dir", "", "formula model directory (formula.onnx + tokenizer.json, PP-FormulaNet_plus-M; requires -layout-model-dir; display_formula regions emit LaTeX blocks, inline_formula regions are written back into the line text)")
	altText := fs.Bool("alt", true, "emit Tagged PDF /Alt alternative text (readable descriptions of images/formulas) as body content")
	mediaDir := fs.String("media-dir", "", "media root directory (enables PDF image extraction; the library hosts <root>/<doc name>-<8-char digest>/ subdirectories to isolate documents)")
	recurseDepth := fs.Int("recurse-depth", 0, "parse container attachments recursively up to N levels (EML/MSG/ZIP/TAR; 0 = attachments stay media)")
	entrySel := fs.String("entry", "", "ZIP/TAR archives: parse only the selected entry (ID from the -format info listing, or exact entry path; ambiguous paths report their IDs)")
	deskew := fs.Bool("deskew", false, "deskew small-angle scanned pages (projection method, detects within ±5°, rotates only above 0.3°)")
	pages := fs.String("pages", "", "PDF page selection (e.g. 1,3-5, 1-based original page numbers; only selected pages are parsed, IR page numbers are not reordered)")
	pdfFont := fs.String("pdf-font", "", "CJK font for PDF export (TrueType path; required when the document contains non-Latin text; embedded as a glyph subset on export)")
	pdfRepeatHeaders := fs.Bool("pdf-repeat-table-headers", true, "pdf export reflow: repeat table header rows on continuation pages when a table splits across pages")
	gfmTables := fs.Bool("gfm-tables", false, "md export: render simple tables (no spans/nested tables) as GFM pipe tables instead of HTML-in-Markdown; complex tables keep HTML")
	region := fs.String("region", "", "extract one page region before export: page:x0,y0,x1,y1 in pt (top-left origin, crop semantics; PDF-style paginated documents)")
	chunkBudget := fs.Int("chunk-budget", 0, "chunks format: per-chunk character budget (0 = unbounded, one passage per section)")
	chunkOverlap := fs.Int("chunk-overlap", 0, "chunks format: trailing-block overlap carried into the next passage (same unit as -chunk-budget; sections and split tables do not overlap)")
	showVersion := fs.Bool("version", false, "print version and exit")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "owl: command line tool of the pure-Go universal document parsing library\n\nUsage: owl [-format %s] [-entry id|path] [-password pwd] [-rtl-dst visual|logical] [-ocr] [-o out] <input>\n\nModel management:\n  owl models download|use|ls|rm    optional OCR/layout/formula model profiles (see 'owl models -h' and docs/models.md)\n\nUpgrade:\n  owl upgrade                  self-update the CLI to the latest GitHub release\n\nFormats:\n%s", cliFormatNames(), cliFormatHelp())
		fs.PrintDefaults()
	}
	fs.Parse(args)

	if *showVersion {
		fmt.Println(versionLine())
		return
	}

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	input := fs.Arg(0)

	// Precedence: flag > config > built-in default. A config value is only
	// taken where the flag was not given, and every value taken from the
	// config is reported on stderr.
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	applyModelConfig(cfg, cfgPath, map[string]*string{
		"ocr-model-dir":      ocrModelDir,
		"ocr-rec-model-dir":  ocrRecModelDir,
		"ocr-rec-model-root": ocrRecModelRoot,
		"ocr-backend":        ocrBackend,
		"layout-model-dir":   layoutModelDir,
		"formula-model-dir":  formulaModelDir,
	})

	f, err := os.Open(input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: open input: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	opts := []owl.Option{owl.WithPassword(*password), owl.WithAltText(*altText), owl.WithPDFRepeatTableHeaders(*pdfRepeatHeaders)}
	if *useOCR || *layoutModelDir != "" || *formulaModelDir != "" {
		engOpts := []ocr.Option{}
		if *ocrModelDir != "" {
			engOpts = append(engOpts, ocr.WithModelDir(*ocrModelDir))
		}
		if *ocrRecModelDir != "" {
			engOpts = append(engOpts, ocr.WithRecModelDir(*ocrRecModelDir))
		}
		if *ocrRecModelRoot != "" {
			engOpts = append(engOpts, ocr.WithRecModelRoot(*ocrRecModelRoot))
		}
		if *ocrBackend != "" {
			engOpts = append(engOpts, ocr.WithBackend(*ocrBackend))
		}
		if *layoutModelDir != "" {
			engOpts = append(engOpts, ocr.WithLayoutModelDir(*layoutModelDir))
		}
		if *deskew {
			engOpts = append(engOpts, ocr.WithDeskew(true))
		}
		if *formulaModelDir != "" {
			engOpts = append(engOpts, ocr.WithFormulaModelDir(*formulaModelDir))
		}
		engine, err := ocr.New(engOpts...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: init OCR engine: %v\n", err)
			os.Exit(1)
		}
		hintRuntime()
		if *useOCR {
			opts = append(opts, owl.WithOCR(engine))
		}
		if *layoutModelDir != "" {
			opts = append(opts, owl.WithLayout(engine))
		}
		if *formulaModelDir != "" {
			opts = append(opts, owl.WithFormula(engine))
		}
	}
	if *recurseDepth > 0 {
		opts = append(opts, owl.WithRecursion(*recurseDepth))
	}
	if *rtlDst == "logical" {
		opts = append(opts, owl.WithRTLDstOrder(owl.RTLDstLogical))
	}
	if *mediaDir != "" {
		opts = append(opts, owl.WithMediaDir(*mediaDir), owl.WithPDFMedia(true))
	}
	if *pages != "" {
		opts = append(opts, owl.WithPages(*pages))
	}
	if *renderDPI > 0 {
		opts = append(opts, owl.WithRenderDPI(*renderDPI))
	}
	if *pdfFont != "" {
		opts = append(opts, owl.WithPDFFont(*pdfFont))
	}
	// Lightweight inspection (-format info) reports format/metadata/counts
	// without parsing content: it must not run the full parse below.
	if *format == "info" {
		info, err := owl.Inspect(context.Background(), owl.NewSource(input, f), owl.WithPassword(*password))
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: inspect: %v\n", err)
			os.Exit(1)
		}
		data, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: info serialization: %v\n", err)
			os.Exit(1)
		}
		if *out == "" {
			fmt.Println(string(data))
			return
		}
		if err := os.WriteFile(*out, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "owl: write output: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Offline debug view (-format debug) re-parses with a geometry trace and
	// renders page bitmaps; it must not run the single-pass parse below.
	if *format == "debug" {
		raw, rerr := io.ReadAll(f)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "owl: read input: %v\n", rerr)
			os.Exit(1)
		}
		var buf bytes.Buffer
		if derr := owl.DebugView(context.Background(), raw, &buf, opts...); derr != nil {
			fmt.Fprintf(os.Stderr, "owl: debug view: %v\n", derr)
			os.Exit(1)
		}
		if *out == "" {
			os.Stdout.Write(buf.Bytes())
			fmt.Println()
			return
		}
		if err := os.WriteFile(*out, buf.Bytes(), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "owl: write output: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// json-slices streams slices from the streaming backends when no entry
	// selection or region crop is requested (those need the whole document).
	if *format == "json-slices" && *entrySel == "" && *region == "" {
		dir := *out
		if dir == "" {
			dir = strings.TrimSuffix(input, path.Ext(input)) + "-slices"
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "owl: create output dir: %v\n", err)
			os.Exit(1)
		}
		var files []string
		var sizes []int64
		manifest, err := owl.StreamSlices(context.Background(), owl.NewSource(input, f), func(entry owl.SliceEntry, doc *owl.Document) error {
			payload, err := owl.MarshalJSON(doc)
			if err != nil {
				return fmt.Errorf("slice %s: %w", entry.ID, err)
			}
			name := fmt.Sprintf("slice-%d.json", len(files))
			if err := os.WriteFile(filepath.Join(dir, name), payload, 0o644); err != nil {
				return fmt.Errorf("write slice: %w", err)
			}
			files = append(files, name)
			sizes = append(sizes, int64(len(payload)))
			return nil
		}, opts...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: parse: %v\n", err)
			os.Exit(1)
		}
		for i := range manifest.Entries {
			if i < len(files) {
				manifest.Entries[i].File = files[i]
				manifest.Entries[i].Bytes = sizes[i]
			}
		}
		mdata, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: manifest serialization: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), mdata, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "owl: write manifest: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "owl: wrote %d slice(s) to %s\n", len(manifest.Entries), dir)
		return
	}

	doc, err := parseInput(context.Background(), input, f, *entrySel, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: parse: %v\n", err)
		os.Exit(1)
	}
	if *region != "" {
		page, rect, rerr := parseRegionSpec(*region)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "owl: %v\n", rerr)
			os.Exit(2)
		}
		doc, rerr = owl.Region(doc, page, rect)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "owl: region: %v\n", rerr)
			os.Exit(1)
		}
	}

	// json-slices writes a directory of lazy-loading payloads instead of a
	// single data stream: manifest.json plus one standalone IR file per
	// slice (worksheet, slide, page or chapter; flow documents emit a single
	// slice). This fallback path needs the whole document for region/entry
	// selection; the common path above streams slices.
	if *format == "json-slices" {
		dir := *out
		if dir == "" {
			dir = strings.TrimSuffix(input, path.Ext(input)) + "-slices"
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "owl: create output dir: %v\n", err)
			os.Exit(1)
		}
		manifest := owl.Manifest(doc)
		for i := range manifest.Entries {
			payload, err := owl.SliceJSON(doc, i)
			if err != nil {
				fmt.Fprintf(os.Stderr, "owl: slice %d: %v\n", i, err)
				os.Exit(1)
			}
			name := fmt.Sprintf("slice-%d.json", i)
			if err := os.WriteFile(filepath.Join(dir, name), payload, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "owl: write slice: %v\n", err)
				os.Exit(1)
			}
			manifest.Entries[i].File = name
			manifest.Entries[i].Bytes = int64(len(payload))
		}
		mdata, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: manifest serialization: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), mdata, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "owl: write manifest: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "owl: wrote %d slice(s) to %s\n", len(manifest.Entries), dir)
		return
	}

	var data []byte
	switch *format {
	case "text":
		data = []byte(owl.Text(doc))
	case "md":
		if *gfmTables {
			data = []byte(owl.Markdown(doc, owl.WithGFMTables(true)))
		} else {
			data = []byte(owl.Markdown(doc))
		}
	case "html":
		data = []byte(owl.HTML(doc))
	case "pdf":
		var buf bytes.Buffer
		if err := owl.PDF(doc, &buf, opts...); err != nil {
			fmt.Fprintf(os.Stderr, "owl: PDF export: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "docx":
		var buf bytes.Buffer
		if err := owl.DOCX(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: DOCX export: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "xlsx":
		var buf bytes.Buffer
		if err := owl.XLSX(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: XLSX export: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "epub":
		var buf bytes.Buffer
		if err := owl.EPUB(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: EPUB export: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "content_list":
		data, err = owl.ContentList(doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: content_list serialization: %v\n", err)
			os.Exit(1)
		}
	case "chunks":
		// Retrieval passages, one JSON object per line (JSONL convention).
		for _, c := range owl.Chunks(doc, owl.ChunkOptions{Budget: *chunkBudget, Overlap: *chunkOverlap}) {
			line, jerr := json.Marshal(c)
			if jerr != nil {
				fmt.Fprintf(os.Stderr, "owl: chunk serialization: %v\n", jerr)
				os.Exit(1)
			}
			data = append(data, line...)
			data = append(data, '\n')
		}
	case "jsonl":
		var buf bytes.Buffer
		if err := owl.JSONL(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: JSONL serialization: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "csv", "tsv":
		// Tables in document order, blank-line separated in one stream.
		var buf bytes.Buffer
		for i, td := range owl.Tables(doc) {
			if i > 0 {
				buf.WriteString("\n")
			}
			if *format == "csv" {
				buf.Write(owl.CSVTable(td))
			} else {
				buf.Write(owl.TSVTable(td))
			}
		}
		data = buf.Bytes()
	case "json":
		data, err = owl.MarshalJSON(doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: JSON serialization: %v\n", err)
			os.Exit(1)
		}
		// Pretty-print for readability — skipped for bulk payloads: IR of large
		// spreadsheets is dominated by per-cell records where indentation more
		// than doubles the size (60万格 → 53 MB 缩进 / 20 MB 紧凑).
		if int64(len(data)) <= 1<<20 {
			var pretty map[string]any
			if json.Unmarshal(data, &pretty) == nil {
				if pretty2, e := json.MarshalIndent(pretty, "", "  "); e == nil {
					data = pretty2
				}
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "owl: unknown format %q (choose %s)\n", *format, cliFormatNames())
		os.Exit(2)
	}

	if *out == "" {
		os.Stdout.Write(data)
		fmt.Println()
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "owl: write output: %v\n", err)
		os.Exit(1)
	}
}

// parseInput parses the input document, or a single archive entry when -entry
// is given: the selection is resolved against the archive listing (IDs stay
// valid past the 200-entry text listing cap), then only that entry is
// decompressed and parsed. One listing serves both steps, so a compressed tar
// is not decompressed twice.
func parseInput(ctx context.Context, input string, f *os.File, entrySel string, opts []owl.Option) (*owl.Document, error) {
	if entrySel == "" {
		return owl.Parse(ctx, owl.NewSource(input, f), opts...)
	}
	a, err := owl.OpenArchive(ctx, owl.NewSource(input, f))
	if err != nil {
		if errors.Is(err, owl.ErrUnsupported) {
			return nil, fmt.Errorf("-entry requires a ZIP or TAR archive: %w", err)
		}
		return nil, fmt.Errorf("open archive for -entry: %w", err)
	}
	id, err := strconv.Atoi(strings.TrimSpace(entrySel))
	if err != nil {
		var hits []int
		for _, e := range a.Entries() {
			if e.Name == entrySel {
				hits = append(hits, e.ID)
			}
		}
		switch len(hits) {
		case 0:
			return nil, fmt.Errorf("archive: entry not found: %s", entrySel)
		case 1:
			id = hits[0]
		default:
			return nil, fmt.Errorf("archive: ambiguous entry name %q (ids %v); select by id", entrySel, hits)
		}
	}
	return a.Parse(ctx, id, opts...)
}

// versionLine reports the build identity: a release stamp when the binary was
// built with -ldflags -X, otherwise the toolchain-recorded VCS revision (no
// tags required).
func versionLine() string {
	rev, when := "", ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				when = s.Value
			}
		}
	}
	return versionLineFrom(version, rev, when)
}

func versionLineFrom(v, rev, when string) string {
	switch {
	case v != "devel":
		return "owl version " + v
	case rev != "":
		line := "owl devel (commit " + rev
		if when != "" {
			line += ", built " + when
		}
		return line + ")"
	default:
		return "owl devel"
	}
}

// hintRuntime prints a one-time runtime hint (design 8.2/O5): non-SIMD builds
// are 1-2 orders of magnitude slower. Historically the darwin/arm64 + SIMD
// gobackend SME kernel had a nondeterministic output bug (gomlx/compute#108),
// which required deployments to inject GOMLX_GO_SIMD_SME=false; upstream
// v0.1.42 (#109) fixed it and reruns passed on the fixed version (2026-12-14),
// so the hint was removed; ocr/determinism_test.go remains as an upstream
// regression alarm.
func hintRuntime() {
	if !ocr.Capabilities().SIMD {
		fmt.Fprintln(os.Stderr, "owl: hint: this build lacks GOEXPERIMENT=simd; OCR inference is 1-2 orders of magnitude slower (set GOEXPERIMENT=simd at build time to enable SIMD kernels)")
	}
}
