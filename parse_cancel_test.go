package owl

// Context-cancellation responsiveness on the two paths the milestone-B Linux
// baseline caught: the XML XLSX reader ignored cancellation entirely (a 1M-row
// sheet ran to completion and returned success), and the DOCX reader only
// checked context after the full XML tree build (17.6 s latency on a 2 s
// cancel). Both tests compare a cancelled run against the full-parse
// duration, so the assertions hold at any machine speed.

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// buildWideXLSX assembles a single-sheet XLSX with rows rows of five cells
// (the same shape tools/perf-bench generates).
func buildWideXLSX(t *testing.T, rows int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	part := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	part("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`)
	part("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	part("xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	part("xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)
	sw, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatalf("zip create sheet: %v", err)
	}
	sw.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`))
	var sb strings.Builder
	for i := 1; i <= rows; i++ {
		fmt.Fprintf(&sb, `<row r="%d"><c r="A%d" t="inlineStr"><is><t>row-%d</t></is></c><c r="B%d"><v>%d</v></c><c r="C%d"><v>%d</v></c><c r="D%d"><v>%d</v></c><c r="E%d"><v>%d</v></c></row>`,
			i, i, i, i, i*2, i, i*3, i, i*4, i, i)
		if sb.Len() > 1<<20 {
			sw.Write([]byte(sb.String()))
			sb.Reset()
		}
	}
	sw.Write([]byte(sb.String()))
	sw.Write([]byte(`</sheetData></worksheet>`))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// buildWideDOCX assembles a minimal DOCX with paras body paragraphs.
func buildWideDOCX(t *testing.T, paras int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	part := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	part("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`)
	part("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)
	dw, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("zip create document: %v", err)
	}
	dw.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`))
	var sb strings.Builder
	for i := 0; i < paras; i++ {
		sb.WriteString(`<w:p><w:r><w:t>benchmark resource baseline measurement paragraph body text</w:t></w:r></w:p>`)
		if sb.Len() > 1<<20 {
			dw.Write([]byte(sb.String()))
			sb.Reset()
		}
	}
	dw.Write([]byte(sb.String()))
	dw.Write([]byte(`</w:body></w:document>`))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// assertCancelResponsive: a cancel timer at a quarter of the full-parse
// duration must abort with context.Canceled and return well before the
// uncancelled parse would have finished.
func assertCancelResponsive(t *testing.T, name string, data []byte) {
	t.Helper()
	t0 := time.Now()
	if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data))); err != nil {
		t.Fatalf("full parse: %v", err)
	}
	full := time.Since(t0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(full/4, cancel)
	t1 := time.Now()
	_, err := Parse(ctx, NewSource(name, bytes.NewReader(data)))
	timer.Stop()
	elapsed := time.Since(t1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled parse completed successfully (latency %v of full %v); cancellation not observed", elapsed, full)
	}
	if elapsed > full/2 {
		t.Errorf("cancel returned after %v (full parse %v); checkpoints too coarse", elapsed, full)
	}
}

func TestParseXLSXCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	assertCancelResponsive(t, "wide.xlsx", buildWideXLSX(t, 200000))
}

func TestParseDOCXCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	assertCancelResponsive(t, "wide.docx", buildWideDOCX(t, 150000))
}

// buildWideODT assembles a minimal OpenDocument text with paras paragraphs.
func buildWideODT(t *testing.T, paras int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mt, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		t.Fatalf("zip mimetype: %v", err)
	}
	mt.Write([]byte("application/vnd.oasis.opendocument.text"))
	cw, err := zw.Create("content.xml")
	if err != nil {
		t.Fatalf("zip content: %v", err)
	}
	cw.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text>`))
	var sb strings.Builder
	for i := 0; i < paras; i++ {
		fmt.Fprintf(&sb, `<text:p>baseline measurement paragraph %d document parsing resource extraction</text:p>`, i)
		if sb.Len() > 1<<20 {
			cw.Write([]byte(sb.String()))
			sb.Reset()
		}
	}
	cw.Write([]byte(sb.String()))
	cw.Write([]byte(`</office:text></office:body></office:document-content>`))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// buildWideODS assembles a minimal OpenDocument spreadsheet with rows rows of
