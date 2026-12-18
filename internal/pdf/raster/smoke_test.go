package raster

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// TestRenderCorpusSmoke is an optional corpus smoke test: with
// OWL_CORPUS_SMOKE=1 it scans all PDFs in OWL_PDF_CORPUS (default
// /tmp/pdf-corpus), renders each file's first page, and summarizes
// successes/failures and degradation warnings (development check only, not
// part of regular CI).
func TestRenderCorpusSmoke(t *testing.T) {
	if os.Getenv("OWL_CORPUS_SMOKE") == "" {
		t.Skip("set OWL_CORPUS_SMOKE=1 to enable corpus smoke test")
	}
	dir := os.Getenv("OWL_PDF_CORPUS")
	if dir == "" {
		dir = "/tmp/pdf-corpus"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read corpus dir: %v", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	ok, failed, noPage, openErr, empty := 0, 0, 0, 0, 0
	warnCount := map[string]int{}
	var failNames []string
	var blankNames []string
	start := time.Now()
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			openErr++
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			openErr++
			continue
		}
		root := pdf.Root()
		if root == nil {
			openErr++
			continue
		}
		pagesDict, okp := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
		if !okp {
			openErr++
			continue
		}
		pages := collectTestPages(pdf, pagesDict)
		if len(pages) == 0 {
			noPage++
			continue
		}
		pg, err := RenderPage(pdf, pages[0], Options{DPI: 72, Context: t.Context()})
		if err != nil {
			failed++
			if len(failNames) < 20 {
				failNames = append(failNames, filepath.Base(path)+": "+err.Error())
			}
			continue
		}
		ok++
		nonWhite := false
		for i := 0; i < len(pg.Image.Pix); i += 4 {
			if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
				nonWhite = true
				break
			}
		}
		if !nonWhite {
			empty++
			var ws []string
			for w := range pg.Warnings {
				ws = append(ws, w)
			}
			sort.Strings(ws)
			if out := os.Getenv("OWL_BLANK_OUT"); out != "" {
				f, _ := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				if f != nil {
					f.WriteString(filepath.Base(path) + " [" + strings.Join(ws, ",") + "]\n")
					f.Close()
				}
			}
			if len(blankNames) < 12 {
				blankNames = append(blankNames, filepath.Base(path)+" ["+strings.Join(ws, ",")+"]")
			}
		}
		for w, n := range pg.Warnings {
			warnCount[w] += n
		}
	}
	t.Logf("corpus smoke: files %d ok %d failed %d no pages %d open errors %d blank renders %d elapsed %s",
		len(files), ok, failed, noPage, openErr, empty, time.Since(start).Round(time.Millisecond))
	if len(failNames) > 0 {
		t.Logf("failed samples:\n%s", strings.Join(failNames, "\n"))
	}
	if len(blankNames) > 0 {
		t.Logf("blank samples:\n%s", strings.Join(blankNames, "\n"))
	}
	type wc struct {
		k string
		n int
	}
	var ws []wc
	for k, n := range warnCount {
		ws = append(ws, wc{k, n})
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].n > ws[j].n })
	for i := 0; i < len(ws) && i < 15; i++ {
		t.Logf("warning %s: %d", ws[i].k, ws[i].n)
	}
}

