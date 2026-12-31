package owl

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTwoPageOFD(t *testing.T) []byte {
	t.Helper()
	const ns = `xmlns:ofd="http://www.ofdspec.org/2016"`
	entries := map[string]string{
		"OFD.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD ` + ns + ` Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Document ` + ns + `><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages>` +
			`<ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/><ofd:Page ID="2" BaseLoc="Pages/Page_1/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page ` + ns + `><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 100 5"><ofd:TextCode X="0" Y="4">First Page</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
		"Doc_0/Pages/Page_1/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page ` + ns + `><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 100 5"><ofd:TextCode X="0" Y="4">Second Page</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func buildImageOFD(t *testing.T) []byte {
	t.Helper()
	png := testPNG(t)
	entries := map[string][]byte{
		"OFD.xml":                        []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`),
		"Doc_0/Document.xml":             []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PublicRes>PublicRes.xml</ofd:PublicRes><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`),
		"Doc_0/PublicRes.xml":            []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:MultiMedia ID="7" Type="Image" Format="PNG"><ofd:MediaFile>img.png</ofd:MediaFile></ofd:MultiMedia></ofd:Res>`),
		"Doc_0/Res/img.png":              png,
		"Doc_0/Pages/Page_0/Content.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 40 5"><ofd:TextCode X="0" Y="4">Page Text</ofd:TextCode></ofd:TextObject><ofd:ImageObject ID="3" Boundary="20 30 40 20" ResourceID="7"/></ofd:Layer></ofd:Content></ofd:Page>`),
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write(body)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func collectStreamOFD(t *testing.T, name string, raw []byte, opts ...Option) []OFDPage {
	t.Helper()
	var pages []OFDPage
	err := StreamOFD(t.Context(), NewSource(name, bytes.NewReader(raw)), func(p OFDPage) error {
		pages = append(pages, p)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamOFD(%s): %v", name, err)
	}
	return pages
}

func compareOFDStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	pages := collectStreamOFD(t, name, raw, opts...)
	if len(pages) != len(full.Pages) {
		t.Fatalf("%s: stream pages = %d, parse pages = %d", name, len(pages), len(full.Pages))
	}
	groups := map[int][]NodeID{}
	for _, id := range full.Node(full.Root).Children {
		page := nodePageOf(full, full.Node(id))
		groups[page] = append(groups[page], id)
	}
	for i, pg := range pages {
		doc := pg.Document
		if doc == nil {
			t.Fatalf("%s page %d: nil document", name, i+1)
		}
		if pg.Number != i+1 {
			t.Errorf("%s page %d: Number = %d", name, i+1, pg.Number)
		}
		if len(doc.Pages) != 1 || doc.Pages[0] != full.Pages[i] || pg.Width != full.Pages[i].Width || pg.Height != full.Pages[i].Height {
			t.Errorf("%s page %d: page facts stream=%+v wrapper=%vx%v parse=%+v", name, i+1, doc.Pages, pg.Width, pg.Height, full.Pages[i])
		}
		if doc.Format != FormatOFD || doc.Schema != SchemaVersion {
			t.Errorf("%s page %d: format=%v schema=%d", name, i+1, doc.Format, doc.Schema)
		}
		want := groups[pg.Number]
		got := doc.Node(doc.Root).Children
		if len(got) != len(want) {
			t.Fatalf("%s page %d: root children stream=%d parse=%d", name, pg.Number, len(got), len(want))
		}
		for j := range got {
			comparePDFNode(t, name, pg.Number, full, doc, full.Node(want[j]), doc.Node(got[j]))
		}
	}
}

func TestStreamOFDMatchesParse(t *testing.T) {
	cases := []struct {
		name string
		raw  func(*testing.T) []byte
		opts []Option
	}{
		{"test.ofd", buildTestOFD, nil},
		{"two-page.ofd", buildTwoPageOFD, nil},
		{"image.ofd", buildImageOFD, []Option{WithResourceStore(&mapStore{})}},
		{"table.ofd", func(t *testing.T) []byte {
			page := `
 <ofd:TextObject ID="2" Boundary="10 10 190 8"><ofd:TextCode X="0" Y="6">Report</ofd:TextCode></ofd:TextObject>
 <ofd:PathObject ID="3" Boundary="10 30 100 40" LineWidth="0.5" Stroke="true" Fill="false"><ofd:AbbreviatedData>M 0 0 L 100 0 M 0 20 L 100 20 M 0 40 L 100 40 M 0 0 L 0 40 M 50 0 L 50 40 M 100 0 L 100 40</ofd:AbbreviatedData></ofd:PathObject>
 <ofd:TextObject ID="4" Boundary="14 35 40 5"><ofd:TextCode X="0" Y="4">H1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="64 35 40 5"><ofd:TextCode X="0" Y="4">H2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="6" Boundary="14 55 40 5"><ofd:TextCode X="0" Y="4">A1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="7" Boundary="64 55 40 5"><ofd:TextCode X="0" Y="4">B1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="8" Boundary="10 90 60 5"><ofd:TextCode X="0" Y="4">Footer</ofd:TextCode></ofd:TextObject>`
			return buildOFDPageZip(t, page)
		}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compareOFDStreamToParse(t, tc.name, tc.raw(t), tc.opts...)
		})
	}
	files, _ := filepath.Glob("testdata/ofd/*.ofd")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(path), func(t *testing.T) {
			compareOFDStreamToParse(t, filepath.Base(path), raw)
		})
	}
}

func TestStreamOFDPagesContent(t *testing.T) {
	pages := collectStreamOFD(t, "two-page.ofd", buildTwoPageOFD(t))
	if len(pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(pages))
	}
	for i, pg := range pages {
		want := "First Page"
		if i == 1 {
			want = "Second Page"
		}
		if got := collectText(pg.Document); !strings.Contains(got, want) {
			t.Errorf("page %d text = %q, want %q", pg.Number, got, want)
		}
		if pg.Width <= 0 || pg.Height <= 0 {
			t.Errorf("page %d size = %vx%v", pg.Number, pg.Width, pg.Height)
		}
		if len(pg.Document.Pages) != 1 || pg.Document.Pages[0].Width != pg.Width {
			t.Errorf("page %d page facts = %+v", pg.Number, pg.Document.Pages)
		}
	}
}

func TestStreamOFDCallbackAndErrors(t *testing.T) {
	raw := buildTwoPageOFD(t)
	stop := errors.New("stop after first page")
	calls := 0
	err := StreamOFD(t.Context(), NewSource("two.ofd", bytes.NewReader(raw)), func(OFDPage) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 page", err, calls)
	}
	if err := StreamOFD(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(OFDPage) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-OFD error = %v, want ErrUnsupported", err)
	}
	if err := StreamOFD(t.Context(), NewSource("x.ofd", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamOFD(t.Context(), nil, func(OFDPage) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamOFD(ctx, NewSource("two.ofd", bytes.NewReader(raw)), func(OFDPage) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamOFD(ctx2, NewSource("two.ofd", bytes.NewReader(raw)), func(OFDPage) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 page", err, calls)
	}
	// Verify single-page image media matches Parse metadata via the comparison helper.
	compareOFDStreamToParse(t, "image.ofd", buildImageOFD(t), WithResourceStore(&mapStore{}))
}