// five cells.
func buildWideODS(t *testing.T, rows int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mt, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		t.Fatalf("zip mimetype: %v", err)
	}
	mt.Write([]byte("application/vnd.oasis.opendocument.spreadsheet"))
	cw, err := zw.Create("content.xml")
	if err != nil {
		t.Fatalf("zip content: %v", err)
	}
	cw.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:spreadsheet><table:table table:name="Data">`))
	var sb strings.Builder
	for i := 0; i < rows; i++ {
		fmt.Fprintf(&sb, `<table:table-row><table:table-cell office:value-type="string"><text:p>row-%d</text:p></table:table-cell>`, i)
		for c := 0; c < 4; c++ {
			fmt.Fprintf(&sb, `<table:table-cell office:value-type="float" office:value="%d"><text:p>%d</text:p></table:table-cell>`, i*(c+2), i*(c+2))
		}
		sb.WriteString(`</table:table-row>`)
		if sb.Len() > 1<<20 {
			cw.Write([]byte(sb.String()))
			sb.Reset()
		}
	}
	cw.Write([]byte(sb.String()))
	cw.Write([]byte(`</table:table></office:spreadsheet></office:body></office:document-content>`))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseODTCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	assertCancelResponsive(t, "wide.odt", buildWideODT(t, 200000))
}

func TestParseODSCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	assertCancelResponsive(t, "wide.ods", buildWideODS(t, 100000))
}

// buildWideHTML assembles an HTML document with paras <p> blocks.
func buildWideHTML(t *testing.T, paras int) []byte {
	t.Helper()
	var sb strings.Builder
	sb.WriteString("<html><head><title>wide</title></head><body>")
	for i := 0; i < paras; i++ {
		fmt.Fprintf(&sb, "<p>baseline measurement paragraph %d document parsing resource extraction</p>", i)
	}
	sb.WriteString("</body></html>")
	return []byte(sb.String())
}

func TestParseHTMLCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	// The reader wrapper polls ctx at read granularity, so the full ratio
	// assertion holds.
	assertCancelResponsive(t, "wide.html", buildWideHTML(t, 200000))
}

// buildWideMD assembles a Markdown document with paras shallow paragraphs
// (parse-heavy projection dominates over the goldmark pass).
func buildWideMD(paras int) []byte {
	var sb strings.Builder
	sb.WriteString("# wide document\n\n")
	for i := 0; i < paras; i++ {
		fmt.Fprintf(&sb, "baseline measurement paragraph %d document parsing resource extraction\n\n", i)
	}
	return []byte(sb.String())
}

// heapAlloced returns the heap bytes allocated while f runs: a contention-proof
// measure of how much work f did.
func heapAlloced(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestParseMDCancelResponsive: the goldmark AST pass is a single uninterruptible
// call that holds ~70% of a shallow-paragraph parse (~57% of its allocations),
// so a wall-clock bound sits within ~10% of a regression that ignores
// cancellation and flakes under CPU contention. Progress is measured as heap
// allocated instead, which does not depend on load: the context is cancelled
// once the parse has allocated a given share of a full parse's bytes, and the
// cancelled parse must stop allocating soon after. A cancel inside the goldmark
// pass is observed at the first check after it; one inside the projection at
// the next block.
func TestParseMDCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	data := buildWideMD(200000)
	parse := func(ctx context.Context) error {
		_, err := Parse(ctx, NewSource("wide.md", bytes.NewReader(data)))
		return err
	}
	if err := parse(t.Context()); err != nil { // warm-up
		t.Fatalf("full parse: %v", err)
	}
	full := heapAlloced(func() {
		if err := parse(t.Context()); err != nil {
			t.Fatalf("full parse: %v", err)
		}
	})

	for _, tc := range []struct {
		name      string
		share     float64 // cancel once this share of a full parse's bytes is allocated
		workBound float64 // the cancelled parse may allocate at most this share
	}{
		{"cancelled inside the goldmark pass", 0.25, 0.7},
		{"cancelled inside the projection", 0.65, 0.85},
	} {
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		goal := before.TotalAlloc + uint64(float64(full)*tc.share)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				if ms.TotalAlloc >= goal {
					cancel()
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		err := parse(ctx)
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		cancel()
		close(done)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", tc.name, err)
			continue
		}
		if work := float64(after.TotalAlloc-before.TotalAlloc) / float64(full); work > tc.workBound {
			t.Errorf("%s: cancelled parse allocated %.2f of a full parse, want at most %.2f", tc.name, work, tc.workBound)
		}
	}
}

// wideTARBZ2 returns the committed bzip2 tar whose single entry is a 64 MiB
// periodic pattern (the stdlib has no bzip2 writer; built once with
// `python3 -c "import sys; sys.stdout.buffer.write(b'abcdefgh' * (8 << 20))" >
// pattern.bin && touch -t 202001010000 pattern.bin && tar --format=ustar -cf
// cyc.tar pattern.bin && bzip2 -9 cyc.tar`). The pattern compresses to a few
// KB, so the fixture is tiny, while every decompression pass is CPU-bound
// (an inverse BWT per 900 KB block, hundreds of milliseconds in total).
func wideTARBZ2(t *testing.T) []byte {
	t.Helper()
	data, err := osReadFile("testdata/tar/sample-cyclic.tar.bz2")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestParseTARCancelResponsive: a compressed tar is indexed (one decompression
// pass) and then walked (a second pass); both poll ctx and a cancel at a
// quarter of the full parse must return well before half of it.
func TestParseTARCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	assertCancelResponsive(t, "wide.tar.bz2", wideTARBZ2(t))
}

// TestInspectTARCancelResponsive: the Inspect listing of a compressed tar is
// one decompression pass and must observe cancellation like the parse walk.
func TestInspectTARCancelResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("large-fixture cancellation test")
	}
	data := wideTARBZ2(t)
	src := func() *Source { return NewSource("wide.tar.bz2", bytes.NewReader(data)) }
	t0 := time.Now()
	if _, err := Inspect(t.Context(), src()); err != nil {
		t.Fatalf("full inspect: %v", err)
	}
	full := time.Since(t0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(full/4, cancel)
	t1 := time.Now()
	_, err := Inspect(ctx, src())
	timer.Stop()
	elapsed := time.Since(t1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspect completed successfully (latency %v of full %v); cancellation not observed", elapsed, full)
	}
	if elapsed > full/2 {
		t.Errorf("cancel returned after %v (full inspect %v); checkpoints too coarse", elapsed, full)
	}
}
