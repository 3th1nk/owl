package owl

// Image format backend tests: assembly and guards for detection -> decode -> OCR
// projection (stubOCR reuses the implementation in backend_pdf_ocr_test.go).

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

// buildTestImage builds an 8x4 white-background test image and encodes it in the given format.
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
		t.Fatalf("encode: %v", err)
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
		t.Errorf("Format = %q, want image", doc.Format)
	}
	if doc.Source.MIME != "image/png" {
		t.Errorf("MIME = %q, want image/png", doc.Source.MIME)
	}
	if stub.calls != 1 || stub.imgW != 8 || stub.imgH != 4 {
		t.Fatalf("OCR call mismatch: calls=%d img=%dx%d, want 1 call at 8x4", stub.calls, stub.imgW, stub.imgH)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Width != 8 || doc.Pages[0].Height != 4 {
		t.Fatalf("pages = %+v", doc.Pages)
	}

	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs["image.part"] == "ocr" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatal("missing image.part=ocr node")
	}
	if got.Text != "hello image" || got.Layer != LayerBody {
		t.Errorf("node mismatch: text=%q layer=%v", got.Text, got.Layer)
	}
	if got.Prov == nil || got.Prov[0].BBox == nil {
		t.Fatalf("provenance missing: %+v", got.Prov)
	}
	bb := got.Prov[0].BBox
	if bb.X0 != 1 || bb.Y0 != 1 || bb.X1 != 7 || bb.Y1 != 3 {
		t.Errorf("BBox mismatch (pixel coords): %v", bb)
	}
	if got.Prov[0].Page != 1 {
		t.Errorf("Page = %d, want 1", got.Prov[0].Page)
	}
}

// MIME is filled from the actual subformat: a BMP-encoded input reports image/bmp.
func TestParseImageMIMEBMP(t *testing.T) {
	stub := &stubOCR{}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return bmp.Encode(b, img) })
	doc, err := Parse(t.Context(), NewSource("scan.bmp", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Source.MIME != "image/bmp" {
		t.Errorf("MIME = %q, want image/bmp", doc.Source.MIME)
	}
}

// OCR engine not injected: the whole content is an image, so return an error rather than silently producing an empty document.
func TestParseImageNotConfigured(t *testing.T) {
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	if _, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(data))); err == nil {
		t.Fatal("expected error without OCR")
	}
}

// Extension is an image but content fails to decode: return a decode error.
func TestParseImageBadData(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("x.png", bytes.NewReader([]byte("not an image"))), WithOCR(&stubOCR{})); err == nil {
		t.Fatal("expected decode error")
	}
}

// GIF format support (magic detection + image/gif MIME + OCR projection).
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
		t.Fatalf("Format=%q MIME=%q, want image / image/gif", doc.Format, doc.Source.MIME)
	}
	if stub.calls != 1 || stub.imgW != 8 || stub.imgH != 4 {
		t.Fatalf("OCR call mismatch: calls=%d %dx%d", stub.calls, stub.imgW, stub.imgH)
	}
}

// orientRGB covers all 8 EXIF/TIFF orientations (3x2 asymmetric pixel matrix A..F).
func TestOrientRGBAll8(t *testing.T) {
	// source 3x2:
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
		{2, 3, 2, []uint8{3, 2, 1, 6, 5, 4}}, // horizontal flip
		{3, 3, 2, []uint8{6, 5, 4, 3, 2, 1}}, // 180 deg
		{4, 3, 2, []uint8{4, 5, 6, 1, 2, 3}}, // vertical flip
		{5, 2, 3, []uint8{1, 4, 2, 5, 3, 6}}, // main-diagonal transpose
		{6, 2, 3, []uint8{4, 1, 5, 2, 6, 3}}, // 90 deg clockwise
		{7, 2, 3, []uint8{6, 3, 5, 2, 4, 1}}, // anti-diagonal transpose
		{8, 2, 3, []uint8{3, 6, 2, 5, 1, 4}}, // 90 deg counter-clockwise
	}
	for _, tc := range cases {
		gw, gh, got := orientRGB(3, 2, src, tc.orient)
		if gw != tc.w || gh != tc.h {
			t.Errorf("orient %d: size=%dx%d, want %dx%d", tc.orient, gw, gh, tc.w, tc.h)
			continue
		}
		var gotR []uint8
		for i := 0; i < len(got); i += 3 {
			gotR = append(gotR, got[i])
		}
		if !bytes.Equal(gotR, tc.wantR) {
			t.Errorf("orient %d: pixels R=%v, want %v", tc.orient, gotR, tc.wantR)
		}
	}
}

