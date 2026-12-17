package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func buildTestOFD(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:TemplatePage ID="2" BaseLoc="Tpls/Tpl_0/Content.xml"/><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Tpls/Tpl_0/Content.xml":   `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 50 5"><ofd:TextCode X="0" Y="4">表头标签</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Template TemplateID="2"/><ofd:Content><ofd:Layer ID="3"><ofd:TextObject ID="4" Boundary="70 10 50 5"><ofd:TextCode X="0" Y="4">右上</ofd:TextCode></ofd:TextObject><ofd:TextObject ID="5" Boundary="10 30 60 5"><ofd:TextCode X="0" Y="4">正文一</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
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

func TestParseOFD(t *testing.T) {
	doc := parseSourceBytes(t, "sample.ofd", buildTestOFD(t))
	if doc.Format != FormatOFD {
		t.Fatalf("Format = %q, 期望 ofd", doc.Format)
	}
	if doc.Source.MIME != "application/ofd" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("Pages = %d, 期望 1", len(doc.Pages))
	}
	if doc.Pages[0].Width < 590 || doc.Pages[0].Width > 600 {
		t.Errorf("页宽 = %v pt, 期望约 595", doc.Pages[0].Width)
	}
	nodes := bodyNodes(t, doc)
	var texts []string
	for _, n := range nodes {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
	}
	if len(texts) != 2 {
		t.Fatalf("文本行数 = %d, 期望 2: %q", len(texts), texts)
	}
	// 同一行内按 x 排序：模板左侧「表头标签」在页面右侧「右上」前。
	if !strings.Contains(texts[0], "表头标签") || !strings.Contains(texts[0], "右上") ||
		strings.Index(texts[0], "表头标签") > strings.Index(texts[0], "右上") {
		t.Errorf("首行排序不符: %q", texts[0])
	}
	if texts[1] != "正文一" {
		t.Errorf("第二行不符: %q", texts[1])
	}
	if len(nodes[0].Prov) == 0 || nodes[0].Prov[0].Page != 1 || nodes[0].Prov[0].BBox == nil {
		t.Errorf("溯源不符: %+v", nodes[0].Prov)
	}
}

// TestParseOFDImage 验证 OFD ImageObject + PublicRes MultiMedia 资源解析
// （媒体字节写入 ResourceStore、picture 节点与 Prov 包围盒）。
func TestParseOFDImage(t *testing.T) {
	png := testPNG(t)
	entries := map[string][]byte{
		"OFD.xml":                        []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`),
		"Doc_0/Document.xml":             []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PublicRes>PublicRes.xml</ofd:PublicRes><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`),
		"Doc_0/PublicRes.xml":            []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:MultiMedia ID="7" Type="Image" Format="PNG"><ofd:MediaFile>img.png</ofd:MediaFile></ofd:MultiMedia></ofd:Res>`),
		"Doc_0/Res/img.png":              png,
		"Doc_0/Pages/Page_0/Content.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 40 5"><ofd:TextCode X="0" Y="4">页面文字</ofd:TextCode></ofd:TextObject><ofd:ImageObject ID="3" Boundary="20 30 40 20" ResourceID="7"/></ofd:Layer></ofd:Content></ofd:Page>`),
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
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("img.ofd", bytes.NewReader(buf.Bytes())), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if txt := collectText(doc); !strings.Contains(txt, "页面文字") {
		t.Errorf("OFD 文本缺失: %q", txt)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media = %+v", doc.Media)
	}
	m := doc.Media[0]
	if m.Ref != "stored/img.png" || m.Name != "img.png" || m.MIMEType != "image/png" || m.SHA256 == "" {
		t.Errorf("OFD 图片媒体元数据不符: %+v", m)
	}
	if string(store.written["img.png"]) != string(png) {
		t.Errorf("OFD 图片字节未写入存储: %d 字节", len(store.written["img.png"]))
	}
	var pic *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil || pic.Media == nil || pic.Media.Index != 0 {
		t.Fatalf("OFD picture 节点不符: %+v", pic)
	}
	if len(pic.Prov) == 0 || pic.Prov[0].Page != 1 || pic.Prov[0].BBox == nil {
		t.Fatalf("OFD picture 溯源不符: %+v", pic.Prov)
	}
	bb := pic.Prov[0].BBox
	if bb.X0 < 56 || bb.X0 > 58 || bb.Y0 < 84 || bb.Y0 > 86 || bb.X1 < 169 || bb.X1 > 171 || bb.Y1 < 140 || bb.Y1 > 143 {
		t.Errorf("OFD picture BBox 不符: %+v", bb)
	}
}