// TestAnalyzePages collects Analyze results for first pages of PDFs in a
// directory (verifying the OCR fast-path decision and mixed text/image
// coverage). OWL_ANALYZE_DIR specifies the directory; only the first
// OWL_ANALYZE_LIMIT files are scanned.
func TestAnalyzePages(t *testing.T) {
	dir := os.Getenv("OWL_ANALYZE_DIR")
	if dir == "" {
		t.Skip("set OWL_ANALYZE_DIR to enable")
	}
	limit := 100
	if v := os.Getenv("OWL_ANALYZE_LIMIT"); v != "" {
		limit = 0
		for _, c := range v {
			if c >= '0' && c <= '9' {
				limit = limit*10 + int(c-'0')
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	n, simple, images, complex, noImg, errN := 0, 0, 0, 0, 0, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		if n >= limit {
			break
		}
		n++
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			errN++
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			errN++
			continue
		}
		pagesDict, _ := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
		pages := collectTestPages(pdf, pagesDict)
		if len(pages) == 0 {
			errN++
			continue
		}
		st, err := AnalyzePage(pdf, pages[0])
		if err != nil {
			errN++
			continue
		}
		switch {
		case st.Images == 0:
			noImg++
		case st.SimpleFullImage():
			simple++
		case st.Images == 1:
			images++
		default:
			complex++
		}
	}
	t.Logf("Analyze: %d pages, single full-page image fast path %d, single image but not simple page %d, multi-image/mixed %d, no image %d, errors %d",
		n, simple, images, complex, noImg, errN)
}

// TestRenderOne is a single-file debugging entry: OWL_RENDER_FILE specifies
// the PDF, OWL_RENDER_OUT the PNG output path (optional), OWL_RENDER_DPI the
// resolution.
func TestRenderOne(t *testing.T) {
	path := os.Getenv("OWL_RENDER_FILE")
	if path == "" {
		t.Skip("set OWL_RENDER_FILE to enable single-file render debug")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	pagesDict, _ := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("no pages")
	}
	dpi := 72.0
	if v := os.Getenv("OWL_RENDER_DPI"); v != "" {
		dpi = 0
		for _, c := range v {
			if c >= '0' && c <= '9' {
				dpi = dpi*10 + float64(c-'0')
			}
		}
	}
	pg, err := RenderPage(pdf, pages[0], Options{DPI: dpi, Context: t.Context()})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	dark := 0
	for i := 0; i < len(pg.Image.Pix); i += 4 {
		if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
			dark++
		}
	}
	t.Logf("page %dx%d non-white pixels %d warnings %v", pg.Width, pg.Height, dark, pg.Warnings)
	if out := os.Getenv("OWL_RENDER_OUT"); out != "" {
		if err := writePNG(out, pg.Image); err != nil {
			t.Fatalf("write PNG: %v", err)
		}
		t.Logf("wrote %s", out)
	}
}

// TestRenderCorpusFullPage renders all pages of the corpus (enabled with
// OWL_CORPUS_FULLPAGE=1): renders every page of 1127 files, counting success
// rate, blank pages and warning distribution -- the full-page verification
// baseline for the public rendering API (owl.RenderPNG).
func TestRenderCorpusFullPage(t *testing.T) {
	if os.Getenv("OWL_CORPUS_FULLPAGE") == "" {
		t.Skip("set OWL_CORPUS_FULLPAGE=1 to enable full-page corpus render")
	}
	dir := os.Getenv("OWL_PDF_CORPUS")
	if dir == "" {
		dir = "/tmp/pdf-corpus"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read corpus dir: %v", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	var filesOk, pages, failed, blank int
	var failNames, blankNames []string
	warnCount := map[string]int{}
	start := time.Now()
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			continue
		}
		root := pdf.Root()
		if root == nil {
			continue
		}
		pagesDict, okp := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
		if !okp {
			continue
		}
		pgs := collectTestPages(pdf, pagesDict)
		if len(pgs) == 0 {
			continue
		}
		filesOk++
		fileFailed := false
		for _, pd := range pgs {
			pg, err := RenderPage(pdf, pd, Options{DPI: 72, Context: t.Context()})
			if err != nil {
				failed++
				fileFailed = true
				if len(failNames) < 30 {
					failNames = append(failNames, filepath.Base(path)+": "+err.Error())
				}
				continue
			}
			pages++
			nonWhite := 0
			for i := 0; i+3 < len(pg.Image.Pix); i += 4 {
				if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
					nonWhite++
				}
			}
			if nonWhite == 0 {
				blank++
				if len(blankNames) < 100 {
					blankNames = append(blankNames, filepath.Base(path))
				}
			}
			for k, v := range pg.Warnings {
				warnCount[k] += v
			}
		}
		if fileFailed {
			t.Logf("page render failed: %s", filepath.Base(path))
		}
	}
	t.Logf("full-page render: files %d/%d pages %d failed %d blank %d elapsed %s",
		filesOk, len(files), pages, failed, blank, time.Since(start))
	t.Logf("warning distribution: %v", warnCount)
	if len(failNames) > 0 {
		t.Logf("failed samples: %v", failNames)
	}
	if len(blankNames) > 0 {
		t.Logf("blank samples (up to 100): %v", blankNames)
	}
}
