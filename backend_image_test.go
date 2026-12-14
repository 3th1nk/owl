package owl

// 图片格式后端测试：探测→解码→OCR 投影的装配与守卫（stubOCR 复用
// backend_pdf_ocr_test.go 的实现）。

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
)

// buildTestImage 构造 8×4 白底测试图并按格式编码。
func buildTestImage(t *testing.T, encode func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.White)
		}
	}
	img.Set(3, 2, color.Black)
	var buf bytes.Buffer
	if err := encode(&buf, img); err != nil {
		t.Fatalf("编码: %v", err)
	}
	return buf.Bytes()
}

func TestParseImage(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{1, 1}, {7, 1}, {7, 3}, {1, 3}},
		Text: "hello image",
	}}}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	doc, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatImage {
		t.Errorf("Format = %q, 期望 image", doc.Format)
	}
	if doc.Source.MIME != "image/png" {
		t.Errorf("MIME = %q, 期望 image/png", doc.Source.MIME)
	}
	if stub.calls != 1 || stub.imgW != 8 || stub.imgH != 4 {
		t.Fatalf("OCR 触发不符: calls=%d img=%dx%d, 期望 1 次 8x4", stub.calls, stub.imgW, stub.imgH)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Width != 8 || doc.Pages[0].Height != 4 {
		t.Fatalf("页面不符: %+v", doc.Pages)
	}

	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs["image.part"] == "ocr" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatal("缺少 image.part=ocr 节点")
	}
	if got.Text != "hello image" || got.Layer != LayerBody {
		t.Errorf("节点不符: text=%q layer=%v", got.Text, got.Layer)
	}
	if got.Prov == nil || got.Prov[0].BBox == nil {
		t.Fatalf("溯源缺失: %+v", got.Prov)
	}
	bb := got.Prov[0].BBox
	if bb.X0 != 1 || bb.Y0 != 1 || bb.X1 != 7 || bb.Y1 != 3 {
		t.Errorf("BBox 不符(像素坐标): %v", bb)
	}
	if got.Prov[0].Page != 1 {
		t.Errorf("Page = %d, 期望 1", got.Prov[0].Page)
	}
}

// MIME 按实际子格式回填:BMP 编码的输入报 image/bmp。
func TestParseImageMIMEBMP(t *testing.T) {
	stub := &stubOCR{}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return bmp.Encode(b, img) })
	doc, err := Parse(t.Context(), NewSource("scan.bmp", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Source.MIME != "image/bmp" {
		t.Errorf("MIME = %q, 期望 image/bmp", doc.Source.MIME)
	}
}

// 未注入 OCR 引擎:整份内容即图像,报错而非静默空文档。
func TestParseImageNotConfigured(t *testing.T) {
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	if _, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(data))); err == nil {
		t.Fatal("未注入 OCR 应报错")
	}
}

// 扩展名是图片但内容解码失败:报解码错误。
func TestParseImageBadData(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("x.png", bytes.NewReader([]byte("这不是图片"))), WithOCR(&stubOCR{})); err == nil {
		t.Fatal("解码失败应报错")
	}
}

// GIF 格式支持（魔数探测 + image/gif MIME + OCR 投影）。
func TestParseImageGIF(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{0, 0}, {8, 0}, {8, 4}, {0, 4}},
		Text: "gif line",
	}}}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error {
		return gif.Encode(b, img, nil)
	})
	doc, err := Parse(t.Context(), NewSource("scan.bin", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse GIF: %v", err)
	}
	if doc.Format != FormatImage || doc.Source.MIME != "image/gif" {
		t.Fatalf("Format=%q MIME=%q, 期望 image / image/gif", doc.Format, doc.Source.MIME)
	}
	if stub.calls != 1 || stub.imgW != 8 || stub.imgH != 4 {
		t.Fatalf("OCR 调用不符: calls=%d %dx%d", stub.calls, stub.imgW, stub.imgH)
	}
}

