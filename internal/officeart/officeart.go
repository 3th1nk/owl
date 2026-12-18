// Package officeart parses the OfficeArt records and image (BLIP/FBSE)
// decoding shared by legacy Office binary formats (DOC/PPT): record headers
// have the same layout as PPT records (ver/inst u16 + type u16 + len u32),
// and version==0xF marks a container.
package officeart

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"io"
)

// OfficeArt record types.
const (
	RecordDggContainer    = 0xF000
	RecordBStoreContainer = 0xF001
	RecordSpgrContainer   = 0xF003
	RecordSpContainer     = 0xF004
	RecordBSE             = 0xF007
	RecordFSPGR           = 0xF009
	RecordFSP             = 0xF00A
	RecordFOPT            = 0xF00B
	RecordClientTextbox   = 0xF00D
	RecordChildAnchor     = 0xF00F
	RecordClientAnchor    = 0xF010
	RecordClientData      = 0xF011
	RecordTertiaryFOPT    = 0xF122
	RecordBLIPEMF         = 0xF01A
	RecordBLIPWMF         = 0xF01B
	RecordBLIPJPEG        = 0xF01D
	RecordBLIPPNG         = 0xF01E
	RecordBLIPDIB         = 0xF01F
	RecordBLIPTIFF        = 0xF029

	FOPTPib             = 0x0104
	FOPTTableProperties = 0x039F
	FOPTGroupShape      = 0x03BF

	// ContainerVersion is the container record version (ver==0xF).
	ContainerVersion = 0xF
)

// maxImageBytes is the maximum byte size allowed for one image (also enforced after decompression).
const maxImageBytes = 128 << 20

// Record is one OfficeArt record (Off is relative to its containing slice).
type Record struct {
	Off     int
	Ver     int
	Inst    int
	Type    uint16
	Payload []byte
}

// ReadRecord reads the record at b[off:].
func ReadRecord(b []byte, off int) (Record, bool) {
	r, ok, _ := recordAt(b, off, len(b))
	return r, ok
}

func recordAt(b []byte, off, end int) (Record, bool, int) {
	if end > len(b) {
		end = len(b)
	}
	if off < 0 || off+8 > end {
		return Record{}, false, 0
	}
	vi := binary.LittleEndian.Uint16(b[off:])
	typ := binary.LittleEndian.Uint16(b[off+2:])
	ln := int(binary.LittleEndian.Uint32(b[off+4:]))
	if ln < 0 || ln > end-off-8 {
		return Record{}, false, 0
	}
	return Record{
		Off:     off,
		Ver:     int(vi & 0xF),
		Inst:    int(vi >> 4),
		Type:    typ,
		Payload: b[off+8 : off+8+ln],
	}, true, 8 + ln
}

// Children returns all direct child records in b.
func Children(b []byte) []Record {
	var out []Record
	off := 0
	for off+8 <= len(b) {
		r, ok, ln := recordAt(b, off, len(b))
		if !ok {
			break
		}
		out = append(out, r)
		off += ln
	}
	return out
}

// Walk traverses all descendant records in b depth-first (recursing into container payloads, depth capped).
func Walk(b []byte, fn func(Record)) {
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		if depth > 32 {
			return
		}
		off := 0
		for off+8 <= len(b) {
			r, ok, ln := recordAt(b, off, len(b))
			if !ok {
				return
			}
			fn(r)
			if r.Ver == ContainerVersion {
				walk(r.Payload, depth+1)
			}
			off += ln
		}
	}
	walk(b, 0)
}

// FOPTProps returns the simple properties of FOPT/Tertiary FOPT; later occurrences override earlier ones.
func FOPTProps(r Record) map[int]int {
	props := map[int]int{}
	n := r.Inst
	if n > len(r.Payload)/6 {
		n = len(r.Payload) / 6
	}
	for i := 0; i < n; i++ {
		p := r.Payload[i*6:]
		opid := int(binary.LittleEndian.Uint16(p)) & 0x3FFF
		val := binary.LittleEndian.Uint32(p[2:])
		props[opid] = int(val)
	}
	return props
}