// recordOCR captures the dimensions and a copy of the RGB pixels received by each
// RecognizePage call, for verifying rotation and multiple pages.
type recordOCR struct {
	frames []struct {
		w, h int
		rgb  []uint8
	}
	onCall func(call int)
}

func (r *recordOCR) RecognizePage(_ context.Context, w, h int, rgb []uint8) ([]OCRLine, error) {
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

// injectEXIFOrientation inserts an APP1 Exif segment carrying the given Orientation
// after the JPEG SOI (optionally prepending a non-Exif APP1 segment to exercise
// multiple APP1 traversal).
func injectEXIFOrientation(jpegData []byte, bo binary.ByteOrder, orient uint16, prependXMP bool) []byte {
	var tiffBuf bytes.Buffer
	if bo == binary.LittleEndian {
		tiffBuf.WriteString("II*\x00")
	} else {
		tiffBuf.WriteString("MM\x00*")
	}
	var u32 [4]byte
	var u16 [2]byte
	bo.PutUint32(u32[:], 8) // IFD0 offset 8
	tiffBuf.Write(u32[:])
	bo.PutUint16(u16[:], 1) // 1 entry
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

// JPEG EXIF Orientation end-to-end test: verifies little/big endian, multiple
// APP1 segments, dimension swap, and pixel rotation.
func TestParseImageJPEGEXIFOrientation(t *testing.T) {
	// Build a 16x8 asymmetric solid-color image (left half red, right half blue; 8x8 blocks avoid 4:2:0 subsampling color bleed).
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

	// Orient=6 (90 deg clockwise): 16x8 becomes 8x16; the original left red half moves to the top and the right blue half to the bottom.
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
				t.Errorf("MIME = %q, want image/jpeg", doc.Source.MIME)
			}
			if len(doc.Pages) != 1 || doc.Pages[0].Width != 8 || doc.Pages[0].Height != 16 {
				t.Fatalf("rotated page size = %+v, want 8x16", doc.Pages)
			}
			fr := rec.frames[0]
			if fr.w != 8 || fr.h != 16 {
				t.Fatalf("OCR received size=%dx%d, want 8x16", fr.w, fr.h)
			}
			// Top center (4, 4) should be reddish and bottom center (4, 12) bluish.
			topOff := (4*fr.w + 4) * 3
			botOff := (12*fr.w + 4) * 3
			if fr.rgb[topOff] < 180 || fr.rgb[topOff+2] > 80 {
				t.Errorf("top pixel should be red, got RGB=(%d,%d,%d)", fr.rgb[topOff], fr.rgb[topOff+1], fr.rgb[topOff+2])
			}
			if fr.rgb[botOff+2] < 180 || fr.rgb[botOff] > 80 {
				t.Errorf("bottom pixel should be blue, got RGB=(%d,%d,%d)", fr.rgb[botOff], fr.rgb[botOff+1], fr.rgb[botOff+2])
			}
		})
	}

	// Malformed/missing EXIF falls back to 1 without error.
	if got := jpegEXIFOrientation([]byte("\xff\xd8\xff\xe1\x00\x04xx")); got != 1 {
		t.Errorf("malformed APP1 orientation = %d, want 1", got)
	}
}

type tiffTestFrame struct {
	w, h    int
	rgb     []uint8 // len = w*h*3
	orient  uint16  // 0 means do not write an Orientation tag
	isThumb bool    // when true, writes NewSubfileType=1
}

// buildMultiPageTIFF builds a standard uncompressed RGB24 multi-frame TIFF
// (supports little and big endian); all IFD tags are in ascending spec order.
func buildMultiPageTIFF(bo binary.ByteOrder, frames []tiffTestFrame) []byte {
	var buf bytes.Buffer
	if bo == binary.LittleEndian {
		buf.WriteString("II*\x00")
	} else {
		buf.WriteString("MM\x00*")
	}
	var u32 [4]byte
	var u16 [2]byte
	buf.Write(u32[:]) // placeholder firstIFDOffset

	type entry struct {
		tag uint16
		typ uint16
		cnt uint32
		val uint32 // for SHORT count==1 stores the value, left-aligned on write
	}

	var prevNextPos int = 4
	for _, fr := range frames {
		// Write BitsPerSample [8,8,8] first (6 bytes; >4 bytes must be stored externally) and pixel data.
		bpsOff := uint32(buf.Len())
		for i := 0; i < 3; i++ {
			bo.PutUint16(u16[:], 8)
			buf.Write(u16[:])
		}
		pixOff := uint32(buf.Len())
		buf.Write(fr.rgb)

		// Align the IFD to an even offset (recommended by the spec).
		if buf.Len()%2 != 0 {
			buf.WriteByte(0)
		}
		ifdOff := uint32(buf.Len())
		// Back-fill the previous nextIFD / firstIFD pointer.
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
		buf.Write([]byte{0, 0, 0, 0}) // placeholder nextIFDOffset (stays 0 for the last frame)
	}
	return buf.Bytes()
}

