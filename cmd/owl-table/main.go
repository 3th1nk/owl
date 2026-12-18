// owl-table generates predictions for OmniDocBench table TEDS evaluation (also
// useful for debugging table recognition): reads a manifest JSON (produced by
// tools/omnidocbench/table_eval_prepare.py), crops each GT table region, OCRs
// text lines and recognizes table structure, and outputs predicted HTML JSON.
//
// Usage: go run ./cmd/owl-table -list manifest.json -pages page-images-dir -out predictions.json [-limit N]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/ocr"
)

type item struct {
	PDF    string          `json:"pdf"`
	AnnoID json.RawMessage `json:"anno_id"`
	Poly   []float64       `json:"poly"`
	AnnoW  int             `json:"anno_w"`
	AnnoH  int             `json:"anno_h"`
	HTML   string          `json:"html"`
}

type outItem struct {
	// PDF is the page PDF base name; anno_id is per-page and not unique across
	// pages, so pairing and resume dedup always use the (PDF, AnnoID) composite key.
	PDF    string          `json:"pdf"`
	AnnoID json.RawMessage `json:"anno_id"`
	HTML   string          `json:"html"`
	Rows   int             `json:"rows"`
	Cols   int             `json:"cols"`
	Cells  int             `json:"cells"`
	Error  string          `json:"error,omitempty"`
}

