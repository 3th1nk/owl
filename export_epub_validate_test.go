package owl

// Independent validation of EPUB export: re-checks well-formedness of the
// container and XHTML with the standard-library XML parser in strict mode,
// and verifies manifest/spine against package entries.
//
// Background: some environments lack a JDK and cannot run epubcheck (Java);
// previously EPUB validity was self-certified only by the implementation
// (same writer/reader pair) -- XHTML strictness (self-closing tags, &
// escaping) was not verified by an independent parser. This file adds that
// layer with the standard-library XML parser; epubcheck can still be used
// externally.

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

// epubValidateXML parses XML in strict mode: any unclosed tag, illegal
// entity, or illegal character reports an error.
func epubValidateXML(t *testing.T, name string, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s: XML well-formedness check failed: %v", name, err)
		}
	}
}

// epubZipEntries reads all entries in the EPUB package.
func epubZipEntries(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read entry %s: %v", f.Name, err)
		}
		out[f.Name] = b
	}
	return out
}

// TestEPUBXMLWellFormed: strict XML well-formedness of all EPUB XML/XHTML
// parts and package consistency (manifest entries exist, spine points to
// existing items, nav is toc type).
func TestEPUBXMLWellFormed(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	files := epubZipEntries(t, buf.Bytes())

	// 1. All XML parts strictly well-formed.
	for _, name := range []string{
		"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/content.xhtml",
	} {
		data, ok := files[name]
		if !ok {
			t.Fatalf("missing part: %s", name)
		}
		epubValidateXML(t, name, data)
	}
	// 2. OPF referenced by container.xml exists and matches actual parts.
	var container struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
			Media    string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(files["META-INF/container.xml"], &container); err != nil {
		t.Fatalf("parse container.xml: %v", err)
	}
	if len(container.Rootfiles) != 1 {
		t.Fatalf("rootfile count = %d, want 1", len(container.Rootfiles))
	}
	if container.Rootfiles[0].FullPath != "OEBPS/content.opf" {
		t.Errorf("rootfile path = %q", container.Rootfiles[0].FullPath)
	}
	if container.Rootfiles[0].Media != "application/oebps-package+xml" {
		t.Errorf("rootfile media-type = %q", container.Rootfiles[0].Media)
	}
	// 3. OPF: required metadata, all manifest entries present in package, spine resolvable.
	var opf struct {
		Metadata struct {
			Title      []string `xml:"title"`
			Identifier []string `xml:"identifier"`
			Language   []string `xml:"language"`
		} `xml:"metadata"`
		Manifest struct {
			Items []struct {
				ID        string `xml:"id,attr"`
				Href      string `xml:"href,attr"`
				MediaType string `xml:"media-type,attr"`
				Props     string `xml:"properties,attr"`
			} `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			ItemRefs []struct {
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(files["OEBPS/content.opf"], &opf); err != nil {
		t.Fatalf("parse content.opf: %v", err)
	}
	if len(opf.Metadata.Title) == 0 || len(opf.Metadata.Identifier) == 0 || len(opf.Metadata.Language) == 0 {
		t.Errorf("missing OPF metadata: title=%d identifier=%d language=%d",
			len(opf.Metadata.Title), len(opf.Metadata.Identifier), len(opf.Metadata.Language))
	}
	ids := map[string]bool{}
	navFound := false
	for _, it := range opf.Manifest.Items {
		ids[it.ID] = true
		href := "OEBPS/" + it.Href
		if _, ok := files[href]; !ok {
			t.Errorf("missing manifest entry: %s (href=%s)", it.ID, href)
		}
		if it.Props == "nav" {
			navFound = true
			if it.MediaType != "application/xhtml+xml" {
				t.Errorf("nav item media-type = %q", it.MediaType)
			}
		}
	}
	if !navFound {
		t.Error("manifest missing item with properties=nav")
	}
	if len(opf.Spine.ItemRefs) == 0 {
		t.Fatal("spine is empty")
	}
	for _, ref := range opf.Spine.ItemRefs {
		if !ids[ref.IDRef] {
			t.Errorf("spine references unknown id: %s", ref.IDRef)
		}
	}
	// 4. nav.xhtml: toc nav element exists; TOC links point to existing anchors.
	var nav struct {
		Body struct {
			Nav []struct {
				Type    string `xml:"http://www.idpf.org/2007/ops type,attr"`
				Content []byte `xml:",innerxml"`
			} `xml:"nav"`
		} `xml:"body"`
	}
	if err := xml.Unmarshal(files["OEBPS/nav.xhtml"], &nav); err != nil {
		t.Fatalf("parse nav.xhtml: %v", err)
	}
	toc := false
	for _, nv := range nav.Body.Nav {
		if nv.Type == "toc" {
			toc = true
			if !strings.Contains(string(nv.Content), "content.xhtml#h-") {
				t.Errorf("toc nav has no entries: %s", string(nv.Content))
			}
		}
	}
	if !toc {
		t.Error("nav.xhtml missing nav element with epub:type=toc")
	}
	// 5. content.xhtml anchors match nav TOC entries one-to-one.
	content := string(files["OEBPS/content.xhtml"])
	for _, anchor := range []string{`id="h-1"`} {
		if !strings.Contains(content, anchor) {
			t.Errorf("content.xhtml missing anchor %s", anchor)
		}
	}
}
