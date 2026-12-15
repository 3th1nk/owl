package owl

// PDF 内嵌图片提取（WithPDFMedia）的合成夹具测试：JPEG 透传、Flate
// 位图转 PNG、共享去重、阅读序投影与说明文本关联。

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mapStore 捕获写入的桩存储。
type mapStore struct {
	files map[string][]byte
}

func (s *mapStore) Put(ctx context.Context, name string, r ReadSeeker) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[name] = data
	return "stored/" + name, nil
}

// buildMediaPDF 构造含 JPEG 与 Flate RGB 位图各一张的单页 PDF
// （MediaBox 200×500）：JPEG 图画在用户空间 (60,400)-(140,460)，其
// 下缘 12pt 处放说明行；Flate 图画在 (60,300)-(100,340)，远离正文。
func buildMediaPDF(t *testing.T) []byte {
	t.Helper()
	jpegBytes := buildTinyJPEG(t)
	pix := make([]byte, 4*4*3)
	for i := range pix {
		pix[i] = byte(i * 7)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()

	content := "q 80 0 0 60 60 400 cm /Im0 Do Q\n" +
		"q 40 0 0 40 60 300 cm /Im1 Do Q\n" +
		"BT /F2 10 Tf 60 388 Td (Figure 1 caption) Tj ET\n" +
		"BT /F2 10 Tf 60 250 Td (Body text line) Tj ET\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 500] /Resources << /Font << /F2 4 0 R >> /XObject << /Im0 5 0 R /Im1 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, "<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length "+fmt.Sprint(len(jpegBytes))+" >>", jpegBytes)
	writeStream(6, "<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length "+fmt.Sprint(comp.Len())+" >>", comp.Bytes())
	writeStream(7, "<< /Length "+fmt.Sprint(len(compBytes(content)))+" /Filter /FlateDecode >>", compBytes(content))

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// compBytes 压缩内容流（与位图压缩同助手形态）。
func compBytes(s string) []byte {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	zw.Write([]byte(s))
	zw.Close()
	return buf.Bytes()
}

// buildTinyJPEG 编码 8×8 渐变 JPEG。
func buildTinyJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 30), uint8(y * 30), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	return buf.Bytes()
}

func TestParsePDFMediaExtract(t *testing.T) {
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(store.files) != 2 {
		t.Fatalf("落盘文件 %d 个，期望 2 个: %v", len(store.files), keysOf(store.files))
	}
	jpgName, pngName := "img-5.jpg", "img-6.png"
	if len(store.files[jpgName]) == 0 || len(store.files[pngName]) == 0 {
		t.Fatalf("落盘文件名不符: %v", keysOf(store.files))
	}
	if len(doc.Media) != 2 {
		t.Fatalf("Media 条目 %d 个，期望 2 个", len(doc.Media))
	}
	if doc.Media[0].MIMEType != "image/jpeg" || doc.Media[1].MIMEType != "image/png" {
		t.Errorf("MIME 不符: %q / %q", doc.Media[0].MIMEType, doc.Media[1].MIMEType)
	}
	if doc.Media[0].Ref != "stored/"+jpgName || doc.Media[1].Ref != "stored/"+pngName {
		t.Errorf("Ref 不符: %q / %q", doc.Media[0].Ref, doc.Media[1].Ref)
	}
	if doc.Media[0].SHA256 == "" || doc.Media[0].Size == 0 {
		t.Errorf("JPEG Media 元数据缺失: %+v", doc.Media[0])
	}
	// JPEG 字节透传：落盘字节以 JPEG 魔数开头（FF D8）。
	if len(store.files[jpgName]) < 2 || store.files[jpgName][0] != 0xFF || store.files[jpgName][1] != 0xD8 {
		t.Fatalf("JPEG 未透传原始字节: %x", store.files[jpgName][:2])
	}

	// 图片节点：2 个，JPEG 图包围盒翻转正确（用户空间 (60,400)-(140,460)
	// → 顶原点 (60,40)-(140,100)），说明行紧贴下缘被关联。
	var pics []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics = append(pics, n)
		}
		return true
	})
	if len(pics) != 2 {
		t.Fatalf("图片节点 %d 个，期望 2 个", len(pics))
	}
	bb := pics[0].Prov[0].BBox
	if bb.X0 != 60 || bb.X1 != 140 || bb.Y0 != 40 || bb.Y1 != 100 {
		t.Errorf("JPEG 图包围盒不符: %+v", bb)
	}
	if cap := pics[0].Attrs["pdf.caption"]; cap != "Figure 1 caption" {
		t.Errorf("说明关联不符: %q", cap)
	}
	if cap, _ := pics[1].Attrs["pdf.caption"].(string); cap != "" {
		t.Errorf("远离正文不应关联说明: %q", cap)
	}
	// 未开启提取时不产出图片节点。
	doc2, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	Walk(doc2, func(n *Node) bool {
		if n.Type == LabelPicture {
			t.Errorf("未开启提取仍产出图片节点")
		}
		return true
	})
}