// orientRGB 8 种 EXIF/TIFF 方向全覆盖检验（3×2 非对称像素矩阵 A..F）。
func TestOrientRGBAll8(t *testing.T) {
	// 源 3×2:
	//   A(1) B(2) C(3)
	//   D(4) E(5) F(6)
	src := []uint8{
		1, 0, 0, 2, 0, 0, 3, 0, 0,
		4, 0, 0, 5, 0, 0, 6, 0, 0,
	}
	cases := []struct {
		orient int
		w, h   int
		wantR  []uint8
	}{
		{1, 3, 2, []uint8{1, 2, 3, 4, 5, 6}},
		{2, 3, 2, []uint8{3, 2, 1, 6, 5, 4}}, // 水平翻转
		{3, 3, 2, []uint8{6, 5, 4, 3, 2, 1}}, // 180°
		{4, 3, 2, []uint8{4, 5, 6, 1, 2, 3}}, // 垂直翻转
		{5, 2, 3, []uint8{1, 4, 2, 5, 3, 6}}, // 主对角转置
		{6, 2, 3, []uint8{4, 1, 5, 2, 6, 3}}, // 顺时针 90°
		{7, 2, 3, []uint8{6, 3, 5, 2, 4, 1}}, // 反对角转置
		{8, 2, 3, []uint8{3, 6, 2, 5, 1, 4}}, // 逆时针 90°
	}
	for _, tc := range cases {
		gw, gh, got := orientRGB(3, 2, src, tc.orient)
		if gw != tc.w || gh != tc.h {
			t.Errorf("orient %d: 尺寸=%dx%d, 期望 %dx%d", tc.orient, gw, gh, tc.w, tc.h)
			continue
		}
		var gotR []uint8
		for i := 0; i < len(got); i += 3 {
			gotR = append(gotR, got[i])
		}
		if !bytes.Equal(gotR, tc.wantR) {
			t.Errorf("orient %d: 像素 R=%v, 期望 %v", tc.orient, gotR, tc.wantR)
		}
	}
}

// recordOCR 捕获每次 RecognizePage 收到的尺寸与 RGB 像素副本，用于验证旋转与多页。
type recordOCR struct {
	frames []struct {
		w, h int
		rgb  []uint8
	}
	onCall func(call int)
}

func (r *recordOCR) RecognizePage(w, h int, rgb []uint8) ([]OCRLine, error) {
	cp := append([]uint8(nil), rgb...)
	r.frames = append(r.frames, struct {
		w, h int
		rgb  []uint8
	}{w: w, h: h, rgb: cp})
	idx := len(r.frames)
	if r.onCall != nil {
		r.onCall(idx)
	}
	return []OCRLine{{
		Poly: [4][2]float64{{0, 0}, {float64(w), 0}, {float64(w), float64(h)}, {0, float64(h)}},
		Text: "page-" + string(rune('0'+idx)),
	}}, nil
}

