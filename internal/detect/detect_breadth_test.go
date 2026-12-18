package detect

import (
	"archive/zip"
	"bytes"
	"testing"
)

func zipEntries(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e[0])
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		w.Write([]byte(e[1]))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestSniffBreadthExtensions(t *testing.T) {
	body := []byte("plain text content")
	cases := []struct {
		name string
		want Format
	}{
		{"a.rtf", RTF},
		{"a.mht", MHTML},
		{"a.mhtml", MHTML},
		{"a.eml", EML},
		{"a.epub", EPUB},
		{"a.odt", ODT},
		{"a.ods", ODS},
		{"a.odp", ODP},
		{"a.ofd", OFD},
		{"a.doc", DOC},
		{"a.xls", XLS},
		{"a.ppt", PPT},
		{"a.tsv", TSV},
	}
	for _, c := range cases {
		if got := Sniff(c.name, body); got != c.want {
			t.Errorf("Sniff(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSniffBreadthMagic(t *testing.T) {
	mk := func(first string, rest ...string) []byte {
		entries := [][2]string{{first, "application/octet-stream"}}
		for _, r := range rest {
			entries = append(entries, [2]string{r, "x"})
		}
		return zipEntries(t, entries)
	}
	cases := []struct {
		name string
		data []byte
		want Format
	}{
		{"epub mimetype", zipEntries(t, [][2]string{{"mimetype", "application/epub+zip"}, {"META-INF/container.xml", "x"}}), EPUB},
		{"odt mimetype", zipEntries(t, [][2]string{{"mimetype", "application/vnd.oasis.opendocument.text"}, {"content.xml", "x"}}), ODT},
		{"ods mimetype", zipEntries(t, [][2]string{{"mimetype", "application/vnd.oasis.opendocument.spreadsheet"}, {"content.xml", "x"}}), ODS},
		{"odp mimetype", zipEntries(t, [][2]string{{"mimetype", "application/vnd.oasis.opendocument.presentation"}, {"content.xml", "x"}}), ODP},
		{"ofd parts", mk("OFD.xml", "Doc_0/Document.xml"), OFD},
		{"epub container fallback", mk("META-INF/container.xml", "OEBPS/content.opf"), EPUB},
		{"rtf magic", []byte("{\\rtf1\\ansi hello"), RTF},
		{"rtf with BOM and whitespace", []byte("\xef\xbb\xbf  {\\rtf1"), RTF},
		{"extensionless mhtml mime", []byte("MIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=x\r\n\r\nbody"), MHTML},
		{"extensionless eml mime", []byte("From: a@b.c\r\nSubject: hi\r\nMIME-Version: 1.0\r\n\r\nbody"), EML},
	}
	for _, c := range cases {
		if got := Sniff("", c.data); got != c.want {
			t.Errorf("%s: Sniff = %q, want %q", c.name, got, c.want)
		}
	}
}