// ShapeProps merges the simple properties of the direct-child FOPT (primary/tertiary) records of an SpContainer.
func ShapeProps(container []byte) map[int]int {
	props := map[int]int{}
	for _, c := range Children(container) {
		if c.Type == RecordFOPT || c.Type == RecordTertiaryFOPT {
			for k, v := range FOPTProps(c) {
				props[k] = v
			}
		}
	}
	return props
}

// Image is a raw image decoded from BLIP/FBSE.
type Image struct {
	Data      []byte
	Ext       string // jpg/png/bmp/tiff/emf/wmf
	MIME      string
	WidthEMU  int32
	HeightEMU int32
}

// bitmapPayload skips the BLIP UID and tag and returns the raw bitmap payload.
func bitmapPayload(body []byte, inst int) ([]byte, bool) {
	skip := 16 + 1
	if inst == 0x46B || inst == 0x6E3 || inst == 0x6E1 || inst == 0x7A9 {
		skip = 32 + 1
	}
	if skip >= len(body) {
		return nil, false
	}
	return body[skip:], true
}

// ensureBMPHeader prepends a BMP file header to a raw DIB; returns d unchanged if it cannot be inferred.
func ensureBMPHeader(d []byte) []byte {
	if len(d) < 4 || (d[0] == 'B' && d[1] == 'M') {
		return d
	}
	headerSize := int(binary.LittleEndian.Uint32(d))
	if headerSize < 12 || headerSize > len(d) {
		return d
	}
	paletteBytes := 0
	if headerSize >= 40 && len(d) >= 36 {
		bitCount := int(binary.LittleEndian.Uint16(d[14:]))
		colorsUsed := int(binary.LittleEndian.Uint32(d[32:]))
		colors := colorsUsed
		if colors == 0 && bitCount <= 8 {
			colors = 1 << bitCount
		}
		paletteBytes = colors * 4
	}
	pixelOffset := 14 + headerSize + paletteBytes
	if pixelOffset > 14+len(d) {
		pixelOffset = 14 + len(d)
	}
	out := make([]byte, 14+len(d))
	copy(out, "BM")
	binary.LittleEndian.PutUint32(out[2:], uint32(14+len(d)))
	binary.LittleEndian.PutUint32(out[10:], uint32(pixelOffset))
	copy(out[14:], d)
	return out
}

// inflateBounded tries raw deflate and zlib window decompression with a bounded output size.
func inflateBounded(payload []byte) ([]byte, bool) {
	try := func(newReader func(io.Reader) (io.ReadCloser, error)) ([]byte, bool) {
		zr, err := newReader(bytes.NewReader(payload))
		if err != nil {
			return nil, false
		}
		defer zr.Close()
		data, err := io.ReadAll(io.LimitReader(zr, maxImageBytes+1))
		if err != nil || len(data) > maxImageBytes || len(data) == 0 {
			return nil, false
		}
		return data, true
	}
	if d, ok := try(func(r io.Reader) (io.ReadCloser, error) { return flate.NewReader(r), nil }); ok {
		return d, true
	}
	return try(func(r io.Reader) (io.ReadCloser, error) { return zlib.NewReader(r) })
}

// DecodeBLIP decodes common bitmap and EMF/WMF BLIP records.
func DecodeBLIP(r Record) (Image, bool) {
	switch r.Type {
	case RecordBLIPJPEG, RecordBLIPPNG, RecordBLIPDIB, RecordBLIPTIFF:
		data, ok := bitmapPayload(r.Payload, r.Inst)
		if !ok || len(data) > maxImageBytes {
			return Image{}, false
		}
		switch r.Type {
		case RecordBLIPJPEG:
			return Image{Data: data, Ext: "jpg", MIME: "image/jpeg"}, true
		case RecordBLIPPNG:
			return Image{Data: data, Ext: "png", MIME: "image/png"}, true
		case RecordBLIPTIFF:
			return Image{Data: data, Ext: "tiff", MIME: "image/tiff"}, true
		}
		return Image{Data: ensureBMPHeader(data), Ext: "bmp", MIME: "image/bmp"}, true
	case RecordBLIPEMF, RecordBLIPWMF:
		doubled := (r.Type == RecordBLIPEMF && r.Inst == 0x3D5) || (r.Type == RecordBLIPWMF && r.Inst == 0x217)
		headerOffset := 16
		if doubled {
			headerOffset = 32
		}
		if len(r.Payload) < headerOffset+34 {
			return Image{}, false
		}
		h := r.Payload[headerOffset:]
		img := Image{
			WidthEMU:  int32(binary.LittleEndian.Uint32(h[20:])),
			HeightEMU: int32(binary.LittleEndian.Uint32(h[24:])),
		}
		compressedSize := int(binary.LittleEndian.Uint32(h[28:]))
		compression := h[32]
		start := headerOffset + 34
		if compressedSize < 0 || start+compressedSize > len(r.Payload) {
			compressedSize = len(r.Payload) - start
		}
		payload := r.Payload[start : start+compressedSize]
		if compression == 0 {
			data, ok := inflateBounded(payload)
			if !ok {
				return Image{}, false
			}
			img.Data = data
		} else {
			if len(payload) > maxImageBytes {
				return Image{}, false
			}
			img.Data = payload
		}
		if r.Type == RecordBLIPEMF {
			img.Ext, img.MIME = "emf", "image/emf"
		} else {
			img.Ext, img.MIME = "wmf", "image/x-wmf"
		}
		return img, true
	}
	return Image{}, false
}

