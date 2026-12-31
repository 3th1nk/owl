package ooxml

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// buildZip builds a zip byte stream.
func buildZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

const testRels = `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
	<Relationship Id="rWb" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
	<Relationship Id="rCore" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>
	<Relationship Id="rLink" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/" TargetMode="External"/>
</Relationships>`

func testPackage(t *testing.T) *Package {
	t.Helper()
	p, err := Open(buildZip(t, map[string]string{
		"_rels/.rels":                testRels,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/></Types>`,
		"xl/workbook.xml":            "<workbook/>",
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rSs" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="../xl/sharedStrings.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   "<worksheet/>",
		"xl/sharedStrings.xml":       "<sst/>",
	}), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return p
}

func TestPackageOpenAndPart(t *testing.T) {
	p := testPackage(t)
	if !p.Has("xl/WORKBOOK.xml") { // case-insensitive
		t.Error("part names should be case-insensitive")
	}
	data, err := p.Part("xl/workbook.xml")
	if err != nil || string(data) != "<workbook/>" {
		t.Errorf("Part read failed: %v %q", err, data)
	}
	if _, err := p.Part("missing.xml"); err == nil {
		t.Error("missing part should fail")
	}
}

func TestRootRels(t *testing.T) {
	p := testPackage(t)
	rel, ok := p.RootRels().First("officeDocument")
	if !ok || rel.Target != "xl/workbook.xml" || rel.External {
		t.Errorf("officeDocument rel mismatch: %+v ok=%v", rel, ok)
	}
	if rel, ok := p.RootRels().ByID("rLink"); !ok || !rel.External || rel.Target != "https://example.com/" {
		t.Errorf("external rel mismatch: %+v", rel)
	}
}

func TestRelsOfAndByKind(t *testing.T) {
	p := testPackage(t)
	rels := p.RelsOf("xl/workbook.xml")
	if s1, ok := p.ByKind(rels, "worksheet"); !ok || s1 != "xl/worksheets/sheet1.xml" {
		t.Errorf("worksheet rel resolve mismatch: %q ok=%v", s1, ok)
	}
	if ss, ok := p.ByKind(rels, "sharedStrings"); !ok || ss != "xl/sharedStrings.xml" {
		// "../xl/sharedStrings.xml" resolves relative to xl/ to xl/sharedStrings.xml.
		t.Errorf("sharedStrings rel resolve mismatch: %q ok=%v", ss, ok)
	}
}

func TestContentTypes(t *testing.T) {
	p := testPackage(t)
	if got := p.ct.Of("xl/workbook.xml"); got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml" {
		t.Errorf("Override precedence mismatch: %q", got)
	}
	if got := p.ct.Of("docProps/core.xml"); got != "application/xml" {
		t.Errorf("Default extension fallback mismatch: %q", got)
	}
	if got := p.ct.Of("missing.bin"); got != "" {
		t.Errorf("undeclared type should be empty: %q", got)
	}
}

func TestLimits(t *testing.T) {
	data := buildZip(t, map[string]string{"a.xml": "<a/>"})
	if _, err := Open(data, Limits{MaxEntries: 1, MaxPart: 1 << 20, MaxTotal: 1 << 20}); err == nil {
		t.Log("entry-count limit logic depends on actual zip entry count (1 entry here does not trigger it)")
	}
	// Single-part size limit.
	big := buildZip(t, map[string]string{"big.xml": strings_Repeat(100)})
	p2, err := Open(big, Limits{MaxEntries: 10, MaxPart: 10, MaxTotal: 1 << 20})
	if err != nil {
		t.Fatalf("Open big: %v", err)
	}
	if _, err := p2.Part("big.xml"); err == nil {
		t.Error("part exceeding MaxPart should fail")
	}
}

func TestOpenPartStreams(t *testing.T) {
	body := strings_Repeat(100)
	big := buildZip(t, map[string]string{"big.xml": body})
	p2, err := Open(big, Limits{MaxEntries: 10, MaxPart: 1000, MaxTotal: 100})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for pass := 0; pass < 2; pass++ {
		rc, err := p2.OpenPart("big.xml")
		if err != nil {
			t.Fatalf("OpenPart pass %d: %v", pass, err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || string(got) != body {
			t.Fatalf("OpenPart pass %d = %d bytes, %v; want %d bytes", pass, len(got), err, len(body))
		}
	}
	// Exceeding MaxPart reports a size-cap error from the read.
	p3, err := Open(big, Limits{MaxEntries: 10, MaxPart: 10, MaxTotal: 1 << 20})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	rc, err := p3.OpenPart("big.xml")
	if err != nil {
		t.Fatalf("OpenPart: %v", err)
	}
	_, err = io.ReadAll(rc)
	rc.Close()
	if err == nil || !errors.Is(err, ErrSizeCap) || !strings.Contains(err.Error(), "exceeds size cap") {
		t.Fatalf("over-cap OpenPart error = %v, want ErrSizeCap", err)
	}
	if _, err := p3.OpenPart("missing.xml"); err == nil || !strings.Contains(err.Error(), "part not found") {
		t.Fatalf("missing OpenPart error = %v", err)
	}
}

// strings_Repeat builds a string of length n.
func strings_Repeat(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'x'
	}
	return string(b)
}

func TestResolveTarget(t *testing.T) {
	checks := []struct {
		dir, target, want string
	}{
		{"xl", "worksheets/sheet1.xml", "xl/worksheets/sheet1.xml"},
		{"xl", "../xl/sharedStrings.xml", "xl/sharedStrings.xml"},
		{"", "/xl/a.xml", "xl/a.xml"},
		{"xl/worksheets", "../../shared/a.xml", "shared/a.xml"},
		{"xl", "a.xml#frag", "xl/a.xml"},
		{"xl", `..\media\a.png`, "media/a.png"},
	}
	for _, c := range checks {
		if got := resolveTarget(c.dir, c.target); got != c.want {
			t.Errorf("resolveTarget(%q, %q) = %q, want %q", c.dir, c.target, got, c.want)
		}
	}
}

func TestPercentDecode(t *testing.T) {
	if got := percentDecode("a%20b.png"); got != "a b.png" {
		t.Errorf("percentDecode space = %q", got)
	}
	if got := percentDecode("100%"); got != "100%" {
		t.Errorf("invalid sequence should be kept as-is: %q", got)
	}
}