// injectEXIFOrientation 在 JPEG SOI 后插入包含指定 Orientation 的 APP1 Exif 段
// （可选前置非 Exif APP1 段以验证多 APP1 遍历）。
func injectEXIFOrientation(jpegData []byte, bo binary.ByteOrder, orient uint16, prependXMP bool) []byte {
	var tiffBuf bytes.Buffer
	if bo == binary.LittleEndian {
		tiffBuf.WriteString("II*\x00")
	} else {
		tiffBuf.WriteString("MM\x00*")
	}
	var u32 [4]byte
	var u16 [2]byte
	bo.PutUint32(u32[:], 8) // IFD0 偏移 8
	tiffBuf.Write(u32[:])
	bo.PutUint16(u16[:], 1) // 1 条目
	tiffBuf.Write(u16[:])
	// Tag 0x0112 (Orientation), Type 3 (SHORT), Count 1, Value left-justified
	bo.PutUint16(u16[:], 0x0112)
	tiffBuf.Write(u16[:])
	bo.PutUint16(u16[:], 3)
	tiffBuf.Write(u16[:])
	bo.PutUint32(u32[:], 1)
	tiffBuf.Write(u32[:])
	bo.PutUint16(u16[:], orient)
	tiffBuf.Write(u16[:])
	tiffBuf.Write([]byte{0, 0})
	// Next IFD = 0
	tiffBuf.Write([]byte{0, 0, 0, 0})

	exifPayload := append([]byte("Exif\x00\x00"), tiffBuf.Bytes()...)
	var out bytes.Buffer
	out.Write(jpegData[:2]) // SOI
	if prependXMP {
		xmp := []byte("http://ns.adobe.com/xap/1.0/\x00<x/>")
		out.Write([]byte{0xFF, 0xE1})
		binary.Write(&out, binary.BigEndian, uint16(len(xmp)+2))
		out.Write(xmp)
	}
	out.Write([]byte{0xFF, 0xE1})
	binary.Write(&out, binary.BigEndian, uint16(len(exifPayload)+2))
	out.Write(exifPayload)
	out.Write(jpegData[2:])
	return out.Bytes()
}

// JPEG EXIF Orientation 端到端测试：验证小端/大端、多 APP1、宽高互换与像素旋转。
func TestParseImageJPEGEXIFOrientation(t *testing.T) {
	// 构造 16×8 非对称纯色块图（左半红、右半蓝，8×8 块避免 4:2:0 子采样串色）。
	img := image.NewRGBA(image.Rect(0, 0, 16, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 16; x++ {
			if x < 8 {
				img.Set(x, y, color.RGBA{R: 240, G: 10, B: 10, A: 255})
			} else {
				img.Set(x, y, color.RGBA{R: 10, G: 10, B: 240, A: 255})
			}
		}
	}
	var baseJPEG bytes.Buffer
	if err := jpeg.Encode(&baseJPEG, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}

	// Orient=6（顺时针 90°）：16×8 变为 8×16；原左半红转到上半，原右半蓝转到下半。
	for _, tc := range []struct {
		name string
		bo   binary.ByteOrder
		xmp  bool
	}{
		{"LittleEndian", binary.LittleEndian, false},
		{"BigEndian+XMP", binary.BigEndian, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := injectEXIFOrientation(baseJPEG.Bytes(), tc.bo, 6, tc.xmp)
			rec := &recordOCR{}
			doc, err := Parse(t.Context(), NewSource("photo.jpg", bytes.NewReader(data)), WithOCR(rec))
			if err != nil {
				t.Fatalf("Parse JPEG: %v", err)
			}
			if doc.Source.MIME != "image/jpeg" {
				t.Errorf("MIME = %q, 期望 image/jpeg", doc.Source.MIME)
			}
			if len(doc.Pages) != 1 || doc.Pages[0].Width != 8 || doc.Pages[0].Height != 16 {
				t.Fatalf("旋转后页面尺寸不符: %+v, 期望 8×16", doc.Pages)
			}
			fr := rec.frames[0]
			if fr.w != 8 || fr.h != 16 {
				t.Fatalf("OCR 收到尺寸=%dx%d, 期望 8x16", fr.w, fr.h)
			}
			// 上半中心 (4, 4) 应偏红，下半中心 (4, 12) 应偏蓝。
			topOff := (4*fr.w + 4) * 3
			botOff := (12*fr.w + 4) * 3
			if fr.rgb[topOff] < 180 || fr.rgb[topOff+2] > 80 {
				t.Errorf("上半像素期望红色, 实际 RGB=(%d,%d,%d)", fr.rgb[topOff], fr.rgb[topOff+1], fr.rgb[topOff+2])
			}
			if fr.rgb[botOff+2] < 180 || fr.rgb[botOff] > 80 {
				t.Errorf("下半像素期望蓝色, 实际 RGB=(%d,%d,%d)", fr.rgb[botOff], fr.rgb[botOff+1], fr.rgb[botOff+2])
			}
		})
	}

	// 畸形/无 EXIF 回退为 1，不报错。
	if got := jpegEXIFOrientation([]byte("\xff\xd8\xff\xe1\x00\x04xx")); got != 1 {
		t.Errorf("畸形 APP1 应回退 1, 实际 %d", got)
	}
}