// DecodeBSE recovers an image from the embedded or delayed BLIP in an FBSE
// body: first tries the record embedded in the body (after the name-length
// byte body[33]), then falls back to the record in delayStream at the delayed
// offset.
func DecodeBSE(body []byte, delayStream []byte) (Image, bool) {
	if len(body) < 36 {
		return Image{}, false
	}
	nameLen := int(body[33])
	innerOff := 36 + nameLen
	if innerOff < len(body) {
		if r, ok := ReadRecord(body, innerOff); ok {
			if img, ok := DecodeBLIP(r); ok {
				return img, true
			}
		}
	}
	if len(delayStream) > 0 {
		size := int(binary.LittleEndian.Uint32(body[20:]))
		refs := binary.LittleEndian.Uint32(body[24:])
		off := int(binary.LittleEndian.Uint32(body[28:]))
		if refs != 0 && off != -1 && off >= 0 && size >= 0 && off < len(delayStream) {
			delayEnd := off + size
			if delayEnd > len(delayStream) || delayEnd < off {
				delayEnd = len(delayStream)
			}
			if r, ok, _ := recordAt(delayStream, off, delayEnd); ok {
				if img, ok := DecodeBLIP(r); ok {
					return img, true
				}
			}
		}
	}
	return Image{}, false
}

// FirstBLIP returns the first decodable image (BSE or BLIP) in an OfficeArt
// buffer in depth-first order. delayStream is used for delayed BSE storage and
// may be nil.
func FirstBLIP(art []byte, delayStream []byte) (Image, bool) {
	var out Image
	found := false
	Walk(art, func(r Record) {
		if found {
			return
		}
		if r.Type == RecordBSE {
			if img, ok := DecodeBSE(r.Payload, delayStream); ok {
				out, found = img, true
				return
			}
		}
		if img, ok := DecodeBLIP(r); ok {
			out, found = img, true
		}
	})
	return out, found
}

// Shape is the basic shape info extracted from an SpContainer (shared
// convention for DOC floating images and PPT: FSP shape id, FOPT pib and
// hidden flag).
type Shape struct {
	ID      int
	HasID   bool
	Pib     int
	HasPib  bool
	Hidden  bool
	Type    int // FSP instance value (MSOSPT shape type)
	Payload []byte
}

// ShapeFromContainer parses a single SpContainer record (container is the container body).
func ShapeFromContainer(container []byte) (Shape, bool) {
	var sh Shape
	found := false
	for _, c := range Children(container) {
		switch c.Type {
		case RecordFSP:
			sh.Type = c.Inst
			if len(c.Payload) >= 4 {
				sh.ID = int(binary.LittleEndian.Uint32(c.Payload))
				sh.HasID = true
			}
			found = true
		case RecordFOPT, RecordTertiaryFOPT:
			props := FOPTProps(c)
			if v, ok := props[FOPTPib]; ok {
				sh.Pib = v
				sh.HasPib = true
			}
			flags := props[FOPTGroupShape]
			if flags&0x0002 != 0 && flags&0x0002_0000 != 0 {
				sh.Hidden = true
			}
			found = true
		}
	}
	sh.Payload = container
	return sh, found
}
