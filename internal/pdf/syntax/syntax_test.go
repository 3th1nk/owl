package syntax

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

// pdfBuilder 动态构造最小 PDF 字节流（经典 xref 表）。
type pdfBuilder struct {
	objects map[int]string // 对象号 → "N 0 obj ... endobj" 全文
	rootNum int
}

func newPDFBuilder(rootNum int) *pdfBuilder {
	return &pdfBuilder{objects: map[int]string{}, rootNum: rootNum}
}

// add 登记对象正文（不含 "N 0 obj/endobj" 包装时自动包装）。
func (b *pdfBuilder) add(num int, body string) *pdfBuilder {
	b.objects[num] = fmt.Sprintf("%d 0 obj\n%s\nendobj", num, body)
	return b
}

// addStream 登记流对象。
func (b *pdfBuilder) addStream(num int, dict string, data []byte) *pdfBuilder {
	b.objects[num] = fmt.Sprintf("%d 0 obj\n%s\nstream\n%s\nendstream\nendobj", num, dict, data)
	return b
}

// build 生成完整 PDF 字节：头、对象体、xref 表、trailer、startxref。
func (b *pdfBuilder) build() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")

	// 对象号排序输出。
	nums := make([]int, 0, len(b.objects))
	maxNum := 0
	for n := range b.objects {
		nums = append(nums, n)
		if n > maxNum {
			maxNum = n
		}
	}
	for i := 0; i < len(nums); i++ {
		for j := i + 1; j < len(nums); j++ {
			if nums[j] < nums[i] {
				nums[i], nums[j] = nums[j], nums[i]
			}
		}
	}

	offsets := map[int]int{}
	for _, n := range nums {
		offsets[n] = buf.Len()
		buf.WriteString(b.objects[n])
		buf.WriteString("\n")
	}

	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", maxNum+1)
	fmt.Fprintf(&buf, "0000000000 65535 f\r\n")
	for n := 1; n <= maxNum; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			fmt.Fprintf(&buf, "0000000000 65535 f\r\n")
		}
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxNum+1, b.rootNum, xrefPos)
	return buf.Bytes()
}

func TestParseObjects(t *testing.T) {
	p := &parser{data: []byte(`[42 -7 3.14 (str\)ing) <48656C6C6F> /Name#20X << /A 1 /B (x) >> true null]`)}
	v, err := p.parseObject(false)
	if err != nil {
		t.Fatalf("parseObject: %v", err)
	}
	arr := v.(Array)
	if len(arr) != 9 {
		t.Fatalf("数组元素数 = %d, 期望 9", len(arr))
	}
	if arr[0].(Int) != 42 || arr[1].(Int) != -7 || arr[2].(Real) != 3.14 {
		t.Errorf("数值解析不符: %v %v %v", arr[0], arr[1], arr[2])
	}
	if string(arr[3].(String)) != "str)ing" {
		t.Errorf("转义括号 = %q", arr[3])
	}
	if string(arr[4].(String)) != "Hello" {
		t.Errorf("十六进制串 = %q", arr[4])
	}
	if arr[5].(Name) != "Name X" {
		t.Errorf("名字转义 = %q", arr[5])
	}
	dict := arr[6].(*Dict)
	if dict.Get("A").(Int) != 1 {
		t.Errorf("字典取值不符")
	}
	if arr[7] != true || arr[8] != nil {
		t.Errorf("布尔与 null 不符: %v %v", arr[7], arr[8])
	}
}

