package pptx

import "testing"

// TestReadParagraphsStyleChain: paragraph formatting resolves through the
// inheritance chain (master txStyles bucket → layout placeholder lstStyle →
// shape lstStyle → direct run rPr, nearest wins); alignment follows the
// same chain unless the paragraph declares its own algn.
func TestReadParagraphsStyleChain(t *testing.T) {
	layoutXML := `<?xml version="1.0"?><sldLayout xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="2540000"/><a:ext cx="3810000" cy="508000"/></a:xfrm></p:spPr>
<p:txBody><a:lstStyle><a:lvl1pPr algn="ctr"><a:defRPr sz="4000" b="1"><a:solidFill><a:srgbClr val="2F5496"/></a:solidFill></a:defRPr></a:lvl1pPr></a:lstStyle></p:txBody></p:sp>
</spTree></cSld></sldLayout>`
	masterXML := `<?xml version="1.0"?><sldMaster xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:txBody><a:lstStyle><a:lvl1pPr algn="l"><a:defRPr sz="2000"/></a:lvl1pPr></a:lstStyle></p:txBody></p:sp>
</spTree></cSld>
<p:clrMap tx1="dk1" tx2="lt2" bg1="lt1" bg2="dk2"/>
<p:txStyles><p:titleStyle><a:lvl1pPr algn="l"><a:defRPr sz="1800"/></a:lvl1pPr></p:titleStyle></p:txStyles></sldMaster>`
	slideXML := `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:rPr lang="zh"><a:solidFill><a:srgbClr val="FF0000"/></a:solidFill></a:rPr><a:t>Direct color</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:pPr algn="l"/><a:r><a:t>Plain runs</a:t></a:r></a:p></p:txBody></p:sp>
</spTree></cSld></sld>`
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

	// Title: layout lvl1 declares ctr/40pt/bold/blue; the run's direct red
	// fill overrides the chain color; everything else inherits.
	st := s.Shapes[0].Paras[0].Style
	if st == nil {
		t.Fatal("title para style missing")
	}
	if st.Align != "ctr" {
		t.Errorf("title align = %q, want ctr (inherited)", st.Align)
	}
	if st.FontSize != 40 {
		t.Errorf("title size = %v, want 40pt", st.FontSize)
	}
	if st.Bold == nil || !*st.Bold {
		t.Errorf("title bold = %+v, want true", st.Bold)
	}
	if st.Color != "FF0000" {
		t.Errorf("title color = %q, want FF0000 (direct rPr overrides)", st.Color)
	}

	// Body: paragraph declares its own algn=l; no run formatting and no
	// placeholder lstStyle in layout/master for idx=1 → nothing else.
	st = s.Shapes[1].Paras[0].Style
	if st == nil {
		t.Fatal("body para style missing")
	}
	if st.Align != "l" {
		t.Errorf("body align = %q, want l (direct)", st.Align)
	}
	if st.FontSize != 0 || st.Color != "" || st.Bold != nil {
		t.Errorf("body char style should be undeclared: %+v", st)
	}
}
