package owl

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
)

// buildTestPDF 构造含 Type0 中文字体与 WinAnsi 英文的测试 PDF。
// 页面布局：两行中文（不同 y）与一行英文，验证行聚合与解码。
func buildTestPDF(t *testing.T) []byte {
	t.Helper()

	// 内容流：两行中文（Type0）与一行英文（WinAnsi 简单字体）。
	content := "BT /F1 12 Tf 72 720 Td <41424243> Tj ET\n" +
		"BT /F1 12 Tf 72 700 Td <4342> Tj ET\n" +
		"BT /F2 10 Tf 72 660 Td (English line) Tj ET\n"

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

	objects := map[string]string{
		"_rels": "",
	}
	_ = objects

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
	// 内容流 Flate 压缩。
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()
	writeStream(7, fmt.Sprintf(`<< /Length %d /Filter /FlateDecode >>`, comp.Len()), comp.Bytes())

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

	// 行聚合：中文行 1、中文行 2、英文行 —— 按自上而下顺序。
	out := Text(doc)
	for _, want := range []string{"中文", "表", "English line"} {
		if !strings.Contains(out, want) {
			t.Errorf("文本导出缺少 %q:\n%s", want, out)
		}
	}
	// 三行应各自独立节点（不同 y）。
	textNodes := 0
	var first, second *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText && n.Layer == LayerBody {
			textNodes++
			if first == nil {
				first = n
			} else if second == nil {
				second = n
			}
		}
		return true
	})
	if textNodes != 3 {
		t.Errorf("行节点数 = %d, 期望 3", textNodes)
	}
	if first == nil || first.Text != "中文" {
		t.Errorf("首行不符: %+v", first)
	}
	// 溯源：页码与矩形。
	if first.Prov == nil || first.Prov[0].Page != 1 || first.Prov[0].BBox == nil {
		t.Errorf("溯源不符: %+v", first.Prov)
	} else if first.Prov[0].BBox.Y1 > 792 {
		t.Errorf("翻转后矩形越界: %+v", first.Prov[0].BBox)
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
