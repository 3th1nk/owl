package owl

import (
	"bytes"
	"compress/flate"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// buildEmbeddedPDF builds a one-page PDF with one embedded file (xlsx by
// default name context; payload can be any bytes).
func buildEmbeddedPDF(t *testing.T, filename string, payload []byte) []byte {
	t.Helper()
	return buildEmbeddedPDFWithSize(t, filename, payload, int64(len(payload)))
}

// buildEmbeddedPDFWithSize overrides the /Params /Size stated payload size so
// limit prechecks can be tested without allocating the declared bytes.
func buildEmbeddedPDFWithSize(t *testing.T, filename string, payload []byte, statedSize int64) []byte {
	t.Helper()
	return buildEmbeddedPDFStream(t,
		fmt.Sprintf(`<< /Type /Filespec /F (%s) /UF (%s) /EF << /F 7 0 R >> >>`, filename, filename),
		fmt.Sprintf(`/Subtype /application#2Fvnd.openxmlformats-officedocument.spreadsheetml.sheet /Length %d /Params << /Size %d >>`, len(payload), statedSize),
		payload)
}

// buildEmbeddedPDFStream builds the one-page PDF with an arbitrary file
// specification (object 6) and embedded-file stream dictionary (entries
// appended to /Type /EmbeddedFile; payload is the raw stream data).
func buildEmbeddedPDFStream(t *testing.T, fileSpec, streamDict string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles 5 0 R >> >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R >>`)
	content := "BT /F1 12 Tf 20 70 Td (Page text) Tj ET"
	writeObj(4, fmt.Sprintf(`<< /Length %d >>\nstream\n%s\nendstream`, len(content), content))
	writeObj(5, `<< /Names [(name) 6 0 R] >>`)
	writeObj(6, fileSpec)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Type /EmbeddedFile %s >>\nstream\n", streamDict)
	buf.Write(payload)
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", buf.Len())
	return buf.Bytes()
}

func TestOpenAttachmentsEML(t *testing.T) {
	xlsx, err := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	raw := buildEMLWithAttachments(t, map[string][]byte{"quotes.xlsx": xlsx})
	atts, err := OpenAttachments(t.Context(), NewSource("mail.eml", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 1 || list[0].ID != 1 || list[0].Name != "quotes.xlsx" || list[0].MIMEType != "application/octet-stream" || list[0].Size != int64(len(xlsx)) {
		t.Fatalf("list = %+v", list)
	}
	data, err := atts.Read(t.Context(), 1)
	if err != nil || !bytes.Equal(data, xlsx) {
		t.Fatalf("Read = %d bytes err=%v", len(data), err)
	}
	doc, err := atts.Parse(t.Context(), 1)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatXLSX || !strings.Contains(Text(doc), "Quarter") {
		t.Fatalf("parsed attachment format=%v text missing", doc.Format)
	}
	if _, err := atts.Read(t.Context(), 2); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("range error = %v", err)
	}
	info, err := Inspect(t.Context(), NewSource("mail.eml", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(info.Attachments) != 1 || info.Attachments[0].ID != 1 || info.Attachments[0].Name != "quotes.xlsx" || info.Attachments[0].MIMEType != "application/octet-stream" || info.Attachments[0].Size != int64(len(xlsx)) {
		t.Errorf("Inspect attachments = %+v", info.Attachments)
	}
}

func TestOpenAttachmentsMSG(t *testing.T) {
	xlsx, err := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	raw := buildMSG(t, "报价", "李四", []byte("请查收报价。"), map[string][]byte{"quotes.xlsx": xlsx})
	atts, err := OpenAttachments(t.Context(), NewSource("mail.msg", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 1 || list[0].ID != 1 || list[0].Name != "quotes.xlsx" || list[0].Size != int64(len(xlsx)) {
		t.Fatalf("list = %+v", list)
	}
	data, err := atts.Read(t.Context(), 1)
	if err != nil || !bytes.Equal(data, xlsx) {
		t.Fatalf("Read = %d bytes err=%v", len(data), err)
	}
	doc, err := atts.Parse(t.Context(), 1)
	if err != nil || doc.Format != FormatXLSX {
		t.Fatalf("Parse doc=%v err=%v", doc, err)
	}
	info, err := Inspect(t.Context(), NewSource("mail.msg", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(info.Attachments) != 1 || info.Attachments[0].ID != 1 || info.Attachments[0].Name != "quotes.xlsx" || info.Attachments[0].Size != int64(len(xlsx)) {
		t.Errorf("Inspect attachments = %+v", info.Attachments)
	}
}

func TestOpenAttachmentsPDFAndRecursion(t *testing.T) {
	xlsx, err := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	pdf := buildEmbeddedPDF(t, "quotes.xlsx", xlsx)
	atts, err := OpenAttachments(t.Context(), NewSource("embedded.pdf", bytes.NewReader(pdf)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 1 || list[0].ID != 1 || list[0].Name != "quotes.xlsx" || list[0].MIMEType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" || list[0].Size != int64(len(xlsx)) {
		t.Fatalf("list = %+v", list)
	}
	data, err := atts.Read(t.Context(), 1)
	if err != nil || !bytes.Equal(data, xlsx) {
		t.Fatalf("Read = %d bytes err=%v", len(data), err)
	}
	doc, err := atts.Parse(t.Context(), 1)
	if err != nil || doc.Format != FormatXLSX || !strings.Contains(Text(doc), "Quarter") {
		t.Fatalf("Parse doc=%v err=%v", doc, err)
	}
	info, err := Inspect(t.Context(), NewSource("embedded.pdf", bytes.NewReader(pdf)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(info.Attachments) != 1 || info.Attachments[0].ID != 1 || info.Attachments[0].Name != "quotes.xlsx" || info.Attachments[0].Size != int64(len(xlsx)) {
		t.Errorf("Inspect attachments = %+v", info.Attachments)
	}
	// Not recursive by default.
	full, err := Parse(t.Context(), NewSource("embedded.pdf", bytes.NewReader(pdf)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var grouped bool
	Walk(full, func(n *Node) bool {
		if n.Group != nil && n.Group.Kind == GroupAttachment {
			grouped = true
		}
		return true
	})
	if grouped {
		t.Error("non-recursive parse produced an attachment group")
	}
	// Opt-in recursion: attachment node + GroupAttachment with parsed xlsx.
	rec, err := Parse(t.Context(), NewSource("embedded.pdf", bytes.NewReader(pdf)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse recursion: %v", err)
	}
	var attachNode, attachGroup bool
	var groupLabel string
	Walk(rec, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["pdf.part"] == "attachment" && n.Text == "quotes.xlsx" {
			attachNode = true
		}
		if n.Group != nil && n.Group.Kind == GroupAttachment {
			attachGroup = true
			groupLabel = n.Group.Label
		}
		return true
	})
	if !attachNode || !attachGroup || groupLabel != "quotes.xlsx" {
		t.Errorf("recursion nodes: attachNode=%v attachGroup=%v label=%q", attachNode, attachGroup, groupLabel)
	}
	if txt := Text(rec); !strings.Contains(txt, "Quarter") && !strings.Contains(txt, "cell-1-1") {
		t.Errorf("recursive xlsx content missing from text")
	}
}

func TestOpenAttachmentsEncryptedPDFSample(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/encrypted-attachment.pdf")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	atts, err := OpenAttachments(t.Context(), NewSource("encrypted-attachment.pdf", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 1 || list[0].Name != "attachment.pdf" {
		t.Fatalf("list = %+v", list)
	}
	// This fixture has broken R6 password hashes and Identity default crypt
	// filters, so its /EFF StdCF stream cannot be decrypted; Read must fail
	// cleanly rather than panic or return ciphertext.
	if _, err := atts.Read(t.Context(), 1); err == nil {
		t.Fatalf("expected unreadable embedded stream to report an error")
	}
}

func TestOpenAttachmentsErrors(t *testing.T) {
	if _, err := OpenAttachments(t.Context(), NewSource("x.txt", strings.NewReader("plain text"))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported error = %v", err)
	}
	if _, err := OpenAttachments(t.Context(), nil); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v", err)
	}
}

func TestPDFAttachmentStatedSizePrecheck(t *testing.T) {
	const declared = 300 << 20
	raw := buildEmbeddedPDFWithSize(t, "huge.bin", []byte("tiny"), declared)
	atts, err := OpenAttachments(t.Context(), NewSource("huge.pdf", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 1 || list[0].Size != declared {
		t.Fatalf("list = %+v, want declared size %d", list, declared)
	}
	// The stated size is rejected before decoding the stream, and matches the
	// public sentinel.
	if _, err := atts.Read(t.Context(), 1); !errors.Is(err, errAttachmentEntryCap) || !errors.Is(err, ErrAttachmentLimit) {
		t.Fatalf("Read error = %v, want entry cap", err)
	} else if !strings.Contains(err.Error(), "exceeds size cap") {
		t.Fatalf("Read error message = %q", err)
	}
	// Recursive parsing keeps a payload-less attachment node and reports the limit.
	doc, err := Parse(t.Context(), NewSource("huge.pdf", bytes.NewReader(raw)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse recursion: %v", err)
	}
	nodes := pdfAttachmentNodes(doc)
	if len(doc.Media) != 0 || len(nodes) != 1 || nodes[0].Media != nil || nodes[0].Attrs["pdf.attachment"] != "over_budget" {
		t.Fatalf("recursive attachment nodes = %+v, media = %d; want one payload-less over_budget node", nodes, len(doc.Media))
	}
	var limitDiag bool
	for _, d := range doc.Diagnostics {
		if d.Code == "container.limit_exceeded" && strings.Contains(d.Message, "huge.bin") {
			limitDiag = true
		}
	}
	if !limitDiag {
		t.Fatalf("recursive parse missing limit diagnostic: %+v", doc.Diagnostics)
	}
}

// pdfAttachmentNodes collects the notes-layer PDF attachment nodes of doc.
func pdfAttachmentNodes(doc *Document) []*Node {
	var out []*Node
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["pdf.part"] == "attachment" {
			out = append(out, n)
		}
		return true
	})
	return out
}

// TestPDFAttachmentOverCapDecodeRejected covers a stream that expands past the
// entry cap without a stated decoded size: the decode layer (opened one byte
// above the cap) must surface it as over-cap in both paths instead of
// truncating it to exactly the cap and accepting it.
func TestPDFAttachmentOverCapDecodeRejected(t *testing.T) {
	if testing.Short() {
		t.Skip("large over-cap decode test")
	}
	var zbuf bytes.Buffer
	zw, _ := flate.NewWriter(&zbuf, flate.DefaultCompression)
	chunk := make([]byte, 8<<20)
	for written := 0; written <= attachmentEntryReadCap; written += len(chunk) {
		if _, err := zw.Write(chunk[:min(len(chunk), attachmentEntryReadCap+1-written)]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	z := zbuf.Bytes()
	src := func() *Source {
		return NewSource("bomb.pdf", bytes.NewReader(buildEmbeddedPDFStream(t,
			`<< /Type /Filespec /F (bomb.bin) /UF (bomb.bin) /EF << /F 7 0 R >> >>`,
			fmt.Sprintf("/Length %d /Filter /FlateDecode", len(z)), z)))
	}
	doc, err := Parse(t.Context(), src(), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse recursion: %v", err)
	}
	nodes := pdfAttachmentNodes(doc)
	if len(doc.Media) != 0 || len(nodes) != 1 || nodes[0].Media != nil || nodes[0].Attrs["pdf.attachment"] != "over_budget" {
		t.Fatalf("attachment nodes = %+v, media = %+v; want one payload-less over_budget node", nodes, doc.Media)
	}
	limitDiag := false
	for _, d := range doc.Diagnostics {
		if d.Code == "container.limit_exceeded" && strings.Contains(d.Message, "bomb.bin") {
			limitDiag = true
		}
	}
	if !limitDiag {
		t.Fatalf("missing limit diagnostic: %+v", doc.Diagnostics)
	}
	atts, err := OpenAttachments(t.Context(), src())
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	if _, err := atts.Read(t.Context(), 1); !errors.Is(err, ErrAttachmentLimit) {
		t.Fatalf("Read error = %v, want ErrAttachmentLimit", err)
	}
}

// TestPDFAttachmentWithoutStreamKeepsNode: a file specification without an /EF
// stream is listed by Inspect, so recursion must leave a trace of it too.
func TestPDFAttachmentWithoutStreamKeepsNode(t *testing.T) {
	raw := buildEmbeddedPDFStream(t, `<< /Type /Filespec /F (ghost.bin) /UF (ghost.bin) >>`, `/Length 4`, []byte("body"))
	doc, err := Parse(t.Context(), NewSource("ghost.pdf", bytes.NewReader(raw)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse recursion: %v", err)
	}
	nodes := pdfAttachmentNodes(doc)
	if len(doc.Media) != 0 || len(nodes) != 1 || nodes[0].Media != nil || nodes[0].Text != "ghost.bin" || nodes[0].Attrs["pdf.attachment"] != "unreadable" {
		t.Fatalf("attachment nodes = %+v, media = %+v; want one payload-less unreadable node", nodes, doc.Media)
	}
	failedDiag := false
	for _, d := range doc.Diagnostics {
		if d.Code == "container.attachment_failed" && strings.Contains(d.Message, "ghost.bin") {
			failedDiag = true
		}
	}
	if !failedDiag {
		t.Fatalf("missing attachment_failed diagnostic: %+v", doc.Diagnostics)
	}
}

func TestAttachmentBudgetModel(t *testing.T) {
	raw := buildEmbeddedPDF(t, "small.txt", []byte("12345678"))
	pdf, err := syntax.OpenWithContext(t.Context(), raw, syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("syntax.Open: %v", err)
	}
	files := pdfEmbeddedFileList(pdf)
	if len(files) != 1 {
		t.Fatalf("embedded files = %d", len(files))
	}
	f := files[0]

	// Per-entry cap rejection.
	if _, err := (&attachmentBudget{entryCap: 5, totalCap: 100}).readPDF(pdf, f); !errors.Is(err, errAttachmentEntryCap) {
		t.Fatalf("entry cap error = %v", err)
	}
	// Cumulative cap across repeated reads.
	b := &attachmentBudget{entryCap: 10, totalCap: 12}
	data, err := b.readPDF(pdf, f)
	if err != nil || string(data) != "12345678" {
		t.Fatalf("first read = %q err=%v", data, err)
	}
	if _, err := b.readPDF(pdf, f); !errors.Is(err, errAttachmentsReadCap) {
		t.Fatalf("cumulative cap error = %v", err)
	}
	// File-count cap (recursion model).
	c := &attachmentBudget{entryCap: 10, totalCap: 100, maxFiles: 1}
	if _, err := c.readPDF(pdf, f); err != nil {
		t.Fatalf("first file read: %v", err)
	}
	if _, err := c.readPDF(pdf, f); !errors.Is(err, errAttachmentCountCap) {
		t.Fatalf("file count cap error = %v", err)
	}
}