func TestOpenClassicXref(t *testing.T) {
	data := newPDFBuilder(1).
		add(1, `<< /Type /Catalog /Pages 2 0 R >>`).
		add(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`).
		add(3, `<< /Type /Page /Parent 2 0 R >>`).
		build()

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if nameOf(root.Get("Type")) != "Catalog" {
		t.Errorf("Root /Type = %v", root.Get("Type"))
	}
	pages := doc.Resolve(root.Get("Pages")).(*Dict)
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages 解析失败")
	}
	kids := doc.Resolve(pages.Get("Kids")).(Array)
	if nameOf(doc.Resolve(kids[0]).(*Dict).Get("Type")) != "Page" {
		t.Errorf("Kids[0] 解析失败")
	}
}

func TestOpenXrefStream(t *testing.T) {
	catalog := "1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n"
	pageTree := "3 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n"

	// 条目 /W [1 4 2]：type、偏移（4 字节）、field3（2 字节）。
	var raw []byte
	appendEntry := func(typ byte, f2 int64) {
		raw = append(raw, typ)
		for shift := 24; shift >= 0; shift -= 8 {
			raw = append(raw, byte(f2>>shift))
		}
		raw = append(raw, 0, 0)
	}
	appendEntry(0, 0)

	var pre bytes.Buffer
	pre.WriteString("%PDF-1.7\n")
	appendEntry(1, int64(pre.Len()))
	pre.WriteString(catalog)
	appendEntry(1, int64(pre.Len()))
	pre.WriteString(pageTree)
	appendEntry(1, int64(pre.Len()))
	offXref := pre.Len()

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(raw)
	zw.Close()

	var final bytes.Buffer
	final.Write(pre.Bytes())
	fmt.Fprintf(&final, "2 0 obj\n<< /Type /XRef /W [1 4 2] /Index [0 4] /Root 1 0 R /Size 4 /Filter /FlateDecode /Length %d >>\nstream\n", comp.Len())
	final.Write(comp.Bytes())
	final.WriteString("\nendstream\nendobj\nstartxref\n")
	fmt.Fprintf(&final, "%d\n%%%%EOF\n", offXref)

	doc, err := Open(final.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open xref stream: %v", err)
	}
	root := doc.Root()
	if nameOf(root.Get("Type")) != "Catalog" {
		t.Errorf("xref stream 下 Root 解析失败: %v", root.Get("Type"))
	}
}

func TestIncrementalUpdate(t *testing.T) {
	// v1 定义对象 (A)；增量更新把 1 号改为 (B)：新 xref 段 + /Prev 指回旧段。
	var full bytes.Buffer
	full.WriteString("%PDF-1.7\n")
	off1 := full.Len()
	full.WriteString("1 0 obj\n(A)\nendobj\n")
	xref1 := full.Len()
	full.WriteString("xref\n0 2\n0000000000 65535 f\r\n")
	fmt.Fprintf(&full, "%010d 00000 n\r\n", off1)
	full.WriteString("trailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&full, "%d\n%%%%EOF\n", xref1)
	// 增量段：新的 1 号与新的 xref。
	off2 := full.Len()
	full.WriteString("1 0 obj\n(B)\nendobj\n")
	xref2 := full.Len()
	full.WriteString("xref\n0 2\n0000000000 65535 f\r\n")
	fmt.Fprintf(&full, "%010d 00000 n\r\n", off2)
	fmt.Fprintf(&full, "trailer\n<< /Size 2 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", xref1, xref2)

	doc, err := Open(full.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open incremental: %v", err)
	}
	// 最新值应为 B（新段优先，旧段不覆盖）。
	obj := doc.objectByNum(1)
	if s, ok := obj.(String); !ok || string(s) != "B" {
		t.Errorf("增量更新后的值 = %v, 期望 (B)", obj)
	}
}

func TestRepairMode(t *testing.T) {
	data := newPDFBuilder(1).
		add(1, `<< /Type /Catalog >>`).
		add(5, `<< /Type /Pages >>`).
		build()
	// 破坏 startxref 指向（指向 0，非 xref）。
	idx := bytes.LastIndex(data, []byte("startxref"))
	copy(data[idx+len("startxref")+1:], "0000000000")

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open repair: %v", err)
	}
	if doc.objectByNum(1) == nil || doc.objectByNum(5) == nil {
		t.Error("修复模式应找回对象 1 与 5")
	}
}

func TestEncryptDetection(t *testing.T) {
	// /Encrypt 悬空（字典对象不存在）：返回错误（类型不限，属损坏文件）。
	var broken bytes.Buffer
	broken.WriteString("%PDF-1.7\n")
	xref := broken.Len()
	broken.WriteString("xref\n0 1\n0000000000 65535 f\r\n")
	broken.WriteString("trailer\n<< /Size 1 /Encrypt 9 0 R /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&broken, "%d\n%%%%EOF\n", xref)
	if _, err := Open(broken.Bytes(), DefaultLimits()); err == nil {
		t.Error("悬空加密字典应返回错误")
	}

	// 完整加密字典（R2 假 O/U）：空密码返回 ErrEncrypted。
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	off := buf.Len()
	buf.WriteString("9 0 obj\n<< /Filter /Standard /V 2 /R 2 /P -1 /O <")
	buf.WriteString(strings.Repeat("41", 32))
	buf.WriteString("> /U <")
	buf.WriteString(strings.Repeat("42", 32))
	buf.WriteString("> >>\nendobj\n")
	xref = buf.Len()
	buf.WriteString("xref\n0 10\n0000000000 65535 f\r\n")
	for i := 1; i <= 8; i++ {
		buf.WriteString("0000000000 65535 f\r\n")
	}
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
	buf.WriteString("trailer\n<< /Size 10 /Encrypt 9 0 R /Root 1 0 R /ID [<6964313233343> <6964313233343>] >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	if _, err := Open(buf.Bytes(), DefaultLimits()); err != ErrEncrypted {
		t.Errorf("加密文件（空密码）应返回 ErrEncrypted, 得到 %v", err)
	}
	if _, err := OpenWithPassword(buf.Bytes(), DefaultLimits(), "wrongpw"); err != ErrWrongPassword {
		t.Errorf("错误密码应返回 ErrWrongPassword, 得到 %v", err)
	}
}

func TestFilters(t *testing.T) {
	// ASCIIHex。
	dict := NewDict()
	dict.Set("Filter", Name("ASCIIHexDecode"))
	if got := decodeFilters([]byte("48656C6C6F>"), dict, nil, DefaultLimits()); string(got) != "Hello" {
		t.Errorf("ASCIIHex = %q", got)
	}
	// Flate。
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte("flate 内容"))
	zw.Close()
	dict2 := NewDict()
	dict2.Set("Filter", Name("FlateDecode"))
	if got := decodeFilters(comp.Bytes(), dict2, nil, DefaultLimits()); string(got) != "flate 内容" {
		t.Errorf("Flate = %q", got)
	}
}

// TestEncryptedRealCorpus 端到端验证真实加密样本（crypt_filters.pdf，
// 空密码，流 AESV2 + 字符串 RC4-128 双路径）。样本在 /tmp，不入库。
func TestEncryptedRealCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/crypt_filters.pdf")
	if err != nil {
		t.Skip("样本不可用")
	}
	// 空密码：Open 应直接成功（空密码是加密 PDF 的常见形态）。
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("空密码解密失败: %v", oerr)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("解密后 Root 不符: %v", root)
	}
	// 页对象 → /Annots → widget 的 /T 与 /V 为加密字符串（RC4-128）。
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages 解析失败: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, _ := doc.Resolve(pagesDict.Get("Kids")).(Array)
	if len(kids) == 0 {
		t.Fatal("无页面")
	}
	pageDict, _ := doc.Resolve(kids[0]).(*Dict)
	annots, ok := doc.Resolve(pageDict.Get("Annots")).(Array)
	if !ok || len(annots) == 0 {
		t.Fatal("注释数组缺失")
	}
	ann, ok := doc.Resolve(annots[0]).(*Dict)
	if !ok {
		t.Fatal("注释对象不可读")
	}
	// 标题字符串解密后应为可读 ASCII（实测解出 "field"/"Field value: …"）。
	title := string(bytesOf(ann.Get("T")))
	if title == "" || strings.ContainsRune(title, '\uFFFD') {
		t.Errorf("标题解密不符: %q", title)
	}
	t.Logf("widget 标题=%q 值=%q", title, string(bytesOf(ann.Get("V"))))
}

func TestLZWDecode(t *testing.T) {
	// 构造规范 LZW 流：字符串 "ABRA"（用 Wikipedia 的 GIF LZW 变体向量
	// 按规则重编——此处用自洽往返：先手写一组码流）。
	// "AB" 的最小编码：Clear(256)、65、66、EOD(257)，9 位码。
	// 三个 9 位码打包：手工展开。
	codes := []int{256, 65, 66, 257}
	bits := 0
	var acc int
	var out2 []byte
	for _, c := range codes {
		acc = acc<<9 | c
		bits += 9
		for bits >= 8 {
			bits -= 8
			out2 = append(out2, byte(acc>>bits))
			acc &= (1 << bits) - 1
		}
	}
	if bits > 0 {
		out2 = append(out2, byte(acc<<(8-bits)))
	}
	raw := out2
	t.Logf("packed=%x", raw)
	if got := lzwDecode(raw, true, 1<<20); string(got) != "AB" {
		t.Errorf("LZW = %q, 期望 AB", got)
	}
	// RunLength 与 ASCII85 简验：字面量长度 0 表示复制后 1 字节。
	if got := runLengthDecode([]byte{0, 'x', 0xFE, 'y', 128}, 1<<20); string(got) != "x"+strings.Repeat("y", 3) {
		t.Errorf("RunLength = %q", got)
	}
	if got := ascii85Decode([]byte("87cUR@~")); string(got) != "Hell" {
		t.Errorf("ASCII85 = %q, 期望 Hell", got)
	}
}

// TestEncryptedR6Corpus 端到端验证 R6（AES-256）样本
// （empty_protected.pdf，空密码，pdf.js 语料）。样本在 /tmp，不入库。
func TestEncryptedR6Corpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/empty_protected.pdf")
	if err != nil {
		t.Skip("样本不可用")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("R6 空密码解密失败: %v", oerr)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root 缺失")
	}
	// Pages 藏于 AESV3 加密的 ObjStm（type-2 条目），锁 R6 流解密路径。
	pages, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages 解析失败: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, _ := doc.Resolve(pages.Get("Kids")).(Array)
	if len(kids) == 0 {
		t.Fatal("无页面")
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), "wrongpw"); werr != ErrWrongPassword {
		t.Errorf("错误密码应返回 ErrWrongPassword, 得到 %v", werr)
	}
}

// TestEncryptedAttachmentCorpus 端到端验证 startxref 值错位的样本
// （encrypted-attachment.pdf，写入方缺陷：值偏 19 字节）——修复模式
// 须从字节流回捞 trailer 找回 /Root。样本密码为 "000000"（pdf.js
// issue #20139 证实），主文档明文、附件流加密。样本在 /tmp，不入库。
func TestEncryptedAttachmentCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/encrypted-attachment.pdf")
	if err != nil {
		t.Skip("样本不可用")
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), ""); werr != ErrWrongPassword {
		t.Errorf("空密码应返回 ErrWrongPassword, 得到 %v", werr)
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "000000")
	if oerr != nil {
		t.Fatalf("R6 密码解密失败: %v", oerr)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("回捞后 Root 不符: %v", root)
	}
	if _, ok := doc.Resolve(root.Get("Pages")).(*Dict); !ok {
		t.Fatalf("Pages 解析失败: %T", doc.Resolve(root.Get("Pages")))
	}
}

// TestLinearizedCorpus 端到端验证线性化样本（annotation-text-widget.pdf，
// 线性化原文件 + 增量更新共三段 xref stream，/Prev 链须完整遍历）。
// 样本在 /tmp，不入库。
func TestLinearizedCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/annotation-text-widget.pdf")
	if err != nil {
		t.Skip("样本不可用")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("线性化样本解析失败: %v", oerr)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root 缺失")
	}
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages 解析失败: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, ok := doc.Resolve(pagesDict.Get("Kids")).(Array)
	if !ok || len(kids) == 0 {
		t.Fatal("无页面")
	}

}

func TestXrefStreamPrevChain(t *testing.T) {
	// 三段 xref stream 链：C（最新，持 Root）→ B → A（最旧，持 Pages
	// 对象）。第二段的 /Prev 须来自其自身字典而非全局 trailer，否则
	// 链在 B 处自环、A 永不访问、Pages 解析不出。
	var buf bytes.Buffer
	mark := func() int { return buf.Len() }
	obj := func(num int, body string) {
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	// 条目：W[1 2 1]（type + 2 字节偏移 + 1 字节占位）。
	entries := func(target int) []byte {
		return []byte{1, byte(target >> 8), byte(target), 0}
	}
	xrefStream := func(num int, extra string, data []byte) int {
		o := mark()
		fmt.Fprintf(&buf, "%d 0 obj\n<</Type/XRef/Size 4/W[1 2 1]%s/Length %d>>\nstream\n", num, extra, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
		return o
	}

	o1 := mark()
	obj(1, "<</Type/Pages/Kids[2 0 R]/Count 1>>")
	o2 := mark()
	obj(2, "<</Type/Page/Parent 1 0 R>>")
	o3 := mark()
	obj(3, "<</Type/Catalog/Pages 1 0 R>>")
	a := xrefStream(10, fmt.Sprintf("/Index[1 1]/Root 3 0 R"), entries(o1))
	b := xrefStream(11, fmt.Sprintf("/Index[2 1]/Prev %d", a), entries(o2))
	c := xrefStream(12, fmt.Sprintf("/Index[3 1]/Root 3 0 R/Prev %d", b), entries(o3))
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", c)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root 缺失")
	}
	pages, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages 未解析（三段链 /Prev 断裂）: %T", doc.Resolve(root.Get("Pages")))
	}
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages /Type = %v", pages.Get("Type"))
	}
}

func TestClassicShortEntries(t *testing.T) {
	// 经典表混入短条目（线性化截断条目 / MuPDF 注释的"19 字节条目"
	// 场景）：token 化解析不得因条目短于 20 字节而窗口错位。
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[]/Count 0>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 3\n")
	fmt.Fprintf(&buf, "0000000000 65535 f \n") // 标准 20 字节自由条目
	fmt.Fprintf(&buf, "%d 0 n\n", o1)          // 短条目
	fmt.Fprintf(&buf, "%d 00000 n\n", o2)      // 短条目
	fmt.Fprintf(&buf, "trailer\n<</Size 3/Root 2 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if e := doc.xref[0]; !e.free {
		t.Errorf("条目 0 应为 free: %+v", e)
	}
	if e := doc.xref[1]; e.free || e.offset != int64(o1) {
		t.Errorf("条目 1 = %+v, 期望 offset %d", e, o1)
	}
	if e := doc.xref[2]; e.free || e.offset != int64(o2) {
		t.Errorf("条目 2 = %+v, 期望 offset %d", e, o2)
	}
}

func TestStartXrefOffsetWrong(t *testing.T) {
	// startxref 指向错误位置（写入方缺陷，如 encrypted-attachment 偏
	// 19 字节）：链条走不通时须回捞 trailer 找回 /Root。
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[]/Count 0>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n\r\n%010d 00000 n\r\n", o1, o2)
	fmt.Fprintf(&buf, "trailer\n<</Size 3/Root 2 0 R>>\n")
	wrong := buf.Len() + 7 // 故意指向 xref 表内的错误位置
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", wrong)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("回捞后 Root 不符: %v", root)
	}
	if _, ok := doc.Resolve(root.Get("Pages")).(*Dict); !ok {
		t.Fatalf("Pages 解析失败: %T", doc.Resolve(root.Get("Pages")))
	}
}

func TestParseObjectDeepNesting(t *testing.T) {
	// 深嵌套 `[[[[…`（300 层 > maxParseDepth）：报错而非栈溢出。
	p := &parser{data: []byte(strings.Repeat("[", 300) + strings.Repeat("]", 300))}
	if _, err := p.parseObject(false); err == nil {
		t.Fatal("深嵌套应报错")
	}
}

func TestMergeRepairOverwritesBrokenEntry(t *testing.T) {
	// 条目损坏（Pages 条目 offset 指向错误位置）但对象实体完好：
	// 合并修复以"候选完整可解析"覆盖坏条目，Root→Pages 恢复。
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[3 0 R]/Count 1>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	o3 := buf.Len()
	fmt.Fprintf(&buf, "3 0 obj\n<</Type/Page/Parent 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n")
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o1+3) // 故意错 3 字节
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o2)
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o3)
	fmt.Fprintf(&buf, "trailer\n<</Size 4/Root 2 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	pages, ok := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("坏条目未被扫描覆盖修复: %T", doc.Resolve(doc.Root().Get("Pages")))
	}
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages /Type = %v", pages.Get("Type"))
	}
}

func TestScanForRootFallback(t *testing.T) {
	// trailer 无 /Root（全损）：扫描对象按 /Type/Catalog 兜底合成 trailer。
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	buf.WriteString("1 0 obj\n<</Type/Pages/Kids[3 0 R]/Count 1>>\nendobj\n")
	buf.WriteString("2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	buf.WriteString("3 0 obj\n<</Type/Page/Parent 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n%010d 00000 n\r\n%010d 00000 n\r\n%010d 00000 n\r\n", 9, 62, 111)
	fmt.Fprintf(&buf, "trailer\n<</Size 4>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("扫描兜底未找回 Catalog: %v", doc.Root().Get("Type"))
	}
}

func TestObjstmTableReload(t *testing.T) {
	// type-2 条目缺失（xref 只覆盖部分对象），Pages 藏在 ObjStm：
	// 恢复路径用 ObjStm 自身 pair 表重建条目。构造经 xref stream
	// 展开，复用 buildXrefStreamPDF 组合 ObjStm 对象。
	data := buildObjstmPDF(t)
	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("Root 不符: %v", doc.Root().Get("Type"))
	}
	pages, ok := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	if !ok || nameOf(pages.Get("Type")) != "Pages" {
		t.Fatalf("ObjStm 表重载未恢复 Pages: %T", doc.Resolve(doc.Root().Get("Pages")))
	}
}

// buildObjstmPDF 构造 Catalog 明文 + Pages 藏于 ObjStm、startxref
// 失效且 trailer 无 /Root 的样本（issue22370/bug1978317 复合形态）。
func buildObjstmPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	obj := func(num int, body string) {
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	obj(1, "<</Type/Catalog/Pages 2 0 R>>")
	// ObjStm（对象 5）：pair 表 "2 0"（对象 2、流内偏移 0），First 指
	// 向第一个内嵌对象。
	stm := "2 0\n<</Type/Pages/Kids[]/Count 0>>"
	fmt.Fprintf(&buf, "5 0 obj\n<</Type/ObjStm/N 1/First 4/Length %d>>\nstream\n", len(stm))
	buf.WriteString(stm)
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "trailer\n<</Size 6>>\n")
	return buf.Bytes()
}

func TestHashAES256R5(t *testing.T) {
	// R5 = 单轮 SHA-256(password+salt+udata) 截 32 字节（pypdf AlgV5 /
	// qpdf / pdf.js PDF17 三源一致，2026-12-11 核实）。
	pw, salt := []byte("pässwört"), []byte{1, 2, 3, 4, 5, 6, 7, 8}
	sum := sha256.Sum256(append(append(append([]byte{}, pw...), salt...), []byte("ud")...))
	if got := hashAES256(5, pw, salt, []byte("ud")); string(got) != string(sum[:32]) {
		t.Errorf("R5 哈希 = %x, 期望 %x", got, sum[:32])
	}
	// R6 走完整 Algorithm 2.B（与 R5 结果必然不同）。
	if string(hashAES256(6, pw, salt, []byte("ud"))) == string(hashAES256(5, pw, salt, []byte("ud"))) {
		t.Error("R6 哈希不应等于 R5 单轮")
	}
}

// TestEncryptedR5Corpus 端到端验证 R5（Acrobat X 过渡版 AES-256）样本
// （issue21579.pdf，密码见 pdf.js test_manifest）。样本在 /tmp，不入库。
func TestEncryptedR5Corpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus-full/test/pdfs/issue21579.pdf")
	if err != nil {
		t.Skip("样本不可用")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "pässwört")
	if oerr != nil {
		t.Fatalf("R5 密码解密失败: %v", oerr)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("Root 不符: %v", doc.Root().Get("Type"))
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), ""); werr != ErrWrongPassword {
		t.Errorf("空密码应返回 ErrWrongPassword, 得到 %v", werr)
	}
}

// /Length 声明偏小（截断于字符串中间）时按 endstream 扫描恢复
// （issue6069，qpdf/GS 修复行为一致）。
func TestStreamLengthRecovery(t *testing.T) {
	content := "BT /F1 12 Tf (Missing value for startxref) Tj ET"
	b := newPDFBuilder(1).
		add(1, `<< /Type /Catalog /Pages 2 0 R >>`).
		add(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 50] /Contents 4 0 R >>`).
		add(3, `<< /Type /Page /Parent 2 0 R >>`)
	// 手工放对象：/Length 故意写小（声明位置在字符串中间）。
	b.objects[4] = fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj", 10, content)
	data := b.build()

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	pages := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	contents := doc.Resolve(pages.Get("Contents")).(*Stream)
	got := string(doc.ReadStreamData(contents))
	if got != content {
		t.Errorf("流恢复失败：got %q want %q", got, content)
	}
}
