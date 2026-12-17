package owl

// EPUB 3 导出测试：容器结构、确定性、媒体内嵌与降级、公式转义、
// 内容往返（导出的 content.xhtml 经 HTML 后端回读）。

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// epubFixture 程序化构造含标题/段落/列表/表格/公式/图片的文档，
// 桩存储提供两份媒体字节（JPEG 魔数与 PNG 魔数开头）。
func epubFixture(t *testing.T) (*Document, func(ref string) ([]byte, error)) {
	t.Helper()
	store := &mapStore{files: map[string][]byte{
		"img-0.jpg": append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0xAA}, 32)...),
		"img-1.png": append([]byte{0x89, 'P', 'N', 'G'}, bytes.Repeat([]byte{0xBB}, 32)...),
	}}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "手册.pdf", SHA256: "0123456789abcdef"}
	mk := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	mk(LabelTitle, "手册").Level = 1
	mk(LabelSectionHeader, "快速开始").Level = 2
	mk(LabelText, "安装后直接调用。")

	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": false}
	doc.AddChild(doc.Root, list)
	for _, item := range []string{"步骤甲", "步骤乙"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, item
		doc.AddChild(list, id)
	}

	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
		{{Text: "名称", Header: true}, {Text: "值", Header: true}},
		{{Text: "甲"}, {Text: "1"}},
	}}
	doc.AddChild(doc.Root, tbl)
	mk(LabelFormula, `a &\\ b = c`)

	for i, desc := range []string{"图一", "图二"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i, Desc: desc}
		doc.AddChild(doc.Root, id)
	}
	doc.Media = []Media{
		{Ref: "stored/img-0.jpg", MIMEType: "image/jpeg", Size: 36},
		{Ref: "stored/img-1.png", MIMEType: "image/png", Size: 36},
	}
	return doc, store.mediaSource()
}

// mapStore.mediaSource 返回落盘字节的读取源（模拟 DirStore 路径读）。
func (s *mapStore) mediaSource() func(ref string) ([]byte, error) {
	return func(ref string) ([]byte, error) {
		if strings.HasPrefix(ref, "stored/") {
			if data, ok := s.files[ref[len("stored/"):]]; ok {
				return data, nil
			}
		}
		return nil, &epubTestMissError{ref}
	}
}

type epubTestMissError struct{ ref string }

func (e *epubTestMissError) Error() string { return "missing: " + e.ref }

func TestEPUBStructure(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip 打开失败: %v", err)
	}
	if len(zr.File) == 0 || zr.File[0].Name != "mimetype" {
		t.Fatalf("mimetype 不是首个条目")
	}
	if zr.File[0].Method != zip.Store {
		t.Errorf("mimetype 应为 STORED 不压缩")
	}
	mf, _ := openZipFile(zr, "mimetype")
	if string(mf) != "application/epub+zip" {
		t.Errorf("mimetype 内容不符: %q", mf)
	}
	for _, name := range []string{
		"META-INF/container.xml", "OEBPS/content.opf",
		"OEBPS/nav.xhtml", "OEBPS/content.xhtml", "OEBPS/styles.css",
	} {
		if _, err := openZipFile(zr, name); err != nil {
			t.Errorf("缺少条目 %s: %v", name, err)
		}
	}
	opf := string(mustZipFile(zr, "OEBPS/content.opf"))
	for _, want := range []string{
		`urn:uuid:`, `<dc:title>手册</dc:title>`, `properties="nav"`,
		`href="images/img-0.jpg"`, `media-type="image/jpeg"`,
		`href="images/img-1.png"`, `media-type="image/png"`,
	} {
		if !strings.Contains(opf, want) {
			t.Errorf("opf 缺少 %q", want)
		}
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	for _, want := range []string{
		`<h1 id="h-1">`, `<li>步骤甲</li>`, `<td>甲</td>`,
		`<math xmlns="http://www.w3.org/1998/Math/MathML">`, // 公式 MathML 内嵌
		`src="images/img-0.jpg"`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("content.xhtml 缺少 %q", want)
		}
	}
	nav := string(mustZipFile(zr, "OEBPS/nav.xhtml"))
	if !strings.Contains(nav, `href="content.xhtml#h-1"`) {
		t.Errorf("nav 缺少锚点链接: %s", nav)
	}
	// 媒体字节内嵌且与源一致。
	img, err := openZipFile(zr, "OEBPS/images/img-0.jpg")
	if err != nil {
		t.Fatalf("内嵌图片缺失: %v", err)
	}
	if img[0] != 0xFF || img[1] != 0xD8 {
		t.Errorf("内嵌 JPEG 字节不符")
	}
}

// TestEPUBDeterminism 同文档两次导出逐字节一致。
// mimetype 条目按 OCF 规范不得带 ZIP extra field（epubcheck PKG-005）：
// archive/zip 仅在条目 Modified 非零时写扩展时间戳字段（0x5455）。
func TestEPUBMimetypeNoExtraField(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip 打开失败: %v", err)
	}
	if zr.File[0].Name != "mimetype" {
		t.Fatalf("首条目 = %q, 期望 mimetype", zr.File[0].Name)
	}
	if len(zr.File[0].Extra) != 0 {
		t.Errorf("mimetype 条目带 %d 字节 extra field（OCF 规范禁止，epubcheck PKG-005）", len(zr.File[0].Extra))
	}
	if zr.File[0].Method != zip.Store {
		t.Errorf("mimetype 条目未压缩（method=%v）", zr.File[0].Method)
	}
}

func TestEPUBDeterminism(t *testing.T) {
	doc, src := epubFixture(t)
	var a, b bytes.Buffer
	if err := EPUB(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	if err := EPUB(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("两次导出字节不一致（确定性破坏）")
	}
}

// TestEPUBMediaDegraded 媒体读取失败：图片降级为替代文本段落，
// 不产出空 img 与死链接。
func TestEPUBMediaDegraded(t *testing.T) {
	doc, _ := epubFixture(t)
	var buf bytes.Buffer
	// 不注入读取源且 Ref 为 stored/*（磁盘上不存在）→ 全部失败。
	if err := EPUB(doc, &buf); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	if _, err := openZipFile(zr, "OEBPS/images/img-0.jpg"); err == nil {
		t.Errorf("读取失败的媒体不应内嵌")
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if strings.Contains(content, `<img src=`) {
		t.Errorf("降级后不应残留 img 标签: %s", content)
	}
}

// TestEPUBRoundTrip 导出的 content.xhtml 经 owl HTML 后端回读，正文
// 语义保持（标题/段落/表格单元格文本在）。
func TestEPUBRoundTrip(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	content, _ := openZipFile(zr, "OEBPS/content.xhtml")
	back, err := Parse(t.Context(), NewSource("content.xhtml", bytes.NewReader(content)))
	if err != nil {
		t.Fatalf("回读解析: %v", err)
	}
	out := Text(back)
	for _, want := range []string{"手册", "快速开始", "步骤甲", "甲\t1"} {
		if !strings.Contains(out, want) {
			t.Errorf("往返缺少 %q。\n回读文本:\n%s", want, out)
		}
	}
}

func mustZipFile(zr *zip.Reader, name string) []byte {
	data, err := openZipFile(zr, name)
	if err != nil {
		panic(err)
	}
	return data
}

func openZipFile(zr *zip.Reader, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(rc); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		}
	}
	return nil, &epubTestMissError{name}
}
