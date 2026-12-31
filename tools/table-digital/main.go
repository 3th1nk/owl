// table-digital builds the digital-side table evaluation: DOCX ground truth
// (explicit gridSpan/vMerge markup, independent of the PDF pipeline under
// test) versus owl's digital-path extraction (ruled / borderless / struct
// tables, no OCR) on the LibreOffice-rendered PDFs.
//
// Usage:
//
//	table-digital -docx <dir> -pdf <dir> -gt <gt.json> -pred <pred.json> -report <report.txt>
//
// Outputs TEDS-shaped manifests ({"pdf", "anno_id", "html"} entries, anno_id
// = 1-based document-order table index) consumable by
// tools/omnidocbench/table_eval_teds.py, plus a report with per-document
// detection accounting (miss = GT table without a PDF counterpart, extra =
// PDF table beyond the GT count).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/3th1nk/owl"
)

type entry struct {
	PDF        string `json:"pdf"`
	AnnoID     int    `json:"anno_id"`
	HTML       string `json:"html"`
	HeaderN    int    `json:"header_rows,omitempty"` // leading header rows (any Header cell)
	Rows       int    `json:"rows,omitempty"`
	Cols       int    `json:"cols,omitempty"`
	LayoutLike bool   `json:"layout_like,omitempty"` // single-cell/empty/single-content-column table box
}

func main() {
	docxDir := flag.String("docx", "", "docx corpus dir (ground truth)")
	pdfDir := flag.String("pdf", "", "rendered PDF dir (predictions)")
	gtOut := flag.String("gt", "", "ground-truth manifest JSON out")
	predOut := flag.String("pred", "", "prediction manifest JSON out")
	report := flag.String("report", "", "detection report out (default stderr)")
	flag.Parse()
	if *docxDir == "" || *pdfDir == "" || *gtOut == "" || *predOut == "" {
		flag.Usage()
		os.Exit(2)
	}

	docxFiles := filesWithExt(*docxDir, ".docx")
	var gtEntries, predEntries []entry
	var reportLines []string
	gtTotal, predTotal, matched, missDocs, extraDocs := 0, 0, 0, 0, 0

	for _, docx := range docxFiles {
		stem := strings.TrimSuffix(filepath.Base(docx), ".docx")
		pdf := filepath.Join(*pdfDir, stem+".pdf")
		if _, err := os.Stat(pdf); err != nil {
			continue // no rendered PDF for this docx
		}
		gtTables, err := docTables(docx)
		if err != nil {
			reportLines = append(reportLines, fmt.Sprintf("GT ERROR %s: %v", stem, err))
			continue
		}
		predTables, err := docTables(pdf)
		if err != nil {
			reportLines = append(reportLines, fmt.Sprintf("PRED ERROR %s: %v", stem, err))
			continue
		}
		gtTotal += len(gtTables)
		predTotal += len(predTables)
		n := min(len(gtTables), len(predTables))
		matched += n
		if len(predTables) < len(gtTables) {
			missDocs++
			reportLines = append(reportLines, fmt.Sprintf("MISS %s: %d of %d GT tables not extracted", stem, len(gtTables)-len(predTables), len(gtTables)))
		}
		if len(predTables) > len(gtTables) {
			extraDocs++
			reportLines = append(reportLines, fmt.Sprintf("EXTRA %s: %d PDF tables beyond %d GT tables", stem, len(predTables)-len(gtTables), len(gtTables)))
		}
		// Full lists on both sides: the python aligner handles count
		// mismatches (detection misses and layout-table extras).
		for i, t := range gtTables {
			gtEntries = append(gtEntries, entry{PDF: stem + ".pdf", AnnoID: i + 1, HTML: t.html, HeaderN: t.headerRows, Rows: t.rows, Cols: t.cols, LayoutLike: t.layoutLike})
		}
		for i, t := range predTables {
			predEntries = append(predEntries, entry{PDF: stem + ".pdf", AnnoID: i + 1, HTML: t.html, HeaderN: t.headerRows, Rows: t.rows, Cols: t.cols, LayoutLike: t.layoutLike})
		}
	}

	writeJSON(*gtOut, gtEntries)
	writeJSON(*predOut, predEntries)
	summary := fmt.Sprintf("docs with GT tables matched by render: see per-line accounting\ndocx tables=%d pdf tables=%d aligned pairs=%d docs-with-miss=%d docs-with-extra=%d",
		gtTotal, predTotal, matched, missDocs, extraDocs)
	if *report != "" {
		os.WriteFile(*report, []byte(summary+"\n"+strings.Join(reportLines, "\n")+"\n"), 0o644)
	}
	fmt.Println(summary)
}

