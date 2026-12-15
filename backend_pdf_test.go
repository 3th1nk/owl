package owl

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// buildTestPDF 构造含 Type0 中文字体与 WinAnsi 英文的单页测试 PDF。
// 布局：标题行（大字号）、中文正文行与英文正文行（同基准字号）。
func buildTestPDF(t *testing.T) []byte {
	t.Helper()

	// 内容流：标题（18 号）与正文（12 号），字号差异驱动标题推断。
	content := "BT /F2 18 Tf 72 720 Td (Annual Report) Tj ET\n" +
		"BT /F1 12 Tf 72 660 Td <41424243414242434142424341424243> Tj ET\n" +
		"BT /F2 12 Tf 72 620 Td (The quick brown fox jumps over the lazy dog) Tj ET\n"

	// ToUnicode CMap：<4142>→中 <4243>→文 <4342>→表
	cmap := `/CIDInit /ProcSet findresource begin
1 begin
beginbfchar
<4142> <4E2D>
<4243> <6587>
<4342> <8868>
endbfchar
end
end`

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 5 0 R >>`)
	writeStream(5, `<< /Length %d >>`, []byte(cmap))
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()
	writeStream(7, `<< /Length %d /Filter /FlateDecode >>`, comp.Bytes())

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTextPath(t *testing.T) {
	doc := parseSourceBytes(t, "文档.pdf", buildTestPDF(t))
	if doc.Format != FormatPDF {
		t.Fatalf("format = %q, 期望 pdf", doc.Format)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("页数 = %d, 期望 1", len(doc.Pages))
	}
	if doc.Pages[0].Width != 612 || doc.Pages[0].Height != 792 {
		t.Errorf("页面尺寸不符: %+v", doc.Pages[0])
	}

	// 行聚合：标题、中文正文与英文正文各自独立节点。
	out := Text(doc)
	for _, want := range []string{"中文", "The quick brown fox", "Annual Report"} {
		if !strings.Contains(out, want) {
			t.Errorf("文本导出缺少 %q:\n%s", want, out)
		}
	}
	var title, cjkBody *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle:
			title = n
		case n.Type == LabelText && n.Layer == LayerBody && strings.Contains(n.Text, "中文"):
			if cjkBody == nil {
				cjkBody = n
			}
		}
		return true
	})
	if title == nil || title.Text != "Annual Report" || title.Level != 1 {
		t.Errorf("标题推断不符: %+v", title)
	}
	if cjkBody == nil {
		t.Error("中文正文缺失（不应被误判为标题）")
	}
	// 溯源：页码与矩形（原点已翻转为左上）。
	if cjkBody.Prov == nil || cjkBody.Prov[0].Page != 1 || cjkBody.Prov[0].BBox == nil {
		t.Errorf("溯源不符: %+v", cjkBody.Prov)
	} else if cjkBody.Prov[0].BBox.Y1 > 792 {
		t.Errorf("翻转后矩形越界: %+v", cjkBody.Prov[0].BBox)
	}

	// JSON 往返。
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if _, err := UnmarshalJSON(data); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
}

func TestParsePDFEncrypted(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	xref := buf.Len()
	buf.WriteString("xref\n0 1\n0000000000 65535 f\r\n")
	buf.WriteString("trailer\n<< /Size 1 /Encrypt 9 0 R /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	if _, err := Parse(t.Context(), NewSource("加密.pdf", bytes.NewReader(buf.Bytes()))); err == nil {
		t.Error("加密 PDF 应报错")
	}
}

// buildAssemblePDF 构造 3 页测试 PDF：重复页眉、页码、两级标题、
// 列表与正文，验证结构装配的端到端行为。
func buildAssemblePDF(t *testing.T) []byte {
	t.Helper()

	const headerLine = "BT /F2 8 Tf 72 760 Td (Company Report 2026) Tj ET\n"
	page := func(num int, body string) string {
		return headerLine + body + fmt.Sprintf("BT /F2 10 Tf 300 40 Td (%d) Tj ET\n", num)
	}
	contents := []string{
		page(1, "BT /F2 24 Tf 72 700 Td (Annual Report) Tj ET\n"+
			"BT /F1 12 Tf 72 650 Td <41424243414242434142424341424243> Tj ET\n"+
			"BT /F2 12 Tf 72 620 Td (The quick brown fox jumps over the lazy dog) Tj ET\n"),
		page(2, "BT /F2 16 Tf 72 700 Td (Chapter Two) Tj ET\n"+
			"BT /F2 12 Tf 72 650 Td (- First item) Tj ET\n"+
			"BT /F2 12 Tf 72 630 Td (- Second item) Tj ET\n"),
		page(3, "BT /F2 12 Tf 72 700 Td (Another body paragraph here for testing) Tj ET\n"),
	}
	fontRes := `<< /Font << /F1 4 0 R /F2 6 0 R >> >>`
	contentNums := []int{8, 10, 12}
	pageNums := []int{7, 9, 11}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [7 0 R 9 0 R 11 0 R] /Count 3 >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 5 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeStream(5, []byte("/CIDInit /ProcSet findresource begin 1 begin beginbfchar <4142> <4E2D> <4243> <6587> endbfchar end end"))
	for i, content := range contents {
		var comp bytes.Buffer
		zw := zlib.NewWriter(&comp)
		zw.Write([]byte(content))
		zw.Close()
		cn, pg := contentNums[i], pageNums[i]
		offsets[cn] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", cn, comp.Len())
		buf.Write(comp.Bytes())
		buf.WriteString("\nendstream\nendobj\n")
		offsets[pg] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources %s /Contents %d 0 R >>\nendobj\n", pg, fontRes, cn)
	}

	xref := buf.Len()
	buf.WriteString("xref\n0 13\n0000000000 65535 f\r\n")
	for n := 1; n <= 12; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 13 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFAssembly(t *testing.T) {
	doc := parseSourceBytes(t, "报告.pdf", buildAssemblePDF(t))
	if len(doc.Pages) != 3 {
		t.Fatalf("页数 = %d, 期望 3", len(doc.Pages))
	}

	var headers, footers, titles, listItems, bodies int
	var docTitle, section2 *Node
	var listParent *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Layer == LayerFurniture:
			if n.Attrs["pdf.part"] == "header" {
				headers++
			} else {
				footers++
			}
		case n.Type == LabelTitle:
			titles++
			docTitle = n
		case n.Type == LabelSectionHeader:
			titles++
			if section2 == nil && n.Level == 2 {
				section2 = n
			}
		case n.Type == LabelListItem:
			listItems++
			listParent = doc.Node(n.Parent)
		case n.Type == LabelText && n.Layer == LayerBody:
			bodies++
		}
		return true
	})
	if headers != 3 || footers != 3 {
		t.Errorf("家具数不符: header=%d footer=%d, 期望各 3", headers, footers)
	}
	if titles != 2 || docTitle == nil || docTitle.Text != "Annual Report" || docTitle.Level != 1 {
		t.Errorf("标题不符: titles=%d docTitle=%+v", titles, docTitle)
	}
	if section2 == nil || section2.Text != "Chapter Two" || section2.Level != 2 {
		t.Errorf("二级标题不符: %+v", section2)
	}
	if listItems != 2 || listParent == nil || listParent.Group.Kind != GroupList {
		t.Errorf("列表不符: items=%d", listItems)
	}
	// 页眉页脚不进 Markdown 投影。
	md := Markdown(doc)
	if strings.Contains(md, "Company Report") {
		t.Error("页眉不应进入 Markdown 投影")
	}
	// 列表导出为 - 前缀。
	if !strings.Contains(md, "- First item") || !strings.Contains(md, "- Second item") {
		t.Errorf("列表导出不符:\n%s", md)
	}
}

// buildTablePDF 构造含 2×2 线框表格的单页测试 PDF：
// 表线用细长填充矩形画（常见表线画法），表格内外各有文本。
func buildTablePDF(t *testing.T) []byte {
	t.Helper()

	// 表格：x 72–400、y 600–680（2 行 2 列）。
	// 水平线：y=600 与 y=680 两条（72 宽、2 厚）；垂直线：x=72 与 x=400。
	var paths strings.Builder
	paths.WriteString("72 600 328 2 re f\n") // 底边
	paths.WriteString("72 678 328 2 re f\n") // 顶边
	paths.WriteString("72 600 2 80 re f\n")  // 左边
	paths.WriteString("398 600 2 80 re f\n") // 右边
	paths.WriteString("72 638 328 2 re f\n") // 中横线
	paths.WriteString("234 600 2 80 re f\n") // 中竖线
	// 表格文本。
	paths.WriteString("BT /F2 12 Tf 100 650 Td (Name Value) Tj ET\n")
	paths.WriteString("BT /F2 12 Tf 100 610 Td (alpha beta) Tj ET\n")
	// 表格外正文。
	paths.WriteString("BT /F2 12 Tf 72 500 Td (Body paragraph outside the table area) Tj ET\n")
	content := paths.String()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTableDetection(t *testing.T) {
	doc := parseSourceBytes(t, "表格.pdf", buildTablePDF(t))

	var table *TableData
	bodyOutside := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
		}
		if n.Type == LabelText && n.Layer == LayerBody && strings.Contains(n.Text, "Body paragraph") {
			bodyOutside = true
		}
		return true
	})
	if table == nil {
		t.Fatal("表格未检测到")
	}
	if table.Rows != 2 || table.Cols != 2 {
		t.Fatalf("网格规模 = %dx%d, 期望 2x2", table.Rows, table.Cols)
	}
	// 行序：顶行在前。文本 (100,650) 落上格左、(100,610) 落下格左。
	if table.Cells[0][0].Text != "Name Value" || table.Cells[1][0].Text != "alpha beta" {
		t.Errorf("单元格文本不符: %+v", table.Cells)
	}
	if !bodyOutside {
		t.Error("表格外正文应正常投影")
	}
	// Markdown 导出含内嵌 HTML 表格（HTML-in-md 投影）。
	md := Markdown(doc)
	if !strings.Contains(md, "<td>Name Value</td>") {
		t.Errorf("Markdown 缺少表格:\n%s", md)
	}
}

// TestParsePDFEncryptedSamples 端到端验证标准加密样本（testdata 内，
// pypdf 生成：空用户密码 + RC4-128 / AES-128 两版）。
func TestParsePDFEncryptedSamples(t *testing.T) {
	for _, name := range []string{"testdata/pdf/pdf-rc4.pdf", "testdata/pdf/pdf-aes.pdf"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Skipf("样本不可用: %v", err)
		}
		// 无密码：标准样本空用户密码应直接成功。
		doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: 空密码解析失败: %v", name, err)
			continue
		}
		if len(doc.Pages) != 1 {
			t.Errorf("%s: 页数 = %d, 期望 1", name, len(doc.Pages))
		}
		out := Text(doc)
		if !strings.Contains(out, "FreeText") {
			t.Errorf("%s: 解密文本缺失: %q", name, out)
		}
		// JSON 往返保持。
		data2, err := MarshalJSON(doc)
		if err != nil {
			t.Errorf("%s: MarshalJSON: %v", name, err)
		} else if _, err := UnmarshalJSON(data2); err != nil {
			t.Errorf("%s: JSON 往返失败: %v", name, err)
		}
	}
}

// TestParsePDFCryptFilters 验证 /Crypt 滤镜的流按 /DecodeParms 的
// /Name 选 crypt filter（样本 pdf.js test/pdfs/crypt_filters.pdf：文档
// 缺省 StmF 是 AESV2，各 Form XObject 分别用 RC4CF、Identity 后接
// FlateDecode、以及无参数的缺省 Identity）。此前三者都按 StmF 解密
// 且滤镜链在 Crypt 处中断，页上的 Form 文本整体缺失。
func TestParsePDFCryptFilters(t *testing.T) {
	data, err := os.ReadFile("testdata/pdf/pdf-crypt-filters.pdf")
	if err != nil {
		t.Skipf("样本不可用: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("pdf-crypt-filters.pdf", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	out := Text(doc)
	for _, want := range []string{
		"Content stream: /StmF /StdCF, AESV2",
		"Form XObject: /Crypt /RC4CF, V2",
		"Form XObject: /Crypt then /FlateDecode, /Identity",
		"Form XObject: /Crypt, default /Identity",
		"Images: /StmF /StdCF and /Crypt /RC4CF",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}

// TestParsePDFShortKeyRC4 端到端验证 R=4/V=4 短密钥 RC4（testdata 内，
// pdf.js 语料 issue19484_1/2：/Length 40 与 48，Acrobat 把密钥补零到
// 16 字节使用——pdf.js #19555）。此前 owl 按 R3+ 固定 128 位派生报
// 密码错误；poppler/qpdf/docling-parse 至今打不开。文件另含 Fm0 三层
// 同名 Form 嵌套链，锁定判环按对象身份。
func TestParsePDFShortKeyRC4(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"testdata/pdf/pdf-shortkey-rc4-1.pdf", "unusual & under-documented encryption scheme"},
		{"testdata/pdf/pdf-shortkey-rc4-2.pdf", "Metadata encrypted: false"},
	} {
		data, err := os.ReadFile(tc.name)
		if err != nil {
			t.Skipf("样本不可用: %v", err)
		}
		doc, err := Parse(t.Context(), NewSource(tc.name, bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: 空密码解析失败: %v", tc.name, err)
			continue
		}
		if out := Text(doc); !strings.Contains(out, tc.want) {
			t.Errorf("%s: 输出缺少 %q:\n%s", tc.name, tc.want, out)
		}
	}
}

// buildFormPDF 构造含 Form XObject 的单页测试 PDF：页内容流引用
// /Fx1（Form 内画 "in form"，/Resources 自带字体），页直画 "on page"。
func buildFormPDF(t *testing.T) []byte {
	t.Helper()

	formContent := "BT /Ff 12 Tf 50 80 Td (in form) Tj ET\n"
	pageContent := "BT /Fp 12 Tf 72 700 Td (on page) Tj ET\n/Fx1 Do\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data string) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.WriteString(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /Fp 6 0 R >> /XObject << /Fx1 5 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Encoding /Differences [65 /A66 /B67 /C68 /D69 /E70 /F71 /G72 /H73 /I74 /J75 /K76 /L77 /M78 /N79 /O80 /P81 /Q] >>`)
	writeStream(5, `<< /Type /XObject /Subtype /Form /BBox [0 0 200 100] /Matrix [1 0 0 1 10 5] /Resources << /Font << /Ff 8 0 R >> >> /Length %d >>`, formContent)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding 4 0 R >>`)
	writeStream(7, `<< /Length %d >>`, pageContent)
	writeObj(8, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 9\n0000000000 65535 f\r\n")
	for n := 1; n <= 8; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFFormXObject(t *testing.T) {
	doc := parseSourceBytes(t, "form.pdf", buildFormPDF(t))
	out := Text(doc)
	// Form 内文本（经 /Matrix 平移）与页面直画文本都应出现。
	for _, want := range []string{"in form", "on page"} {
		if !strings.Contains(out, want) {
			t.Errorf("文本导出缺少 %q:\n%s", want, out)
		}
	}
	// Differences 编码：Form 内 (50,80) 的 "in form" 用了 /Differences 映射
	// （A–Q），宽度驱动坐标不应崩溃。
}

// buildTwoColumnPDF 构造两栏测试 PDF：左栏与右栏各三行（y 交错）。
func buildTwoColumnPDF(t *testing.T) []byte {
	t.Helper()
	content := "BT /F2 12 Tf 72 700 Td (Left row one) Tj ET\n" +
		"BT /F2 12 Tf 340 690 Td (Right row one) Tj ET\n" +
		"BT /F2 12 Tf 72 660 Td (Left row two) Tj ET\n" +
		"BT /F2 12 Tf 340 650 Td (Right row two) Tj ET\n" +
		"BT /F2 12 Tf 72 620 Td (Left row three) Tj ET\n" +
		"BT /F2 12 Tf 340 610 Td (Right row three) Tj ET\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTwoColumns(t *testing.T) {
	doc := parseSourceBytes(t, "两栏.pdf", buildTwoColumnPDF(t))
	out := Text(doc)
	// 阅读顺序：左栏三行连续在前，右栏在后。
	leftOne := strings.Index(out, "Left row one")
	leftTwo := strings.Index(out, "Left row two")
	leftThree := strings.Index(out, "Left row three")
	rightOne := strings.Index(out, "Right row one")
	rightThree := strings.Index(out, "Right row three")
	for _, idx := range []int{leftOne, leftTwo, leftThree, rightOne, rightThree} {
		if idx < 0 {
			t.Fatalf("文本缺失:\n%s", out)
		}
	}
	if !(leftOne < leftTwo && leftTwo < leftThree && leftThree < rightOne && rightOne < rightThree) {
		t.Errorf("多栏阅读顺序不符:\n%s", out)
	}
}

func TestParsePDFCFFBuiltinEncoding(t *testing.T) {
	// issue10175（pdf.js 语料，testdata 入库）：标题用非嵌入
	// Helvetica-Bold（无 /Widths），正文用嵌入 Type1C（charset 声明
	// ISOAdobe 恒等而真实字形序是压缩子集序，文本层错位不可恢复，
	// poppler 同样乱码）。断言两点：标题经 base14 宽度兜底后词界
	// 不再有幻影空格（此前 owl 以 500 估值推进，大写字母真实宽 722，
	// gap 虚高触发词界切分）；正文 CFF 内建编码的解码序列保持与
	// poppler 一致（去空格比对）。
	data, err := os.ReadFile("testdata/pdf/pdfjs-issue10175-base14.pdf")
	if err != nil {
		t.Fatal(err)
	}
	doc := parseSourceBytes(t, "issue10175.pdf", data)
	out := Text(doc)
	for _, want := range []string{
		"Demonstration Powered by Exstream Dialogue 01/22/2010, Version 6.1.001",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("标题词界幻影未消除，缺少 %q:\n%s", want, out)
		}
	}
	stripped := strings.ReplaceAll(out, " ", "")
	for _, want := range []string{"5cb]C]ZWQg", "1.*0./."} {
		if !strings.Contains(stripped, want) {
			t.Errorf("正文 CFF 解码序列变化，缺少 %q:\n%s", want, out)
		}
	}
}

func TestParsePDFContextCancelled(t *testing.T) {
	// G4 语义：取消的 context 返回错误（轻格式在 Parse 入口同样检查）。
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Parse(ctx, NewSource("x.pdf", bytes.NewReader(buildTestPDF(t))))
	if err == nil {
		t.Fatal("取消的 context 下 PDF 解析应返回错误")
	}
}

// buildOutlinePDF 构造带书签树的 3 页 PDF：嵌套层级（1/2）、直接
// 目标、名字目标（/Names/Dests 名字树）与 UTF-16BE 标题各一；
// 标题 14 号、正文 10 号，字号差驱动启发式检出。
func buildOutlinePDF(t *testing.T) []byte {
	t.Helper()

	content1 := "BT /F1 14 Tf 72 640 Td (Introduction) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Body text of the first page here) Tj ET\n"
	content2 := "BT /F1 14 Tf 72 640 Td (Details) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Body text of the second page here) Tj ET\n"
	content3 := "BT /F1 10 Tf 72 640 Td (Body text of the last page here) Tj ET\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	page := func(contentRef int) string {
		return fmt.Sprintf(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 9 0 R >> >> /Contents %d 0 R >>`, contentRef)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Outlines 10 0 R /Names 14 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 >>`)
	writeObj(3, page(6))
	writeObj(4, page(7))
	writeObj(5, page(8))
	writeStream(6, `<< /Length %d >>`, []byte(content1))
	writeStream(7, `<< /Length %d >>`, []byte(content2))
	writeStream(8, `<< /Length %d >>`, []byte(content3))
	writeObj(9, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeObj(10, `<< /Type /Outlines /First 11 0 R /Count 3 >>`)
	writeObj(11, `<< /Title (Introduction) /Parent 10 0 R /First 12 0 R /Next 13 0 R /Dest [3 0 R /Fit] >>`)
	writeObj(12, `<< /Title (Details) /Parent 11 0 R /Dest [4 0 R /Fit] >>`)
	// UTF-16BE 的 "Appendix" + 名字目标 app.1
	writeObj(13, `<< /Title <FEFF0041007000700065006E006400690078> /Parent 10 0 R /Dest (app.1) >>`)
	writeObj(14, `<< /Dests 15 0 R >>`)
	writeObj(15, `<< /Names [(app.1) [5 0 R /Fit]] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 16\n0000000000 65535 f\r\n")
	for n := 1; n <= 15; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 16 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFOutlineHeadingLevels 书签树锚定标题层级：命中的行以书签
