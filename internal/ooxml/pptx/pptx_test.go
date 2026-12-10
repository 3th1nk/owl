package pptx

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

func buildPptx(t *testing.T, entries map[string]string) *ooxml.Package {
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
	p, err := ooxml.Open(buf.Bytes(), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return p
}

const testEntries = `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>
<Relationship Id="rT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/thumbnail" Target="docProps/thumbnail.jpeg" TargetMode="External"/>
</Relationships>`

const slide1XML = `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:cNvPr name="标题"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>季度汇报</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:pPr lvl="1"><a:buChar char="•"/></a:pPr><a:r><a:t>要点一</a:t></a:r></a:p>
<a:p><a:r><a:t>普通说明文字</a:t></a:r></a:p>
<a:p><a:pPr><a:buNone/></a:pPr><a:r><a:t>显式非列表</a:t></a:r></a:p></p:txBody></p:sp>
<p:pic><p:nvPicPr><p:cNvPr name="徽标"/></p:nvPicPr><p:blipFill><a:blip r:embed="rImg"/></p:blipFill></p:pic>
<p:graphicFrame><a:graphic><a:graphicData><tbl>
<a:tr><tc gridSpan="2"><txBody><a:p><a:r><a:t>宽头</a:t></a:r></a:p></txBody></tc><tc hMerge="1"/></a:tr>
<a:tr><tc><txBody><a:p><a:r><a:t>甲</a:t></a:r></a:p></txBody></tc><tc vMerge="0"/></a:tr>
</tbl></a:graphicData></a:graphic></p:graphicFrame>
</spTree></cSld></sld>`

const slide2XML = `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>缩略图</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>第二页备注正文</a:t></a:r></a:p></p:txBody></p:sp>
</spTree></cSld></sld>`

// notes1 与 slide1 共享；slide2 引用 notes2。
func testPackage(t *testing.T) *ooxml.Package {
	return buildPptx(t, map[string]string{
		"_rels/.rels":                      testEntries,
		"[Content_Types].xml":              `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":             `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst><sldId id="256" r:id="rS1"/><sldId id="257" r:id="rS2"/><sldId id="258" r:id="rS1"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels":  `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":            slide1XML,
		"ppt/slides/slide2.xml":            slide2XML,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.png"/><Relationship Id="rN1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/slides/_rels/slide2.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes2.xml"/></Relationships>`,
		"ppt/media/image1.png":             "PNGDATA",
		"ppt/notesSlides/notes1.xml": `<?xml version="1.0"?><notes xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>缩略图占位</a:t></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>第一页的备注</a:t></a:p></p:txBody></p:sp>
</spTree></cSld></notes>`,
		"ppt/notesSlides/notes2.xml": `<?xml version="1.0"?><notes xmlns="p"><cSld><spTree>
<p:sp><p:txBody><a:p><a:t>无占位符备注</a:t></a:p></p:txBody></p:sp>
</spTree></cSld></notes>`,
	})
}

func TestReadPageOrder(t *testing.T) {
	p := testPackage(t)
	paths, err := Read(p)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	// 重复引用 rS1（第 3 项）应去重，保留 2 页。
	if len(paths) != 2 || paths[0] != "ppt/slides/slide1.xml" || paths[1] != "ppt/slides/slide2.xml" {
		t.Errorf("页序不符: %v", paths)
	}
}

func TestReadSlideShapes(t *testing.T) {
	p := testPackage(t)
	s := ReadSlide(p, "ppt/slides/slide1.xml")
	if len(s.Shapes) != 4 {
		t.Fatalf("形状数 = %d, 期望 4", len(s.Shapes))
	}
	title := s.Shapes[0]
	if !title.IsTitle() || len(title.Paras) != 1 || title.Paras[0].Text != "季度汇报" {
		t.Errorf("标题占位符不符: %+v", title)
	}
	body := s.Shapes[1]
	if len(body.Paras) != 3 {
		t.Fatalf("正文段落数 = %d, 期望 3", len(body.Paras))
	}
	if !body.Paras[0].Bullet || body.Paras[0].Level != 1 {
		t.Errorf("要点一应为二级列表项: %+v", body.Paras[0])
	}
	if body.Paras[1].Bullet {
		t.Errorf("普通段落不应为列表项: %+v", body.Paras[1])
	}
	if body.Paras[2].Bullet {
		t.Errorf("buNone 应显式关闭列表: %+v", body.Paras[2])
	}
	if got := s.Shapes[2].Image; got != "ppt/media/image1.png" {
		t.Errorf("图片路径 = %q, 期望 ppt/media/image1.png", got)
	}
	tb := s.Shapes[3].Table
	if tb == nil || len(tb.Rows) != 2 {
		t.Fatalf("表格不符: %+v", s.Shapes[3].Table)
	}
	if tb.Rows[0].Cells[0].Span != 2 || tb.Rows[0].Cells[0].Text != "宽头" || !tb.Rows[0].Cells[1].HMerge {
		t.Errorf("表格合并不符: %+v", tb.Rows[0].Cells)
	}
}

func TestReadNotes(t *testing.T) {
	p := testPackage(t)
	if got := ReadSlide(p, "ppt/slides/slide1.xml").Notes; got != "第一页的备注" {
		t.Errorf("备注应只取 body 占位符: %q", got)
	}
	// 无 type 占位符的形状也计入。
	if got := ReadSlide(p, "ppt/slides/slide2.xml").Notes; got != "无占位符备注" {
		t.Errorf("无占位符备注不符: %q", got)
	}
}
