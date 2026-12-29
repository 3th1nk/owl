package pptx

import "testing"

// TestReadSlidePlaceholderInheritance: a slide shape without xfrm takes its
// bounding box from the layout's matching placeholder, falling back to the
// master's type-only placeholder; ctrTitle maps onto the master title
// placeholder. Coordinates are EMU on the wire and pt after parsing.
func TestReadSlidePlaceholderInheritance(t *testing.T) {
	slideXML := `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>No xfrm here</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body" idx="2"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>Body idx 2</a:t></a:r></a:p></p:txBody></p:sp>
</spTree></cSld></sld>`
	layoutXML := `<?xml version="1.0"?><sldLayout xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="2540000"/><a:ext cx="3810000" cy="508000"/></a:xfrm></p:spPr></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="3810000"/><a:ext cx="3810000" cy="762000"/></a:xfrm></p:spPr></p:sp>
</spTree></cSld></sldLayout>`
	masterXML := `<?xml version="1.0"?><sldMaster xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="5080000"/><a:ext cx="3810000" cy="1016000"/></a:xfrm></p:spPr></p:sp>
</spTree></cSld></sldMaster>`
	p := buildPptx(t, map[string]string{
		"_rels/.rels":                                  testEntries,
		"[Content_Types].xml":                          `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":                         `<?xml version="1.0"?><presentation xmlns="p"><sldIdLst><sldId id="256" r:id="rS1"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels":              `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slideLayouts/slideLayout1.xml":            layoutXML,
		"ppt/slideMasters/slideMaster1.xml":            masterXML,
		"ppt/slides/slide1.xml":                        slideXML,
		"ppt/slides/_rels/slide1.xml.rels":             `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rL1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`,
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rM1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`,
	})
	s := ReadSlide(p, "ppt/slides/slide1.xml")
	if len(s.Shapes) != 2 {
		t.Fatalf("shape count = %d, want 2", len(s.Shapes))
	}
	// ctrTitle -> layout title placeholder: 100,200 pt, 300x40 pt.
	title := s.Shapes[0].Box
	if title == nil || *title != (Geom{X: 100, Y: 200, W: 300, H: 40}) {
		t.Errorf("title box = %+v, want 100,200 300x40", title)
	}
	// body idx=2 misses the layout (idx=1 only) and falls back to the master
	// type-only body placeholder: 100,400 pt, 300x80 pt.
	body := s.Shapes[1].Box
	if body == nil || *body != (Geom{X: 100, Y: 400, W: 300, H: 80}) {
		t.Errorf("body box = %+v, want 100,400 300x80", body)
	}
}