type tiffTestFrame struct {
	w, h    int
	rgb     []uint8 // len = w*h*3
	orient  uint16  // 0 表示不写 Orientation tag
	isThumb bool    // true 时写 NewSubfileType=1
}

// buildMultiPageTIFF 构造标准未压缩 RGB24 多帧 TIFF（支持小端与大端），
// 所有 IFD 标签按规范升序排列。
func buildMultiPageTIFF(bo binary.ByteOrder, frames []tiffTestFrame) []byte {
	var buf bytes.Buffer
	if bo == binary.LittleEndian {
		buf.WriteString("II*\x00")
	} else {
		buf.WriteString("MM\x00*")
	}
	var u32 [4]byte
	var u16 [2]byte
	buf.Write(u32[:]) // 占位 firstIFDOffset

	type entry struct {
		tag uint16
		typ uint16
		cnt uint32
		val uint32 // 对 SHORT count==1 存数值，写出时左对齐
	}

	var prevNextPos int = 4
	for _, fr := range frames {
		// 先写 BitsPerSample [8,8,8]（6 字节，>4 字节须放外部）与像素数据。
		bpsOff := uint32(buf.Len())
		for i := 0; i < 3; i++ {
			bo.PutUint16(u16[:], 8)
			buf.Write(u16[:])
		}
		pixOff := uint32(buf.Len())
		buf.Write(fr.rgb)

		// IFD 对齐偶数偏移（规范建议）。
		if buf.Len()%2 != 0 {
			buf.WriteByte(0)
		}
		ifdOff := uint32(buf.Len())
		// 回填前一个 nextIFD / firstIFD 指针。
		bo.PutUint32(buf.Bytes()[prevNextPos:prevNextPos+4], ifdOff)

		var entries []entry
		if fr.isThumb {
			entries = append(entries, entry{0x00FE, 4, 1, 1}) // NewSubfileType = 1
		}
		entries = append(entries,
			entry{256, 4, 1, uint32(fr.w)}, // ImageWidth
			entry{257, 4, 1, uint32(fr.h)}, // ImageLength
			entry{258, 3, 3, bpsOff},       // BitsPerSample [8,8,8]
			entry{259, 3, 1, 1},            // Compression = None
			entry{262, 3, 1, 2},            // Photometric = RGB
			entry{273, 4, 1, pixOff},       // StripOffsets
		)
		if fr.orient != 0 {
			entries = append(entries, entry{274, 3, 1, uint32(fr.orient)}) // Orientation
		}
		entries = append(entries,
			entry{277, 3, 1, 3},                   // SamplesPerPixel = 3
			entry{278, 4, 1, uint32(fr.h)},        // RowsPerStrip
			entry{279, 4, 1, uint32(len(fr.rgb))}, // StripByteCounts
		)

		bo.PutUint16(u16[:], uint16(len(entries)))
		buf.Write(u16[:])
		for _, e := range entries {
			bo.PutUint16(u16[:], e.tag)
			buf.Write(u16[:])
			bo.PutUint16(u16[:], e.typ)
			buf.Write(u16[:])
			bo.PutUint32(u32[:], e.cnt)
			buf.Write(u32[:])
			if e.typ == 3 && e.cnt == 1 {
				bo.PutUint16(u16[:], uint16(e.val))
				buf.Write(u16[:])
				buf.Write([]byte{0, 0})
			} else {
				bo.PutUint32(u32[:], e.val)
				buf.Write(u32[:])
			}
		}
		prevNextPos = buf.Len()
		buf.Write([]byte{0, 0, 0, 0}) // 占位 nextIFDOffset（末帧保持 0）
	}
	return buf.Bytes()
}

