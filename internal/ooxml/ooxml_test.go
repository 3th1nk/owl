package ooxml

import (
	"archive/zip"
	"bytes"
	"testing"
)

// buildZip 构造 zip 字节流。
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
	if !p.Has("xl/WORKBOOK.xml") { // 大小写不敏感
		t.Error("部件名应大小写不敏感")
	}
	data, err := p.Part("xl/workbook.xml")
	if err != nil || string(data) != "<workbook/>" {
		t.Errorf("Part 读取失败: %v %q", err, data)
	}
	if _, err := p.Part("不存在.xml"); err == nil {
		t.Error("缺失部件应报错")
	}
}

func TestRootRels(t *testing.T) {
	p := testPackage(t)
	rel, ok := p.RootRels().First("officeDocument")
	if !ok || rel.Target != "xl/workbook.xml" || rel.External {
		t.Errorf("officeDocument 关系不符: %+v ok=%v", rel, ok)
	}
	if rel, ok := p.RootRels().ByID("rLink"); !ok || !rel.External || rel.Target != "https://example.com/" {
		t.Errorf("外部关系不符: %+v", rel)
	}
}

func TestRelsOfAndByKind(t *testing.T) {
	p := testPackage(t)
	rels := p.RelsOf("xl/workbook.xml")
	if s1, ok := p.ByKind(rels, "worksheet"); !ok || s1 != "xl/worksheets/sheet1.xml" {
		t.Errorf("worksheet 关系解析不符: %q ok=%v", s1, ok)
	}
	if ss, ok := p.ByKind(rels, "sharedStrings"); !ok || ss != "xl/sharedStrings.xml" {
		// "../xl/sharedStrings.xml" 相对 xl/ 解析后应为 xl/sharedStrings.xml。
		t.Errorf("sharedStrings 关系解析不符: %q ok=%v", ss, ok)
	}
}

func TestContentTypes(t *testing.T) {
	p := testPackage(t)
	if got := p.ct.Of("xl/workbook.xml"); got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml" {
		t.Errorf("Override 优先级不符: %q", got)
	}
	if got := p.ct.Of("docProps/core.xml"); got != "application/xml" {
		t.Errorf("Default 扩展名兜底不符: %q", got)
	}
	if got := p.ct.Of("缺失.bin"); got != "" {
		t.Errorf("未声明类型应为空: %q", got)
	}
}

func TestLimits(t *testing.T) {
	data := buildZip(t, map[string]string{"a.xml": "<a/>"})
	if _, err := Open(data, Limits{MaxEntries: 1, MaxPart: 1 << 20, MaxTotal: 1 << 20}); err == nil {
		t.Log("条目数上限逻辑依赖 zip 实际条目数（此处 1 条不触发）")
	}
	// 单部件大小限制。
	big := buildZip(t, map[string]string{"big.xml": strings_Repeat(100)})
	p2, err := Open(big, Limits{MaxEntries: 10, MaxPart: 10, MaxTotal: 1 << 20})
	if err != nil {
		t.Fatalf("Open big: %v", err)
	}
	if _, err := p2.Part("big.xml"); err == nil {
		t.Error("超过 MaxPart 的部件应报错")
	}
}

// strings_Repeat 生成长度 n 的字符串。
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
			t.Errorf("resolveTarget(%q, %q) = %q, 期望 %q", c.dir, c.target, got, c.want)
		}
	}
}

func TestPercentDecode(t *testing.T) {
	if got := percentDecode("a%20b.png"); got != "a b.png" {
		t.Errorf("percentDecode 空格 = %q", got)
	}
	if got := percentDecode("100%"); got != "100%" {
		t.Errorf("非法序列应原样保留: %q", got)
	}
}