func main() {
	listPath := flag.String("list", "", "manifest JSON")
	pagesDir := flag.String("pages", "", "page images directory")
	outPath := flag.String("out", "", "output JSON")
	limit := flag.Int("limit", 0, "only run the first N entries (debugging)")
	jsonlPath := flag.String("jsonl", "", "JSONL sink for per-entry results (resumable, shows progress)")
	threads := flag.Int("threads", 0, "inference threads")
	flag.Parse()
	if *listPath == "" || *pagesDir == "" || *outPath == "" {
		fmt.Fprintln(os.Stderr, "owl-table: -list/-pages/-out are required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*listPath)
	must(err)
	var items []item
	must(json.Unmarshal(raw, &items))
	if *limit > 0 && *limit < len(items) {
		items = items[:*limit]
	}

	doneIDs := map[string]bool{}
	if *jsonlPath != "" {
		if raw, err := os.ReadFile(*jsonlPath); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if line == "" {
					continue
				}
				var o outItem
				if json.Unmarshal([]byte(line), &o) == nil && o.AnnoID != nil && o.PDF != "" {
					doneIDs[o.PDF+"|"+string(o.AnnoID)] = true
				}
			}
		}
		fmt.Fprintf(os.Stderr, "owl-table: %d entries already done, resuming the rest\n", len(doneIDs))
	}
	var jlMu sync.Mutex
	var jl *os.File
	if *jsonlPath != "" {
		var err error
		jl, err = os.OpenFile(*jsonlPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		must(err)
		defer jl.Close()
	}

	// Resumable runs: skip entries already done in the jsonl (composite key =
	// output PDF base name|anno_id, same key source as when writing). Previously
	// doneIDs only scaled the progress count without actually skipping, so a
	// resumed run recomputed finished entries and finished early -- always hit
	// in long batches.
	if len(doneIDs) > 0 {
		todo := make([]item, 0, len(items))
		for _, it := range items {
			k := filepath.Base(strings.TrimSuffix(it.PDF, ".pdf")) + "|" + string(it.AnnoID)
			if doneIDs[k] {
				continue
			}
			todo = append(todo, it)
		}
		fmt.Fprintf(os.Stderr, "owl-table: %d pending (%d done skipped)\n", len(todo), len(items)-len(todo))
		items = todo
	}

	opts := []ocr.Option{}
	if *threads > 0 {
		opts = append(opts, ocr.WithThreads(*threads))
	}
	eng, err := ocr.New(opts...)
	must(err)
	defer eng.Close()

	workers := runtime.NumCPU() / 2
	if workers < 1 {
		workers = 1
	}
	type result struct {
		idx int
		out outItem
	}
	results := make([]outItem, len(items))
	jobs := make(chan int)
	done := make(chan result, workers)
	for w := 0; w < workers; w++ {
		go func() {
			for i := range jobs {
				results[i] = runOne(eng, *pagesDir, items[i])
				if jl != nil {
					data, _ := json.Marshal(results[i])
					jlMu.Lock()
					jl.Write(data)
					jl.Write([]byte("\n"))
					jlMu.Unlock()
				}
				done <- result{i, results[i]}
			}
		}()
	}
	go func() {
		for i := range items {
			jobs <- i
		}
		close(jobs)
	}()
	total := len(items) // items are already filtered by doneIDs (see resume section)
	for c := 0; c < total; c++ {
		<-done
		if c%10 == 0 || c == total-1 {
			fmt.Fprintf(os.Stderr, "progress %d/%d %s\n", c+1, total, time.Now().Format("15:04:05"))
		}
	}
	if *jsonlPath != "" {
		// JSONL is the source of truth for all results (including resume history); rebuild the full JSON
		raw, err := os.ReadFile(*jsonlPath)
		must(err)
		seen := map[string]int{}
		var all []outItem
		for _, line := range strings.Split(string(raw), "\n") {
			if line == "" {
				continue
			}
			var o outItem
			if json.Unmarshal([]byte(line), &o) == nil && o.PDF != "" {
				k := o.PDF + "|" + string(o.AnnoID)
				if idx, ok := seen[k]; ok {
					all[idx] = o // reruns of the same key take the last entry
				} else {
					seen[k] = len(all)
					all = append(all, o)
				}
			}
		}
		data, err := json.MarshalIndent(all, "", " ")
		must(err)
		must(os.WriteFile(*outPath, data, 0644))
		fmt.Printf("wrote %d entries -> %s\n", len(all), *outPath)
		return
	}
	out := make([]outItem, len(results))
	for i := range results {
		out[i] = results[i]
	}
	data, err := json.MarshalIndent(out, "", " ")
	must(err)
	must(os.WriteFile(*outPath, data, 0644))
	fmt.Printf("wrote %d entries -> %s\n", len(out), *outPath)
}

func runOne(eng *ocr.Engine, pagesDir string, it item) outItem {
	oi := outItem{PDF: filepath.Base(strings.TrimSuffix(it.PDF, ".pdf")), AnnoID: it.AnnoID}
	defer func() {
		if r := recover(); r != nil {
			oi.Error = fmt.Sprintf("panic: %v", r)
		}
	}()
	base := filepath.Base(strings.TrimSuffix(it.PDF, ".pdf"))
	pngPath := filepath.Join(pagesDir, base+".png")
	raw, err := os.ReadFile(pngPath)
	if err != nil {
		oi.Error = "read page image: " + err.Error()
		return oi
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		oi.Error = "decode: " + err.Error()
		return oi
	}
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	// Annotation coordinates -> page image pixels (scale = image size / annotation size)
	sx := float64(iw) / float64(it.AnnoW)
	sy := float64(ih) / float64(it.AnnoH)
	if it.AnnoW <= 0 || it.AnnoH <= 0 {
		oi.Error = "invalid ground-truth dimensions"
		return oi
	}
	x0 := int(it.Poly[0]*sx) - 4
	y0 := int(it.Poly[1]*sy) - 4
	x1 := int(it.Poly[4]*sx) + 4
	y1 := int(it.Poly[5]*sy) + 4
	x0, y0 = maxInt(x0, b.Min.X), maxInt(y0, b.Min.Y)
	x1, y1 = minInt(x1, b.Max.X), minInt(y1, b.Max.Y)
	if x1-x0 < 8 || y1-y0 < 8 {
		oi.Error = "crop region too small"
		return oi
	}
	rect := image.Rect(x0, y0, x1, y1)
	crop := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(crop, crop.Bounds(), img, rect.Min, draw.Src)

	crgb := make([]uint8, 0, rect.Dx()*rect.Dy()*3)
	for yy := 0; yy < rect.Dy(); yy++ {
		for xx := 0; xx < rect.Dx(); xx++ {
			r, g, bl, _ := crop.At(xx, yy).RGBA()
			crgb = append(crgb, uint8(r>>8), uint8(g>>8), uint8(bl>>8))
		}
	}
	tim := &imops.Image{W: rect.Dx(), H: rect.Dy(), RGB: crgb}

	lines, err := eng.Recognize(tim.W, tim.H, tim.RGB)
	if err != nil {
		oi.Error = "OCR: " + err.Error()
		return oi
	}
	// Use the shared entry point (includes orientation normalization, same as
	// the production path -- rotated tables were previously systematically
	// underestimated in the single-variable measurement for lack of this step)
	res, err := eng.RecognizeTableCrop(tim.W, tim.H, tim.RGB, lines)
	if err != nil {
		oi.Error = "table: " + err.Error()
		return oi
	}
	oi.HTML = buildHTML(res)
	oi.Rows, oi.Cols, oi.Cells = res.Rows, res.Cols, len(res.Cells)
	return oi
}

// buildHTML rebuilds flat HTML from the logical grid (holder cells carry spans,
// placeholder cells are skipped), matching OmniDocBench GT shape (<table><tr><td>
// flat). Cells is a 1-D list; first place them into a 2-D grid by (Row, Col),
// then emit row by row.
func buildHTML(res *ocr.TableResult) string {
	grid := make([][]ocr.TableCell, res.Rows)
	for r := range grid {
		grid[r] = make([]ocr.TableCell, res.Cols)
	}
	for _, c := range res.Cells {
		if c.Row >= 0 && c.Row < res.Rows && c.Col >= 0 && c.Col < res.Cols {
			grid[c.Row][c.Col] = c
		}
	}
	var sb strings.Builder
	sb.WriteString("<table>")
	for r := 0; r < res.Rows; r++ {
		sb.WriteString("<tr>")
		for c := 0; c < res.Cols; c++ {
			cell := grid[r][c]
			if cell.RowSpan < 1 || cell.ColSpan < 1 {
				continue // placeholder cell
			}
			sb.WriteString("<td")
			if cell.RowSpan > 1 {
				fmt.Fprintf(&sb, ` rowspan="%d"`, cell.RowSpan)
			}
			if cell.ColSpan > 1 {
				fmt.Fprintf(&sb, ` colspan="%d"`, cell.ColSpan)
			}
			sb.WriteString(">")
			// After escaping, render in-cell newlines as <br/> (GT tables represent in-cell newlines as br nodes)
			sb.WriteString(strings.ReplaceAll(htmlEscape(cell.Text), "\n", "<br/>"))
			sb.WriteString("</td>")
		}
		sb.WriteString("</tr>")
	}
	sb.WriteString("</table>")
	return sb.String()
}

func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return strings.TrimSpace(s)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