// 多帧 TIFF：跳过缩略图子帧，每主帧独立成页并应用 TIFF Orientation。
func TestParseImageMultiFrameTIFF(t *testing.T) {
	// 帧 1：4×2 纯灰；帧 2：2×2 缩略图（应跳过）；帧 3：3×2 带 Orientation=6（旋转后 2×3）。
	p1 := make([]uint8, 4*2*3)
	for i := range p1 {
		p1[i] = 128
	}
	thumb := make([]uint8, 2*2*3)
	p3 := []uint8{
		10, 0, 0, 20, 0, 0, 30, 0, 0,
		40, 0, 0, 50, 0, 0, 60, 0, 0,
	}
	frames := []tiffTestFrame{
		{w: 4, h: 2, rgb: p1},
		{w: 2, h: 2, rgb: thumb, isThumb: true},
		{w: 3, h: 2, rgb: p3, orient: 6},
	}

	for _, tc := range []struct {
		name string
		bo   binary.ByteOrder
	}{
		{"LittleEndian", binary.LittleEndian},
		{"BigEndian", binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := buildMultiPageTIFF(tc.bo, frames)
			rec := &recordOCR{}
			doc, err := Parse(t.Context(), NewSource("multi.tiff", bytes.NewReader(data)), WithOCR(rec))
			if err != nil {
				t.Fatalf("Parse multi TIFF: %v", err)
			}
			if doc.Source.MIME != "image/tiff" {
				t.Errorf("MIME = %q, 期望 image/tiff", doc.Source.MIME)
			}
			if len(doc.Pages) != 2 {
				t.Fatalf("页数 = %d, 期望 2（缩略图应跳过）", len(doc.Pages))
			}
			if doc.Pages[0].Width != 4 || doc.Pages[0].Height != 2 {
				t.Errorf("第 1 页尺寸 = %+v, 期望 4×2", doc.Pages[0])
			}
			if doc.Pages[1].Width != 2 || doc.Pages[1].Height != 3 {
				t.Errorf("第 2 页尺寸 = %+v, 期望 2×3（Orient=6 旋转后）", doc.Pages[1])
			}
			// 验证第 2 页顺时针 90° 后的 R 通道序：[40,10, 50,20, 60,30]。
			var gotR []uint8
			for i := 0; i < len(rec.frames[1].rgb); i += 3 {
				gotR = append(gotR, rec.frames[1].rgb[i])
			}
			wantR := []uint8{40, 10, 50, 20, 60, 30}
			if !bytes.Equal(gotR, wantR) {
				t.Errorf("第 2 页旋转像素 R=%v, 期望 %v", gotR, wantR)
			}
			// 验证节点溯源页号 1、2。
			var pages []int
			Walk(doc, func(n *Node) bool {
				if n.Attrs["image.part"] == "ocr" && len(n.Prov) > 0 {
					pages = append(pages, n.Prov[0].Page)
				}
				return true
			})
			if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
				t.Errorf("节点页号 = %v, 期望 [1 2]", pages)
			}
		})
	}
}

// 多帧 TIFF 在页间响应 context 取消。
func TestParseImageMultiFrameTIFFCancel(t *testing.T) {
	p := make([]uint8, 2*2*3)
	data := buildMultiPageTIFF(binary.LittleEndian, []tiffTestFrame{
		{w: 2, h: 2, rgb: p},
		{w: 2, h: 2, rgb: p},
	})
	ctx, cancel := context.WithCancel(t.Context())
	rec := &recordOCR{onCall: func(call int) {
		if call == 1 {
			cancel()
		}
	}}
	_, err := Parse(ctx, NewSource("multi.tif", bytes.NewReader(data)), WithOCR(rec))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("期望 context.Canceled, 实际 %v", err)
	}
	if len(rec.frames) != 1 {
		t.Errorf("取消后不应继续处理第 2 页, 实际调用 %d 次", len(rec.frames))
	}
}