// 深度为准（Details 从启发式 1 级改判 2 级），书签不反向制造标题
// （第 3 页无检出标题，Appendix 书签不产出节点）。
func TestPDFOutlineHeadingLevels(t *testing.T) {
	doc := parseSourceBytes(t, "outline.pdf", buildOutlinePDF(t))
	var title, details *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle:
			title = n
		case n.Type == LabelSectionHeader && strings.Contains(n.Text, "Details"):
			details = n
		case (n.Type == LabelTitle || n.Type == LabelSectionHeader) && strings.Contains(n.Text, "Appendix"):
			t.Errorf("书签不应反向制造标题节点: %+v", n)
		}
		return true
	})
	if title == nil || title.Text != "Introduction" || title.Level != 1 {
		t.Errorf("文档标题不符: %+v", title)
	}
	if details == nil || details.Level != 2 {
		t.Errorf("Details 应为书签锚定的 2 级: %+v", details)
	}
}

func TestParsePDFBase14SymbolDingbats(t *testing.T) {
	// 非嵌入 ZapfDingbats（无 /Encoding、无 /Widths）：解码走 base14
	// 符号编码表（0x21→U+2701 ✁、0x6E→U+25A0 ■），宽度走码位直查
	// 表（poppler builtinFonts 的 defaultBaseEnc 同序）。
	content := "BT /F1 12 Tf 72 700 Td <2121> Tj ET\n" +
		"BT /F1 12 Tf 72 660 Td <6E21> Tj ET\n"
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /BaseFont /ZapfDingbats >>`)
	writeStream(5, `<< /Length %d >>`, []byte(content))
	buf.WriteString("xref\n0 6\n")
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", offsets[5])

	doc := parseSourceBytes(t, "base14-symbol.pdf", buf.Bytes())
	out := Text(doc)
	if !strings.Contains(out, "✁") || !strings.Contains(out, "■") {
		t.Errorf("ZapfDingbats 符号解码失败:\n%s", out)
	}
}
