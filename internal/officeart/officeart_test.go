package officeart

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"testing"
)

func mkRec(ver, inst int, typ uint16, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint16(out, uint16(ver&0xF)|uint16(inst<<4))
	binary.LittleEndian.PutUint16(out[2:], typ)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func TestDecodeBLIPBitmap(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0123456789")
	payload := append(make([]byte, 17), png...) // 16-byte UID + tag + data
	rec := mkRec(0, 0, RecordBLIPPNG, payload)
	r, ok := ReadRecord(rec, 0)
	if !ok {
		t.Fatal("ReadRecord")
	}
	img, ok := DecodeBLIP(r)
	if !ok || img.Ext != "png" || !bytes.Equal(img.Data, png) {
		t.Fatalf("PNG decode mismatch: %+v ok=%v", img, ok)
	}
	// DIB: raw bitmap gets a BMP header.
	dib := make([]byte, 40+4)
	binary.LittleEndian.PutUint32(dib, 40) // BITMAPINFOHEADER
	binary.LittleEndian.PutUint16(dib[14:], 24)
	rec = mkRec(0, 0, RecordBLIPDIB, append(make([]byte, 17), dib...))
	r, _ = ReadRecord(rec, 0)
	img, ok = DecodeBLIP(r)
	if !ok || img.Ext != "bmp" || !bytes.HasPrefix(img.Data, []byte("BM")) || len(img.Data) != 14+len(dib) {
		t.Fatalf("DIB decode mismatch: ext=%q len=%d ok=%v", img.Ext, len(img.Data), ok)
	}
}

func TestDecodeBLIPMetafile(t *testing.T) {
	emf := []byte("EMFDATA-0123456789")
	var comp bytes.Buffer
	fw, _ := flate.NewWriter(&comp, flate.BestSpeed)
	fw.Write(emf)
	fw.Close()
	// headerOffset=16 + 34-byte header: declared(0..4)/renderEMU(20..24,24..28)/compressedSize(28..32)/compression(32)
	payload := make([]byte, 16)
	hdr := make([]byte, 34)
	binary.LittleEndian.PutUint32(hdr[20:], 800000)
	binary.LittleEndian.PutUint32(hdr[24:], 400000)
	binary.LittleEndian.PutUint32(hdr[28:], uint32(comp.Len()))
	hdr[32] = 0
	payload = append(payload, hdr...)
	payload = append(payload, comp.Bytes()...)
	r, _ := ReadRecord(mkRec(0, 0, RecordBLIPEMF, payload), 0)
	img, ok := DecodeBLIP(r)
	if !ok || img.Ext != "emf" || !bytes.Equal(img.Data, emf) || img.WidthEMU != 800000 {
		t.Fatalf("EMF decode mismatch: %+v ok=%v", img, ok)
	}
}

func TestDecodeBSEAndFirstBLIP(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nabc")
	inner := mkRec(0, 0, RecordBLIPPNG, append(make([]byte, 17), png...))
	body := make([]byte, 36) // nameLen=0 -> innerOff=36
	body = append(body, inner...)
	img, ok := DecodeBSE(body, nil)
	if !ok || !bytes.Equal(img.Data, png) {
		t.Fatalf("BSE embedded decode mismatch: ok=%v", ok)
	}
	// Delayed stream: BSE body points to a record in delay.
	delay := append(make([]byte, 8), inner...)
	body2 := make([]byte, 36)
	binary.LittleEndian.PutUint32(body2[20:], uint32(len(inner)))
	binary.LittleEndian.PutUint32(body2[24:], 1)
	binary.LittleEndian.PutUint32(body2[28:], 8)
	img2, ok := DecodeBSE(body2, delay)
	if !ok || !bytes.Equal(img2.Data, png) {
		t.Fatalf("BSE delayed decode mismatch: ok=%v", ok)
	}
	// FirstBLIP finds the first image inside a container.
	art := mkRec(0xF, 0, RecordDggContainer, mkRec(0, 0, RecordBSE, body))
	if img3, ok := FirstBLIP(art, nil); !ok || !bytes.Equal(img3.Data, png) {
		t.Fatalf("FirstBLIP mismatch: ok=%v", ok)
	}
}