// TestContentListImageCaption content_list 的 image 块携带关联说明。
func TestContentListImageCaption(t *testing.T) {
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	out := string(data)
	for _, want := range []string{
		`"type": "image"`,
		`"img_path": "stored/img-5.jpg"`,
		`"image_caption": [`,
		`"Figure 1 caption"`,
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("content_list 缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestAssociateTableCaptions 表题关联：紧贴表格上缘、水平重叠过半的
// 首个正文行认领为 pdf.table_caption；下方行不认领，远距行不认领。
func TestAssociateTableCaptions(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	mkText := func(text string, y0, y1 float64) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelText, text
		n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 50, Y0: y0, X1: 200, Y1: y1}}}
		doc.AddChild(doc.Root, id)
		return n
	}
	above := mkText("表 1 各地区统计", 80, 90) // 表上缘上方 2pt
	far := mkText("正文段落", 55, 65)        // 距上缘 27pt，超限
	mkText("表注：数据来源", 155, 165)          // 表下方，不在认领方向
	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{{{Text: "a"}, {Text: "b"}}, {{Text: "1"}, {Text: "2"}}}}
	tn.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 50, Y0: 92, X1: 200, Y1: 150}}}
	doc.AddChild(doc.Root, tbl)

	associateCaptions(doc)
	if got, _ := tn.Attrs["pdf.table_caption"].(string); got != "表 1 各地区统计" {
		t.Errorf("表题关联不符: %q", got)
	}
	if _, has := above.Attrs["pdf.table_caption"]; has {
		t.Errorf("正文行不应带表题属性")
	}
	// 图片 caption 属性只在图片节点：文本行未被改写。
	if above.Text != "表 1 各地区统计" || far.Text != "正文段落" {
		t.Errorf("正文行被改写")
	}
}

// TestMediaDirScopedStore WithMediaDir 托管模式：文件落在
// <root>/<净化文档名>-<摘要前8>/ 子目录，多文档不碰撞、同文件幂等。
func TestMediaDirScopedStore(t *testing.T) {
	root := t.TempDir()
	pdf := buildMediaPDF(t)
	doc, err := Parse(t.Context(), NewSource("统计 报告.pdf", bytes.NewReader(pdf)), WithMediaDir(root), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	scope := mediaScope(&doc.Source)
	if scope == "" || scope == "统计 报告" {
		t.Fatalf("作用域名未净化或无摘要后缀: %q", scope)
	}
	wantDir := filepath.Join(root, scope)
	if doc.Media[0].Ref != filepath.Join(wantDir, "img-5.jpg") {
		t.Errorf("Ref 不在托管子目录下: %q", doc.Media[0].Ref)
	}
	if _, err := os.Stat(filepath.Join(wantDir, "img-5.jpg")); err != nil {
		t.Errorf("落盘文件缺失: %v", err)
	}
	// 不同内容同文档名 → 不同子目录（摘要区分）。
	doc2, err := Parse(t.Context(), NewSource("统计 报告.pdf", bytes.NewReader(buildTestPDF(t))), WithMediaDir(root))
	if err != nil {
		t.Fatalf("Parse(第二文档): %v", err)
	}
	if s2 := mediaScope(&doc2.Source); s2 == scope {
		t.Errorf("不同内容同名字档撞目录: %q", s2)
	}
	// 同一文件重复解析 → 同一子目录（幂等）。
	doc3, err := Parse(t.Context(), NewSource("统计 报告.pdf", bytes.NewReader(pdf)), WithMediaDir(root), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse(重复): %v", err)
	}
	if mediaScope(&doc3.Source) != scope {
		t.Errorf("同文件重复解析作用域漂移: %q vs %q", mediaScope(&doc3.Source), scope)
	}
}

// TestMediaScopeSanitize 作用域名净化：剥离扩展名、替换分隔字符、
// 路径穿越安全、空名兜底、摘要后缀恒在。
func TestMediaScopeSanitize(t *testing.T) {
	mk := func(name string) *Source {
		s := NewSource(name, bytes.NewReader([]byte("x")))
		if _, err := s.ReadAll(); err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		return s
	}
	if s := mediaScope(mk("report.pdf")); s != "report-"+mk("report.pdf").SHA256[:8] {
		t.Errorf("常规名不符: %q", s)
	}
	for _, name := range []string{`../../etc/passwd.pdf`, `a/b/c 报告.docx`, string(make([]byte, 0))} {
		s := mediaScope(mk(name))
		if strings.ContainsAny(s, "/\\") || strings.Contains(s, "..") {
			t.Errorf("作用域名含路径敏感字符: %q (name=%q)", s, name)
		}
		if !strings.Contains(s, "-") || len(s) < 9 {
			t.Errorf("作用域名缺摘要后缀: %q (name=%q)", s, name)
		}
	}
	if s := mediaScope(mk("")); !strings.HasPrefix(s, "doc-") {
		t.Errorf("空名应兜底 doc-: %q", s)
	}
}

// buildNPagePDF 构造 N 页 PDF：每页一行文本 (PAGE-<序号>)，WinAnsi 直书。
func buildNPagePDF(t *testing.T, n int) []byte {
	t.Helper()
	names := []string{"PAGE-ONE", "PAGE-TWO", "PAGE-THREE", "PAGE-FOUR"}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	kids := make([]string, n)
	pageObj := make([]int, n)
	for i := 0; i < n; i++ {
		pageObj[i] = 3 + i
		kids[i] = fmt.Sprintf("%d 0 R", pageObj[i])
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		writeObj(pageObj[i], fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 300] /Resources << /Font << /F2 %d 0 R >> >> /Contents %d 0 R >>", 3+n, 3+n+i+1))
	}
	writeObj(3+n, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	for i := 0; i < n; i++ {
		name := names[i]
		if i >= len(names) {
			name = fmt.Sprintf("PAGE-%d", i+1)
		}
		content := fmt.Sprintf("BT /F2 10 Tf 60 250 Td (%s) Tj ET\n", name)
		writeStream(3+n+i+1, "<< /Length "+fmt.Sprint(len(content))+" >>", []byte(content))
	}
	total := 3 + n + 1 + n
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f\r\n", total+1)
	for obj := 1; obj < total; obj++ {
		if offsets[obj] == 0 {
			continue
		}
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[obj])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total+1, xref)
	return buf.Bytes()
}

// TestParsePDFPageSelection 页码选择：只产出选中页，IR 页码保持原
// 文档页码（1 与 3，不重排），未选中页内容不出现。
func TestParsePDFPageSelection(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("1,3"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := Text(doc)
	if strings.Contains(out, "PAGE-TWO") {
		t.Errorf("未选中页内容泄漏:\n%s", out)
	}
	if !strings.Contains(out, "PAGE-ONE") || !strings.Contains(out, "PAGE-THREE") {
		t.Fatalf("选中页内容缺失:\n%s", out)
	}
	pages := map[int]bool{}
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText && n.Prov != nil && n.Prov[0].Page > 0 {
			pages[n.Prov[0].Page] = true
		}
		return true
	})
	if len(pages) != 2 || !pages[1] || !pages[3] {
		t.Errorf("IR 页码应保持原文档页码 {1,3}: %v", pages)
	}
	if len(doc.Pages) != 2 {
		t.Errorf("页面事实应只含选中页: %d", len(doc.Pages))
	}
	// 全部页（不选）基线：三页俱全。
	full, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))))
	if err != nil {
		t.Fatalf("Parse(全页): %v", err)
	}
	if !strings.Contains(Text(full), "PAGE-TWO") {
		t.Errorf("全页基线缺第二页")
	}
	// 非法表达式报错；越界选择报错。
	if _, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("2-1")); err == nil {
		t.Errorf("非法段应报错")
	}
	if _, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("99")); err == nil {
		t.Errorf("越界选择应报错")
	}
}