// docTable is one extracted table: TEDS html plus header and layout-box accounting.
type docTable struct {
	html       string
	headerRows int
	rows, cols int
	layoutLike bool
}

// docTables parses a document and returns its body-layer tables in document
// order as TEDS-shaped HTML.
func docTables(path string) ([]docTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	doc, err := owl.Parse(context.Background(), owl.NewSource(path, f))
	if err != nil {
		return nil, err
	}
	var out []docTable
	seen := map[owl.NodeID]bool{}
	var walk func(id owl.NodeID)
	walk = func(id owl.NodeID) {
		n := doc.Node(id)
		if n == nil {
			return
		}
		switch n.Layer {
		case owl.LayerFurniture, owl.LayerBackground, owl.LayerInvisible, owl.LayerNotes:
			return
		}
		if n.Type == owl.LabelTable && n.Table != nil && !seen[id] {
			seen[id] = true
			out = append(out, docTable{html: tableHTMLTeds(n.Table), headerRows: leadingHeaderRows(n.Table), rows: n.Table.Rows, cols: n.Table.Cols, layoutLike: tableLooksLayoutLike(n.Table)})
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(doc.Root)
	return out, nil
}

// tableHTMLTeds renders the grid as flat HTML with holder-cell spans
// (placeholder cells skipped), the owl-table prediction convention.
func tableHTMLTeds(td *owl.TableData) string {
	var b strings.Builder
	b.WriteString("<table>\n")
	occupied := map[[2]int]bool{}
	for r, row := range td.Cells {
		b.WriteString("<tr>")
		for c, cell := range row {
			if occupied[[2]int{r, c}] {
				continue
			}
			rs, cs := cell.RowSpan, cell.ColSpan
			if rs < 1 {
				rs = 1
			}
			if cs < 1 {
				cs = 1
			}
			for dr := 0; dr < rs && r+dr < len(td.Cells); dr++ {
				for dc := 0; dc < cs && c+dc < len(row); dc++ {
					occupied[[2]int{r + dr, c + dc}] = true
				}
			}
			tag := "td" // header accounting rides the header_rows field; TEDS normalization maps th to td anyway
			attrs := ""
			if rs > 1 {
				attrs += fmt.Sprintf(` rowspan="%d"`, rs)
			}
			if cs > 1 {
				attrs += fmt.Sprintf(` colspan="%d"`, cs)
			}
			b.WriteString("<" + tag + attrs + ">" + escapeHTMLTeds(cell.Text) + "</" + tag + ">")
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</table>")
	return b.String()
}

func escapeHTMLTeds(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(strings.ReplaceAll(s, "\n", "<br/>"))
}

// leadingHeaderRows counts leading rows that carry any Header cell.
func leadingHeaderRows(td *owl.TableData) int {
	n := 0
	for _, row := range td.Cells {
		any := false
		for _, c := range row {
			if c.Header {
				any = true
				break
			}
		}
		if !any {
			break
		}
		n++
	}
	return n
}

// tableLooksLayoutLike flags layout-box tables for reporting: a single-row
// single-cell box, or a multi-column grid where every row has at most one
// non-empty cell (spacer-column layout structures). Content-table metrics
// exclude these; the raw metrics keep them in the denominator.
func tableLooksLayoutLike(td *owl.TableData) bool {
	if td == nil || td.Rows == 0 || len(td.Cells) == 0 {
		return true
	}
	if td.Rows == 1 && td.Cols <= 1 {
		return true
	}
	multiCol := false
	for _, row := range td.Cells {
		if len(row) >= 2 {
			multiCol = true
		}
		n := 0
		for _, c := range row {
			if strings.TrimSpace(c.Text) != "" {
				n++
			}
		}
		if n > 1 {
			return false
		}
	}
	return multiCol
}

func filesWithExt(dir, ext string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ext) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func writeJSON(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal %s: %v\n", path, err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", path, err)
		os.Exit(1)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