// Multi-frame TIFF: skip thumbnail subframes; each main frame becomes its own
// page and applies TIFF Orientation.
func TestParseImageMultiFrameTIFF(t *testing.T) {
	// Frame 1: 4x2 solid gray; frame 2: 2x2 thumbnail (should be skipped); frame 3: 3x2 with Orientation=6 (becomes 2x3 after rotation).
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
				t.Errorf("MIME = %q, want image/tiff", doc.Source.MIME)
			}
			if len(doc.Pages) != 2 {
				t.Fatalf("page count = %d, want 2 (thumbnail skipped)", len(doc.Pages))
			}
			if doc.Pages[0].Width != 4 || doc.Pages[0].Height != 2 {
				t.Errorf("page 1 size = %+v, want 4x2", doc.Pages[0])
			}
			if doc.Pages[1].Width != 2 || doc.Pages[1].Height != 3 {
				t.Errorf("page 2 size = %+v, want 2x3 (after Orientation=6 rotation)", doc.Pages[1])
			}
			// Verify the R channel order of page 2 after 90 deg clockwise rotation: [40,10, 50,20, 60,30].
			var gotR []uint8
			for i := 0; i < len(rec.frames[1].rgb); i += 3 {
				gotR = append(gotR, rec.frames[1].rgb[i])
			}
			wantR := []uint8{40, 10, 50, 20, 60, 30}
			if !bytes.Equal(gotR, wantR) {
				t.Errorf("page 2 rotated pixels R=%v, want %v", gotR, wantR)
			}
			// Verify node provenance page numbers 1 and 2.
			var pages []int
			Walk(doc, func(n *Node) bool {
				if n.Attrs["image.part"] == "ocr" && len(n.Prov) > 0 {
					pages = append(pages, n.Prov[0].Page)
				}
				return true
			})
			if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
				t.Errorf("node pages = %v, want [1 2]", pages)
			}
		})
	}
}

// Multi-frame TIFF responds to context cancellation between pages.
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
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(rec.frames) != 1 {
		t.Errorf("calls after cancel = %d, want no second page", len(rec.frames))
	}
}

// TestParseImageRegionCrops: with a layout model and a media store, image/seal
// regions crop out of the input pixels into picture nodes (image.part=crop)
// while OCR text lines keep flowing.
func TestParseImageRegionCrops(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 150))
	for y := 0; y < 150; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, color.White)
		}
	}
	for y := 20; y < 100; y++ {
		for x := 20; x < 120; x++ {
			img.Set(x, y, color.RGBA{200, 30, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode: %v", err)
	}
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{20, 120}, {180, 120}, {180, 140}, {20, 140}},
		Text: "below the photo",
	}}}
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "image", Score: 0.9, Box: [4]float64{20, 20, 120, 100}},
		{Class: "seal", Score: 0.9, Box: [4]float64{140, 110, 185, 145}},
		{Class: "header", Score: 0.9, Box: [4]float64{0, 0, 200, 10}}, // furniture: not cropped
	}}
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(buf.Bytes())),
		WithOCR(stub), WithLayout(layout), WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	pics := nodesOfType(doc, LabelPicture)
	if len(pics) != 2 {
		t.Fatalf("picture nodes = %d, want 2 (image+seal; header skipped)", len(pics))
	}
	for _, p := range pics {
		if p.Attrs["image.part"] != "crop" {
			t.Errorf("picture attrs = %v, want image.part=crop", p.Attrs)
		}
		if p.Media == nil || p.Media.Index < 0 || p.Media.Index >= len(doc.Media) {
			t.Errorf("picture media ref broken: %+v", p.Media)
		}
	}
	classes := []string{pics[0].Attrs["layout.class"].(string), pics[1].Attrs["layout.class"].(string)}
	if classes[0] != "image" || classes[1] != "seal" {
		t.Errorf("crop classes = %v, want [image seal] (reading order)", classes)
	}
	if bb := pics[0].Prov[0].BBox; bb.X0 != 20 || bb.Y0 != 20 || bb.X1 != 120 || bb.Y1 != 100 {
		t.Errorf("image crop bbox = %+v, want the region in input pixels", bb)
	}
	if len(store.files) != 2 {
		t.Fatalf("stored crops = %d, want 2: %v", len(store.files), keysOf(store.files))
	}
	// Text lines keep flowing beside the crops.
	if texts := nodesOfType(doc, LabelText); len(texts) != 1 || texts[0].Text != "below the photo" {
		t.Errorf("text lines broken: %+v", texts)
	}
}