// TestParsePDFMediaFormImage 图像绘在 Form XObject 内：名字在 Form
// 自己的资源字典里，页面级 XObject 字典解析不到（tracemonkey 类
// 版面）——提取须随 runForm 换装命中。
func TestParsePDFMediaFormImage(t *testing.T) {
	store := &mapStore{}
	jpegBytes := buildTinyJPEG(t)
	pageContent := "BT /F2 10 Tf 60 250 Td (Body text line) Tj ET\n/Fm0 Do\n"
	formContent := "q 80 0 0 60 60 400 cm /Im0 Do Q\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	// 页面资源只有 Fm0；Im0 在 Form 的 /Resources/XObject 里。
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 500] /Resources << /Font << /F2 4 0 R >> /XObject << /Fm0 8 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, "<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length "+fmt.Sprint(len(jpegBytes))+" >>", jpegBytes)
	writeStream(7, "<< /Length "+fmt.Sprint(len(pageContent))+" >>", []byte(pageContent))
	writeStream(8, "<< /Type /XObject /Subtype /Form /BBox [0 0 200 500] /Resources << /XObject << /Im0 5 0 R >> >> /Length "+fmt.Sprint(len(formContent))+" >>", []byte(formContent))

	xref := buf.Len()
	buf.WriteString("xref\n0 9\n0000000000 65535 f\r\n")
	for n := 1; n <= 8; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc, err := Parse(t.Context(), NewSource("formimg.pdf", bytes.NewReader(buf.Bytes())),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(store.files) != 1 || len(store.files["img-5.jpg"]) == 0 {
		t.Fatalf("Form 内图像未提取: %v", keysOf(store.files))
	}
	// JPEG 字节透传。
	if store.files["img-5.jpg"][0] != 0xFF || store.files["img-5.jpg"][1] != 0xD8 {
		t.Fatalf("JPEG 未透传原始字节: %x", store.files["img-5.jpg"][:2])
	}
	var pics []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics = append(pics, n)
		}
		return true
	})
	if len(pics) != 1 {
		t.Fatalf("图片节点 %d 个，期望 1 个", len(pics))
	}
	bb := pics[0].Prov[0].BBox
	if bb.X0 != 60 || bb.X1 != 140 || bb.Y0 != 40 || bb.Y1 != 100 {
		t.Errorf("包围盒不符: %+v", bb)
	}
}
