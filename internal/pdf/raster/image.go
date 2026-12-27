package raster

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math"

	jp2fallback "github.com/d-fuji/jpeg2000"
	jp2primary "github.com/mrjoshuak/go-jpeg2000"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

type csKind int

const (
	csGray csKind = iota
	csRGB
	csCMYK
	csIndexed
	csLab
	csPattern
	csSeparation
	csDeviceN
)

// colorSpace is the color space parsed for image/color operators.
type colorSpace struct {
	kind    csKind
	base    csKind      // base color space of Indexed
	comps   int         // components per pixel (1 for Indexed)
	hival   int         // Indexed high value
	palette []byte      // Indexed lookup table
	palStep int         // Indexed bytes per palette entry
	sub     *colorSpace // base color space of Pattern / alternate of Separation/DeviceN
	tint    shadeFunc   // Separation/DeviceN tint transform (nil: gray fallback)
	cal     *calSpace   // calibrated (CIE-based) or ICC matrix/TRC transform; nil: device semantics
}

// decodedImage is decoded image pixels (straight RGBA) or a stencil mask.
type decodedImage struct {
	w, h    int
	pix     []uint8 // straight RGBA, length w*h*4 (nil for stencil)
	mask    []uint8 // stencil: 255 means paint with current fill color (ImageMask semantics applied)
	stencil bool
}

// resolve dereferences.
func (r *renderer) resolve(v syntax.Object) syntax.Object { return r.pdf.Resolve(v) }

func numOf(v syntax.Object) (float64, bool) {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t), true
	case syntax.Real:
		return float64(t), true
	}
	return 0, false
}

func nameOf(v syntax.Object) string {
	if n, ok := v.(syntax.Name); ok {
		return string(n)
	}
	return ""
}

// parseColorSpace parses a color space: names resolve via the resource
// dictionary /ColorSpace; arrays support ICCBased/CalGray/CalRGB/Lab/Indexed/Separation/DeviceN/Pattern.
func (r *renderer) parseColorSpace(obj syntax.Object) colorSpace {
	return r.parseColorSpaceDepth(obj, 0)
}

func (r *renderer) parseColorSpaceDepth(obj syntax.Object, depth int) colorSpace {
	if depth > 8 {
		return colorSpace{kind: csGray, comps: 1}
	}
	obj = r.resolve(obj)
	switch t := obj.(type) {
	case syntax.Name:
		switch string(t) {
		case "DeviceGray", "G", "CalGray":
			return colorSpace{kind: csGray, comps: 1}
		case "DeviceRGB", "RGB", "CalRGB":
			return colorSpace{kind: csRGB, comps: 3}
		case "Lab":
			return colorSpace{kind: csLab, comps: 3}
		case "DeviceCMYK", "CMYK":
			return colorSpace{kind: csCMYK, comps: 4}
		case "Pattern":
			return colorSpace{kind: csPattern, comps: 0}
		default:
			if r.res != nil {
				if raw := r.res.lookup("ColorSpace", string(t)); raw != nil {
					return r.parseColorSpaceDepth(raw, depth+1)
				}
			}
			return colorSpace{kind: csGray, comps: 1}
		}
	case syntax.Array:
		if len(t) == 0 {
			return colorSpace{kind: csGray, comps: 1}
		}
		switch nameOf(r.resolve(t[0])) {
		case "ICCBased":
			if len(t) >= 2 {
				if stm, ok := r.resolve(t[1]).(*syntax.Stream); ok {
					n := int(intOf(r.resolve(stm.Dict.Get("N"))))
					// Matrix/TRC profiles convert through the ICC transform;
					// other classes keep the component-count fallback.
					if cal, ok := r.calFromICC(stm, n); ok {
						if n == 1 {
							return colorSpace{kind: csGray, comps: 1, cal: cal}
						}
						return colorSpace{kind: csRGB, comps: 3, cal: cal}
					}
					switch n {
					case 1:
						return colorSpace{kind: csGray, comps: 1}
					case 3:
						return colorSpace{kind: csRGB, comps: 3}
					case 4:
						return colorSpace{kind: csCMYK, comps: 4}
					}
				}
			}
			return colorSpace{kind: csRGB, comps: 3}
		case "CalGray", "G":
			if len(t) >= 2 {
				if d, ok := r.resolve(t[1]).(*syntax.Dict); ok {
					if cal := r.calGrayFromDict(d); cal != nil {
						return colorSpace{kind: csGray, comps: 1, cal: cal}
					}
				}
			}
			return colorSpace{kind: csGray, comps: 1}
		case "CalRGB", "RGB":
			if len(t) >= 2 {
				if d, ok := r.resolve(t[1]).(*syntax.Dict); ok {
					if cal := r.calRGBFromDict(d); cal != nil {
						return colorSpace{kind: csRGB, comps: 3, cal: cal}
					}
				}
			}
			return colorSpace{kind: csRGB, comps: 3}
		case "Lab":
			if len(t) >= 2 {
				if d, ok := r.resolve(t[1]).(*syntax.Dict); ok {
					if cal := r.calLabFromDict(d); cal != nil {
						return colorSpace{kind: csLab, comps: 3, cal: cal}
					}
				}
			}
			return colorSpace{kind: csLab, comps: 3}
		case "Indexed", "I":
			cs := colorSpace{kind: csIndexed, comps: 1}
			if len(t) < 4 {
				return cs
			}
			base := r.parseColorSpaceDepth(t[1], depth+1)
			cs.base = base.kind
			cs.cal = base.cal // palette entries are colors in the base space
			cs.hival = int(intOf(r.resolve(t[2])))
			if cs.hival < 0 || cs.hival > 255 {
				cs.hival = 255
			}
			switch base.kind {
			case csGray:
				cs.palStep = 1
			case csCMYK:
				cs.palStep = 4
			case csSeparation, csDeviceN:
				// Palette entries are colors in the base space: Separation/DeviceN
				// carry them in the alternate space's component count.
				cs.palStep = base.comps
			default:
				cs.palStep = 3
			}
			if stm, ok := r.resolve(t[3]).(*syntax.Stream); ok {
				cs.palette = r.pdf.ReadStreamData(stm)
			} else if s, ok := r.resolve(t[3]).(syntax.String); ok {
				cs.palette = []byte(s)
			}
			return cs
		case "Separation":
			// ISO 32000 8.6.6.6: tint values transform through the tint function
			// into the alternate space; without a usable function, gray fallback
			// (legacy behavior).
			if len(t) >= 4 {
				alt := r.parseColorSpaceDepth(t[2], depth+1)
				fn, err := r.parseFunction(r.resolve(t[3]), depth+1)
				if err == nil && fn != nil {
					return colorSpace{kind: csSeparation, comps: 1, sub: &alt, tint: fn}
				}
			}
			return colorSpace{kind: csGray, comps: 1}
		case "DeviceN":
			if len(t) >= 4 {
				if arr, ok := r.resolve(t[1]).(syntax.Array); ok && len(arr) > 0 {
					alt := r.parseColorSpaceDepth(t[2], depth+1)
					if fn, err := r.parseFunction(r.resolve(t[3]), depth+1); err == nil && fn != nil {
						return colorSpace{kind: csDeviceN, comps: len(arr), sub: &alt, tint: fn}
					}
				}
			}
			if len(t) >= 2 {
				if arr, ok := r.resolve(t[1]).(syntax.Array); ok && len(arr) > 0 {
					if len(arr) == 1 {
						return colorSpace{kind: csGray, comps: 1}
					}
					return colorSpace{kind: csRGB, comps: len(arr)}
				}
			}
			return colorSpace{kind: csGray, comps: 1}
		case "Pattern":
			if len(t) >= 2 {
				base := r.parseColorSpaceDepth(t[1], depth+1)
				return colorSpace{kind: csPattern, comps: base.comps, sub: &base, cal: base.cal}
			}
			return colorSpace{kind: csPattern, comps: 0}
		case "DeviceGray", "DeviceRGB", "DeviceCMYK":
			return colorSpace{kind: csGray, comps: 1}
		}
	}
	return colorSpace{kind: csGray, comps: 1}
}

func intOf(v syntax.Object) int64 {
	switch t := v.(type) {
	case syntax.Int:
		return int64(t)
	case syntax.Real:
		return int64(t)
	}
	return 0
}

// filterHasDCT reports whether the dictionary's filter chain contains DCTDecode.
func (r *renderer) filterHasDCT(dict *syntax.Dict) bool {
	switch f := r.resolve(dict.Get("Filter")).(type) {
	case syntax.Name:
		return string(f) == "DCTDecode" || string(f) == "DCT"
	case syntax.Array:
		for _, x := range f {
			if n := nameOf(r.resolve(x)); n == "DCTDecode" || n == "DCT" {
				return true
			}
		}
	}
	return false
}

// filterHasJPX reports whether the filter chain contains JPXDecode (JPEG 2000 data passes through to this layer).
func (r *renderer) filterHasJPX(dict *syntax.Dict) bool {
	switch f := r.resolve(dict.Get("Filter")).(type) {
	case syntax.Name:
		return string(f) == "JPXDecode" || string(f) == "JPX"
	case syntax.Array:
		for _, x := range f {
			if n := nameOf(r.resolve(x)); n == "JPXDecode" || n == "JPX" {
				return true
			}
		}
	}
	return false
}

// decodeJPXImage decodes JPEG 2000 data: mrjoshuak/go-jpeg2000 is primary
// (covers color spaces/sub-sampling/JP2 and raw codestreams); multi-component
// combinations it does not support fall back to d-fuji/jpeg2000. Pathological
// dimensions are rejected against maxPixels before decoding.
func decodeJPXImage(data []byte, maxPixels int) (img image.Image, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			img, err = nil, errors.New("image: JPX decode panic")
		}
	}()
	if md, e := jp2primary.DecodeMetadata(bytes.NewReader(data)); e == nil && md != nil {
		if md.Width <= 0 || md.Height <= 0 {
			return nil, errors.New("image: invalid JPX dimensions")
		}
		if int64(md.Width)*int64(md.Height) > int64(maxPixels) {
			// Oversized JPX: prefer reduced-resolution decoding (skipping some
			// wavelet levels) to fit the pixel cap; the OCR consumer can scale it
			// up when drawing, avoiding rejecting the whole image or blowing up memory.
			w, h := md.Width, md.Height
			reduce := 0
			for int64(w)*int64(h) > int64(maxPixels) && reduce < 16 {
				reduce++
				w = (w + 1) / 2
				h = (h + 1) / 2
			}
			if int64(w)*int64(h) <= int64(maxPixels) {
				if im, e2 := jp2primary.DecodeConfig(bytes.NewReader(data), &jp2primary.Config{ReduceResolution: reduce}); e2 == nil {
					b := im.Bounds()
					if b.Dx() > 0 && b.Dy() > 0 && int64(b.Dx())*int64(b.Dy()) <= int64(maxPixels) {
						return im, nil
					}
				}
			}
			return nil, errors.New("image: JPX dimensions exceed cap")
		}
	}
	if im, e := jp2primary.Decode(bytes.NewReader(data)); e == nil {
		b := im.Bounds()
		if int64(b.Dx())*int64(b.Dy()) > int64(maxPixels) {
			return nil, errors.New("image: JPX dimensions exceed cap")
		}
		return im, nil
	} else {
		err = e
	}
	if cfg, e := jp2fallback.DecodeConfig(bytes.NewReader(data)); e == nil {
		if int64(cfg.Width)*int64(cfg.Height) > int64(maxPixels) {
			return nil, errors.New("image: JPX dimensions exceed cap")
		}
	}
	if im, e := jp2fallback.Decode(bytes.NewReader(data)); e == nil {
		return im, nil
	}
	return nil, err
}

// decodeJPEG decodes DCT data; truncated JPEGs missing EOI (ffd9) are tolerated by appending it and retrying.
func decodeJPEG(data []byte) (image.Image, error) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err == nil {
		return img, nil
	}
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xd8 &&
		!(len(data) >= 2 && data[len(data)-2] == 0xff && data[len(data)-1] == 0xd9) {
		buf := make([]byte, len(data)+2)
		copy(buf, data)
		buf[len(data)], buf[len(data)+1] = 0xff, 0xd9
		if img2, err2 := jpeg.Decode(bytes.NewReader(buf)); err2 == nil {
			return img2, nil
		}
	}
	return nil, err
}

// applyJPXAlpha handles /SMaskInData (0/default ignores alpha; 1 straight
// alpha; 2 premultiplied color with /Matte (default black), requiring
// un-premultiplication to restore straight color).
func applyJPXAlpha(pix []uint8, smaskInData int, matte []float64) {
	if smaskInData != 1 && smaskInData != 2 {
		for i := 3; i < len(pix); i += 4 {
			pix[i] = 255
		}
		return
	}
	if smaskInData == 1 {
		return
	}
	mr, mg, mb := 0.0, 0.0, 0.0
	if len(matte) >= 3 {
		mr, mg, mb = matte[0], matte[1], matte[2]
	} else if len(matte) == 1 {
		mr, mg, mb = matte[0], matte[0], matte[0]
	}
	unpre := func(v uint8, alpha, m float64) uint8 {
		c := (float64(v)/255 - (1-alpha)*m) / alpha
		if c < 0 {
			return 0
		}
		if c > 1 {
			return 255
		}
		return uint8(c*255 + 0.5)
	}
	for i := 0; i+3 < len(pix); i += 4 {
		alpha := float64(pix[i+3]) / 255
		if alpha <= 0 {
			pix[i], pix[i+1], pix[i+2], pix[i+3] = 0, 0, 0, 0
			continue
		}
		pix[i] = unpre(pix[i], alpha, mr)
		pix[i+1] = unpre(pix[i+1], alpha, mg)
		pix[i+2] = unpre(pix[i+2], alpha, mb)
	}
}

// jpxDeviceNTint detects when /ColorSpace is a DeviceN / Separation array,
// parsing the name count and tint transform function (returns fn/alternate
// color space/expected input component count).
func (r *renderer) jpxDeviceNTint(dict *syntax.Dict) (shadeFunc, colorSpace, int, bool) {
	arr, ok := r.resolve(dict.Get("ColorSpace")).(syntax.Array)
	if !ok || len(arr) < 4 {
		return nil, colorSpace{}, 0, false
	}
	kind := nameOf(r.resolve(arr[0]))
	var comps int
	switch kind {
	case "DeviceN":
		names, _ := r.resolve(arr[1]).(syntax.Array)
		comps = len(names)
	case "Separation":
		comps = 1
	default:
		return nil, colorSpace{}, 0, false
	}
	if comps == 0 {
		return nil, colorSpace{}, 0, false
	}
	fn, err := r.parseFunction(arr[3], 0)
	if err != nil || fn == nil {
		return nil, colorSpace{}, 0, false
	}
	alt := r.parseColorSpaceDepth(arr[2], 0)
	return fn, alt, comps, true
}

// decodeJPXDeviceN decodes DeviceN/Separation images via the JPX library's
// float component interface (supports arbitrary component counts), converting
// each pixel to the alternate color space via the tint transform function.
func (r *renderer) decodeJPXDeviceN(data []byte, fn shadeFunc, alt colorSpace, expected int) (img *decodedImage, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			img, err = nil, errors.New("image: JPX float decode panic")
		}
	}()
	if md, e := jp2primary.DecodeMetadata(bytes.NewReader(data)); e == nil && md != nil {
		if md.Width <= 0 || md.Height <= 0 || int64(md.Width)*int64(md.Height) > int64(r.maxPixels) {
			return nil, errors.New("image: JPX dimensions exceed cap")
		}
	}
	fi, e := jp2primary.DecodeFloat(bytes.NewReader(data))
	if e != nil || fi == nil {
		if e == nil {
			e = errors.New("image: JPX float decode failed")
		}
		return nil, e
	}
	planes := fi.Components
	if len(planes) != expected || fi.Width <= 0 || fi.Height <= 0 {
		return nil, errors.New("image: JPX component count does not match color space")
	}
	w, h := fi.Width, fi.Height
	if int64(w)*int64(h) > int64(r.maxPixels) {
		return nil, errors.New("image: pixel count exceeds cap")
	}
	bitDepth := fi.BitDepth
	if bitDepth <= 0 || bitDepth > 31 {
		bitDepth = 8
	}
	maxVal := float64((int64(1) << uint(bitDepth)) - 1)
	inBuf := make([]float64, expected)
	outN := r.outComps(alt)
	outBuf := make([]float64, outN)
	pix := make([]uint8, w*h*4)
	for i := 0; i < w*h; i++ {
		for c := 0; c < expected; c++ {
			if i < len(planes[c]) {
				inBuf[c] = clamp01(float64(planes[c][i]) / maxVal)
			} else {
				inBuf[c] = 0
			}
		}
		for c := range outBuf {
			outBuf[c] = 0
		}
		fn.eval(inBuf, outBuf)
		col := csValsToRGB(alt, outBuf)
		pix[i*4], pix[i*4+1], pix[i*4+2], pix[i*4+3] = col.r, col.g, col.b, 255
	}
	return &decodedImage{w: w, h: h, pix: pix}, nil
}

// decodeImage decodes an image dictionary + filter-decoded data (or raw
// encoded data) into pixels. When encoded is true the data has not gone
// through the filter chain yet (inline images).
func (r *renderer) decodeImage(dict *syntax.Dict, data []byte, encoded bool) (*decodedImage, error) {
	if dict == nil {
		return nil, errors.New("image: empty dictionary")
	}
	w := int(intOf(r.resolve(dict.Get("Width"))))
	h := int(intOf(r.resolve(dict.Get("Height"))))
	if w <= 0 || h <= 0 || w > 1<<20 || h > 1<<20 {
		return nil, errors.New("image: invalid dimensions")
	}
	// JPX over-limit is handled by decoder resolution reduction; other bitmaps are still rejected by the pixel cap.
	if int64(w)*int64(h) > int64(r.maxPixels) && !r.filterHasJPX(dict) {
		return nil, errors.New("image: pixel count exceeds cap")
	}
	if encoded {
		data = syntax.DecodeFilterData(data, dict, r.resolve, r.limits)
	}
	if len(data) == 0 {
		return nil, errors.New("image: empty data")
	}
	if truthy(r.resolve(dict.Get("ImageMask"))) {
		return r.decodeMaskData(dict, data, w, h, true)
	}
	bpc := int(intOf(r.resolve(dict.Get("BitsPerComponent"))))
	if bpc == 0 {
		bpc = 8
	}
	var out *decodedImage
	if r.filterHasDCT(dict) {
		img, err := decodeJPEG(data)
		if err != nil {
			return nil, err
		}
		pix, iw, ih := toStraightRGBA(img)
		out = &decodedImage{w: iw, h: ih, pix: pix}
	} else if r.filterHasJPX(dict) {
		if fn, alt, expected, ok := r.jpxDeviceNTint(dict); ok {
			dn, err := r.decodeJPXDeviceN(data, fn, alt, expected)
			if err != nil {
				return nil, err
			}
			out = dn
		} else {
			img, err := decodeJPXImage(data, r.maxPixels)
			if err != nil {
				return nil, err
			}
			pix, iw, ih := toStraightRGBA(img)
			smaskInData := int(intOf(r.resolve(dict.Get("SMaskInData"))))
			applyJPXAlpha(pix, smaskInData, r.floatArray(dict.Get("Matte")))
			out = &decodedImage{w: iw, h: ih, pix: pix}
		}
	} else {
		cs := r.parseColorSpace(dict.Get("ColorSpace"))
		if cs.kind == csIndexed && len(cs.palette) == 0 {
			return nil, errors.New("image: Indexed missing palette")
		}
		pix, err := decodeRawPixels(dict, r.resolve, w, h, bpc, cs, data)
		if err != nil {
			return nil, err
		}
		out = &decodedImage{w: w, h: h, pix: pix}
	}
	// /SMask soft mask (grayscale alpha) and /Mask (stencil mask or color key) overlay pixel alpha.
	if sm, ok := r.resolve(dict.Get("SMask")).(*syntax.Stream); ok {
		if alpha, err := r.decodeAlphaStream(sm, out.w, out.h); err == nil && alpha != nil {
			for i := 0; i < out.w*out.h; i++ {
				out.pix[i*4+3] = uint8(uint32(out.pix[i*4+3]) * uint32(alpha[i]) / 255)
			}
		}
	} else if mk := r.resolve(dict.Get("Mask")); mk != nil {
		switch m := mk.(type) {
		case *syntax.Stream:
			if alpha, err := r.decodeMaskStream(m, out.w, out.h); err == nil && alpha != nil {
				for i := 0; i < out.w*out.h; i++ {
					out.pix[i*4+3] = uint8(uint32(out.pix[i*4+3]) * uint32(alpha[i]) / 255)
				}
			}
		case syntax.Array:
			applyColorKeyMask(out, m, r.resolve, bpc, dict)
		}
	}
	return out, nil
}

// decodeMaskData decodes a 1bpp stencil image (ImageMask or Mask stream): 255
// in mask means paint/opaque. Default Decode [0 1]: sample 0 paints, 1 is transparent.
func (r *renderer) decodeMaskData(dict *syntax.Dict, data []byte, w, h int, paintSemantics bool) (*decodedImage, error) {
	isMask := truthy(r.resolve(dict.Get("ImageMask")))
	if !isMask {
		// Mask streams that are not ImageMask are treated as grayscale images (bpc may be >1)
		bpc := int(intOf(r.resolve(dict.Get("BitsPerComponent"))))
		if bpc == 0 {
			bpc = 8
		}
		cs := r.parseColorSpace(dict.Get("ColorSpace"))
		pix, err := decodeRawPixels(dict, r.resolve, w, h, bpc, cs, data)
		if err != nil {
			return nil, err
		}
		alpha := make([]uint8, w*h)
		for i := range alpha {
			alpha[i] = pix[i*4]
		}
		return &decodedImage{w: w, h: h, pix: pix, mask: alpha}, nil
	}
	rowBytes := (w + 7) / 8
	if len(data) < rowBytes*h {
		return nil, errors.New("image: stencil data too short")
	}
	inverse := false
	if arr, ok := r.resolve(dict.Get("Decode")).(syntax.Array); ok && len(arr) >= 2 {
		if v, _ := numOf(r.resolve(arr[0])); v > 0 {
			inverse = true
		}
	}
	mask := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		row := data[y*rowBytes:]
		for x := 0; x < w; x++ {
			bit := (row[x/8] >> (7 - uint(x%8))) & 1
			paint := (bit == 0) != inverse
			if paint == paintSemantics {
				mask[y*w+x] = 255
			}
		}
	}
	return &decodedImage{w: w, h: h, mask: mask, stencil: true}, nil
}

// decodeMaskStream decodes a /Mask stream as alpha (255 opaque): stencil masks
// follow ImageMask semantics (sample 0 opaque), grayscale masks take luminance.
func (r *renderer) decodeMaskStream(stm *syntax.Stream, w, h int) ([]uint8, error) {
	// Mask dimensions may be smaller than the image: scale by sampling to the image size.
	mw := int(intOf(r.resolve(stm.Dict.Get("Width"))))
	mh := int(intOf(r.resolve(stm.Dict.Get("Height"))))
	if mw <= 0 || mh <= 0 {
		mw, mh = w, h
	}
	if int64(mw)*int64(mh) > int64(r.maxPixels) {
		return nil, errors.New("image: mask dimensions exceed cap")
	}
	data := r.pdf.ReadStreamData(stm)
	if len(data) == 0 {
		return nil, errors.New("image: empty mask data")
	}
	isMask := truthy(r.resolve(stm.Dict.Get("ImageMask")))
	var src []uint8
	if isMask {
		dm, err := r.decodeMaskData(stm.Dict, data, mw, mh, true)
		if err != nil {
			return nil, err
		}
		src = dm.mask
	} else {
		bpc := int(intOf(r.resolve(stm.Dict.Get("BitsPerComponent"))))
		if bpc == 0 {
			bpc = 8
		}
		cs := r.parseColorSpace(stm.Dict.Get("ColorSpace"))
		if r.filterHasDCT(stm.Dict) {
			img, err := decodeJPEG(data)
			if err != nil {
				return nil, err
			}
			pix, iw, ih := toStraightRGBA(img)
			mw, mh = iw, ih
			src = make([]uint8, iw*ih)
			for i := range src {
				src[i] = pix[i*4]
			}
		} else {
			pix, err := decodeRawPixels(stm.Dict, r.resolve, mw, mh, bpc, cs, data)
			if err != nil {
				return nil, err
			}
			src = make([]uint8, mw*mh)
			for i := range src {
				src[i] = pix[i*4]
			}
		}
	}
	if mw == w && mh == h {
		return src, nil
	}
	// Nearest-neighbor scale to image dimensions
	out := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		sy := y * mh / h
		for x := 0; x < w; x++ {
			sx := x * mw / w
			out[y*w+x] = src[sy*mw+sx]
		}
	}
	return out, nil
}

// decodeAlphaStream decodes an /SMask stream (grayscale) to the target dimensions.
func (r *renderer) decodeAlphaStream(stm *syntax.Stream, w, h int) ([]uint8, error) {
	return r.decodeMaskStream(stm, w, h)
}

// decodeRawPixels decodes non-DCT bitmaps into straight RGBA.
func decodeRawPixels(dict *syntax.Dict, resolve func(syntax.Object) syntax.Object, w, h, bpc int, cs colorSpace, data []byte) ([]uint8, error) {
	if bpc != 1 && bpc != 2 && bpc != 4 && bpc != 8 && bpc != 16 {
		return nil, errors.New("image: unsupported bit depth")
	}
	comps := cs.comps
	if comps <= 0 {
		comps = 1
	}
	rowBits := w * comps * bpc
	rowBytes := (rowBits + 7) / 8
	if len(data) < rowBytes*h {
		return nil, errors.New("image: bitmap data too short")
	}
	var decodeArr []float64
	if arr, ok := resolve(dict.Get("Decode")).(syntax.Array); ok {
		for _, item := range arr {
			if v, ok := numOf(resolve(item)); ok {
				decodeArr = append(decodeArr, v)
			} else {
				decodeArr = append(decodeArr, 0)
			}
		}
	}
	maxSample := float64(int64(1)<<uint(bpc)) - 1
	norm := func(sample uint32, comp int) float64 {
		dmin, dmax := 0.0, maxSample
		if len(decodeArr) >= 2*(comp+1) {
			dmin, dmax = decodeArr[2*comp], decodeArr[2*comp+1]
		}
		if dmax == dmin {
			if sample == 0 {
				return 0
			}
			return 1
		}
		v := (float64(sample) - dmin) / (dmax - dmin)
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return v
	}
	pix := make([]uint8, w*h*4)
	rowData := func(y int) []byte {
		start := y * rowBytes
		return data[start : start+rowBytes]
	}
	readComponents := func(row []byte, x int, out []uint32) {
		total := len(out)
		bitStart := x * total * bpc
		for c := 0; c < total; c++ {
			bp := bitStart + c*bpc
			switch bpc {
			case 8:
				out[c] = uint32(row[bp/8])
			case 16:
				i := bp / 8
				out[c] = uint32(row[i])<<8 | uint32(row[i+1])
			default:
				v := uint32(0)
				for k := 0; k < bpc; k++ {
					pos := bp + k
					bit := (row[pos/8] >> (7 - uint(pos%8))) & 1
					v = v<<1 | uint32(bit)
				}
				out[c] = v
			}
		}
	}
	if comps > 8 {
		return nil, errors.New("image: too many components")
	}
	var samples [8]uint32
	for y := 0; y < h; y++ {
		row := rowData(y)
		for x := 0; x < w; x++ {
			readComponents(row, x, samples[:comps])
			o := (y*w + x) * 4
			switch cs.kind {
			case csIndexed:
				// Indexed: samples via Decode (default [0, 2^bpc-1]) directly give the index;
				// out-of-range clamps to hival (aligned with pdf.js decodeBuffer's isIndexed convention).
				dmin, dmax := 0.0, maxSample
				if len(decodeArr) >= 2 {
					dmin, dmax = decodeArr[0], decodeArr[1]
				}
				val := dmin + float64(samples[0])*(dmax-dmin)/maxSample
				idx := int(val + 0.5)
				if idx < 0 {
					idx = 0
				}
				if idx > cs.hival {
					idx = cs.hival
				}
				off := idx * cs.palStep
				if off+cs.palStep > len(cs.palette) {
					off = len(cs.palette) - cs.palStep
					if off < 0 {
						off = 0
					}
				}
				switch cs.base {
				case csGray:
					if cs.cal != nil {
						c := cs.cal.gray8(cs.palette[off])
						pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
					} else {
						g := cs.palette[off]
						pix[o], pix[o+1], pix[o+2] = g, g, g
					}
				case csCMYK:
					c, m, yy, k := cs.palette[off], cs.palette[off+1], cs.palette[off+2], cs.palette[off+3]
					pix[o], pix[o+1], pix[o+2] = cmykToRGB(c, m, yy, k)
				case csLab:
					c := labBaseToRGB(cs.cal, labBaseRange(cs.cal), cs.palette[off], cs.palette[off+1], cs.palette[off+2])
					pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
				default:
					if cs.cal != nil {
						c := cs.cal.rgb8(cs.palette[off], cs.palette[off+1], cs.palette[off+2])
						pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
					} else {
						pix[o], pix[o+1], pix[o+2] = cs.palette[off], cs.palette[off+1], cs.palette[off+2]
					}
				}
			case csGray:
				if cs.cal != nil {
					c := cs.cal.gray8(uint8(norm(samples[0], 0)*255 + 0.5))
					pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
				} else {
					g := uint8(norm(samples[0], 0)*255 + 0.5)
					pix[o], pix[o+1], pix[o+2] = g, g, g
				}
			case csLab:
				// Image samples map to natural units: L over [0,100] and a/b
				// over /Range (the ISO 32000 Lab Decode defaults); an explicit
				// /Decode array supplies its own range.
				lDef := labBaseRange(cs.cal)
				labNat := func(s uint32, c int) float64 {
					dmin, dmax := lDef[2*c], lDef[2*c+1]
					if len(decodeArr) >= 2*(c+1) {
						dmin, dmax = decodeArr[2*c], decodeArr[2*c+1]
					}
					if dmax == dmin {
						if s == 0 {
							return dmin
						}
						return dmax
					}
					return dmin + float64(s)*(dmax-dmin)/maxSample
				}
				if cs.cal != nil {
					c := cs.cal.labToRGB(labNat(samples[0], 0), labNat(samples[1], 1), labNat(samples[2], 2))
					pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
				} else {
					c := labToRGB(labNat(samples[0], 0), labNat(samples[1], 1), labNat(samples[2], 2))
					pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
				}
			case csCMYK:
				c := uint8(norm(samples[0], 0)*255 + 0.5)
				m := uint8(norm(samples[1], 1)*255 + 0.5)
				yy := uint8(norm(samples[2], 2)*255 + 0.5)
				k := uint8(norm(samples[3], 3)*255 + 0.5)
				pix[o], pix[o+1], pix[o+2] = cmykToRGB(c, m, yy, k)
			default: // csRGB
				if cs.cal != nil {
					c := cs.cal.rgb8(
						uint8(norm(samples[0], 0)*255+0.5),
						uint8(norm(samples[1], 1)*255+0.5),
						uint8(norm(samples[2], 2)*255+0.5))
					pix[o], pix[o+1], pix[o+2] = c.r, c.g, c.b
				} else {
					pix[o] = uint8(norm(samples[0], 0)*255 + 0.5)
					pix[o+1] = uint8(norm(samples[1], 1)*255 + 0.5)
					pix[o+2] = uint8(norm(samples[2], 2)*255 + 0.5)
				}
			}
			pix[o+3] = 255
		}
	}
	return pix, nil
}

// csValsToRGB converts color components (0..1 or Lab/Indexed natural units) to RGB per the color space.
func csValsToRGB(cs colorSpace, vals []float64) rgbColor {
	get := func(i int) float64 {
		if i < len(vals) {
			return vals[i]
		}
		return 0
	}
	switch cs.kind {
	case csGray:
		if cs.cal != nil {
			return cs.cal.gray8(uint8(clamp01(get(0))*255 + 0.5))
		}
		g := uint8(clamp01(get(0))*255 + 0.5)
		return rgbColor{g, g, g}
	case csRGB, csPattern:
		if cs.cal != nil {
			return cs.cal.rgb8(
				uint8(clamp01(get(0))*255+0.5),
				uint8(clamp01(get(1))*255+0.5),
				uint8(clamp01(get(2))*255+0.5))
		}
		return rgbColor{
			uint8(clamp01(get(0))*255 + 0.5),
			uint8(clamp01(get(1))*255 + 0.5),
			uint8(clamp01(get(2))*255 + 0.5),
		}
	case csCMYK:
		rr, gg, bb := cmykToRGB(
			uint8(clamp01(get(0))*255),
			uint8(clamp01(get(1))*255),
			uint8(clamp01(get(2))*255),
			uint8(clamp01(get(3))*255),
		)
		return rgbColor{rr, gg, bb}
	case csLab:
		if cs.cal != nil {
			return cs.cal.labToRGB(get(0), get(1), get(2))
		}
		return labToRGB(get(0), get(1), get(2))
	case csIndexed:
		idx := int(get(0) + 0.5)
		if idx < 0 {
			idx = 0
		}
		if idx > cs.hival {
			idx = cs.hival
		}
		off := idx * cs.palStep
		if cs.palStep <= 0 || off+cs.palStep > len(cs.palette) {
			if len(cs.palette) < cs.palStep {
				return rgbColor{}
			}
			off = len(cs.palette) - cs.palStep
		}
		switch cs.base {
		case csGray:
			if cs.cal != nil {
				return cs.cal.gray8(cs.palette[off])
			}
			g := cs.palette[off]
			return rgbColor{g, g, g}
		case csCMYK:
			rr, gg, bb := cmykToRGB(cs.palette[off], cs.palette[off+1], cs.palette[off+2], cs.palette[off+3])
			return rgbColor{rr, gg, bb}
		case csLab:
			// Palette bytes are 8-bit samples of the base Lab components
			// (L over [0,100], a/b over /Range; pdf.js LabCS getRgbBuffer
			// convention).
			lDef := labBaseRange(cs.cal)
			return labBaseToRGB(cs.cal, lDef, cs.palette[off], cs.palette[off+1], cs.palette[off+2])
		default:
			if cs.cal != nil {
				return cs.cal.rgb8(cs.palette[off], cs.palette[off+1], cs.palette[off+2])
			}
			return rgbColor{cs.palette[off], cs.palette[off+1], cs.palette[off+2]}
		}
	}
	return rgbColor{}
}

// labToRGB approximately converts CIELAB (D65, L 0-100, a/b -100..100) to sRGB.
func labToRGB(L, a, b float64) rgbColor {
	if L < 0 {
		L = 0
	}
	if L > 100 {
		L = 100
	}
	const (
		xn = 0.95047
		yn = 1.0
		zn = 1.08883
	)
	fy := (L + 16) / 116
	fx := fy + a/500
	fz := fy - b/200
	finv := func(t float64) float64 {
		if t > 6.0/29.0 {
			return t * t * t
		}
		return 3 * (6.0 / 29.0) * (6.0 / 29.0) * (t - 4.0/29.0)
	}
	X := xn * finv(fx)
	Y := yn * finv(fy)
	Z := zn * finv(fz)
	r := 3.2406*X - 1.5372*Y - 0.4986*Z
	g := -0.9689*X + 1.8758*Y + 0.0415*Z
	bl := 0.0557*X - 0.2040*Y + 1.0570*Z
	gamma := func(v float64) uint8 {
		if v <= 0.0031308 {
			v = 12.92 * v
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		return uint8(clamp01(v)*255 + 0.5)
	}
	return rgbColor{gamma(r), gamma(g), gamma(bl)}
}

func cmykToRGB(c, m, y, k uint8) (uint8, uint8, uint8) {
	r := (255 - uint16(c)) * (255 - uint16(k)) / 255
	g := (255 - uint16(m)) * (255 - uint16(k)) / 255
	b := (255 - uint16(y)) * (255 - uint16(k)) / 255
	return uint8(r), uint8(g), uint8(b)
}

// applyColorKeyMask applies a color key mask: transparent if any component sample falls within [min,max].
func applyColorKeyMask(img *decodedImage, mask syntax.Array, resolve func(syntax.Object) syntax.Object, bpc int, dict *syntax.Dict) {
	if len(mask) == 0 || len(mask)%2 != 0 {
		return
	}
	// Re-evaluate against raw samples: here pixel normalized values are approximated (common color keys are all 0/all 1 or 0..2^bpc-1).
	ranges := make([]float64, len(mask))
	for i, v := range mask {
		if f, ok := numOf(resolve(v)); ok {
			ranges[i] = f
		}
	}
	// Grayscale/color keys compare after 8-bit normalization to 0..255 (image decode already converted to 0..255).
	keyComps := len(mask) / 2
	if keyComps == 0 {
		return
	}
	for i := 0; i < img.w*img.h; i++ {
		// Only simple color keys on grayscale images are supported; otherwise do not clip (conservative).
		if keyComps != 1 {
			return
		}
		v := float64(img.pix[i*4])
		if v >= ranges[0] && v <= ranges[1] {
			img.pix[i*4+3] = 0
		}
	}
}

// toStraightRGBA converts a standard-library decoded image to straight RGBA (w*h*4).
func toStraightRGBA(img image.Image) ([]uint8, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]uint8, w*h*4)
	switch src := img.(type) {
	case *image.Gray:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				g := src.Pix[src.PixOffset(b.Min.X+x, b.Min.Y+y)]
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = g, g, g, 255
			}
		}
	case *image.YCbCr:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				yy := src.Y[src.YOffset(b.Min.X+x, b.Min.Y+y)]
				ci := src.COffset(b.Min.X+x, b.Min.Y+y)
				cb, cr := src.Cb[ci], src.Cr[ci]
				r, g, bl := color.YCbCrToRGB(yy, cb, cr)
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = r, g, bl, 255
			}
		}
	case *image.CMYK:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := src.PixOffset(b.Min.X+x, b.Min.Y+y)
				r, g, bl := cmykToRGB(src.Pix[off], src.Pix[off+1], src.Pix[off+2], src.Pix[off+3])
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = r, g, bl, 255
			}
		}
	case *image.RGBA:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := src.PixOffset(b.Min.X+x, b.Min.Y+y)
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = src.Pix[off], src.Pix[off+1], src.Pix[off+2], src.Pix[off+3]
			}
		}
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := src.PixOffset(b.Min.X+x, b.Min.Y+y)
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = src.Pix[off], src.Pix[off+1], src.Pix[off+2], src.Pix[off+3]
			}
		}
	default:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = c.R, c.G, c.B, c.A
			}
		}
	}
	return out, w, h
}

// drawImage draws a decoded image onto the unit square defined by the current CTM.
func (r *renderer) drawImage(img *decodedImage, ctm matrix, fill rgbColor, alpha float64, clip *clipMask, mode blendMode) {
	if img == nil || alpha <= 0 || img.w == 0 || img.h == 0 {
		return
	}
	unitToDev := mul(matrix{1, 0, 0, 1, 0, 0}, ctm)
	// Bounding box of the unit-square corners in device space
	corners := [4]point{}
	cs := [4][2]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for i, c := range cs {
		x, y := unitToDev.apply(c[0], c[1])
		corners[i] = point{x, y}
		minX, maxX = math.Min(minX, x), math.Max(maxX, x)
		minY, maxY = math.Min(minY, y), math.Max(maxY, y)
	}
	devToUnit, ok := unitToDev.invert()
	if !ok {
		return
	}
	x0 := clampInt(int(math.Floor(minX)), 0, r.cw)
	y0 := clampInt(int(math.Floor(minY)), 0, r.ch)
	x1 := clampInt(int(math.Ceil(maxX)), 0, r.cw)
	y1 := clampInt(int(math.Ceil(maxY)), 0, r.ch)
	if x1 <= x0 || y1 <= y0 {
		return
	}
	iw, ih := img.w, img.h
	// Nearest-neighbor for the 1:1 axis-aligned fast path (integer translation/scaling); bilinear otherwise.
	axisAligned := math.Abs(unitToDev[1]) < 1e-9 && math.Abs(unitToDev[2]) < 1e-9
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			u, v := devToUnit.apply(px, py)
			if u < 0 || u >= 1 || v < 0 || v >= 1 {
				if u < -1e-6 || u > 1+1e-6 || v < -1e-6 || v > 1+1e-6 {
					continue
				}
				u = math.Min(math.Max(u, 0), 1-1e-9)
				v = math.Min(math.Max(v, 0), 1-1e-9)
			}
			// Image pixel (0,0) is at the unit square's top-left (v=1)
			sx := u * float64(iw)
			sy := (1 - v) * float64(ih)
			if img.stencil {
				m := sampleMask(img.mask, iw, ih, sx, sy, !axisAligned)
				if m == 0 {
					continue
				}
				a := float64(m) / 255 * alpha
				if clip != nil {
					a *= float64(clip.a[y*clip.w+x]) / 255
				}
				r.canvas.blend(x, y, fill, a, mode)
				continue
			}
			var rr, gg, bb, aa uint8
			if !axisAligned {
				rr, gg, bb, aa = sampleBilinear(img.pix, iw, ih, sx, sy)
			} else {
				rr, gg, bb, aa = sampleNearest(img.pix, iw, ih, sx, sy)
			}
			if aa == 0 {
				continue
			}
			a := float64(aa) / 255 * alpha
			if clip != nil {
				a *= float64(clip.a[y*clip.w+x]) / 255
			}
			r.canvas.blend(x, y, rgbColor{rr, gg, bb}, a, mode)
		}
	}
}

func sampleMask(mask []uint8, w, h int, sx, sy float64, bilinear bool) uint8 {
	if bilinear {
		return sampleChannelBilinear(mask, w, h, sx, sy)
	}
	x := int(sx)
	y := int(sy)
	if x < 0 {
		x = 0
	}
	if x >= w {
		x = w - 1
	}
	if y < 0 {
		y = 0
	}
	if y >= h {
		y = h - 1
	}
	return mask[y*w+x]
}

func sampleChannelBilinear(data []uint8, w, h int, sx, sy float64) uint8 {
	// Sample at pixel center: sx is a continuous coordinate (0..w)
	fx := sx - 0.5
	fy := sy - 0.5
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	tx := fx - float64(x0)
	ty := fy - float64(y0)
	x1 := clampInt(x0+1, 0, w-1)
	y1 := clampInt(y0+1, 0, h-1)
	x0 = clampInt(x0, 0, w-1)
	y0 = clampInt(y0, 0, h-1)
	if tx < 0 {
		tx = 0
	}
	if ty < 0 {
		ty = 0
	}
	if tx > 1 {
		tx = 1
	}
	if ty > 1 {
		ty = 1
	}
	p00 := float64(data[y0*w+x0])
	p10 := float64(data[y0*w+x1])
	p01 := float64(data[y1*w+x0])
	p11 := float64(data[y1*w+x1])
	v := (p00*(1-tx)+p10*tx)*(1-ty) + (p01*(1-tx)+p11*tx)*ty
	if v < 0 {
		v = 0
	}
	if v > 255 {
		v = 255
	}
	return uint8(v + 0.5)
}

func sampleNearest(pix []uint8, w, h int, sx, sy float64) (uint8, uint8, uint8, uint8) {
	x := clampInt(int(sx), 0, w-1)
	y := clampInt(int(sy), 0, h-1)
	o := (y*w + x) * 4
	return pix[o], pix[o+1], pix[o+2], pix[o+3]
}

func sampleBilinear(pix []uint8, w, h int, sx, sy float64) (uint8, uint8, uint8, uint8) {
	fx := sx - 0.5
	fy := sy - 0.5
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	tx := fx - float64(x0)
	ty := fy - float64(y0)
	if tx < 0 {
		tx = 0
	}
	if ty < 0 {
		ty = 0
	}
	if tx > 1 {
		tx = 1
	}
	if ty > 1 {
		ty = 1
	}
	x1 := clampInt(x0+1, 0, w-1)
	y1 := clampInt(y0+1, 0, h-1)
	x0 = clampInt(x0, 0, w-1)
	y0 = clampInt(y0, 0, h-1)
	o00 := (y0*w + x0) * 4
	o10 := (y0*w + x1) * 4
	o01 := (y1*w + x0) * 4
	o11 := (y1*w + x1) * 4
	lerp2 := func(a, b, c, d int) uint8 {
		va := (float64(pix[a])*(1-tx)+float64(pix[b])*tx)*(1-ty) + (float64(pix[c])*(1-tx)+float64(pix[d])*tx)*ty
		if va < 0 {
			va = 0
		}
		if va > 255 {
			va = 255
		}
		return uint8(va + 0.5)
	}
	return lerp2(o00, o10, o01, o11), lerp2(o00+1, o10+1, o01+1, o11+1), lerp2(o00+2, o10+2, o01+2, o11+2), lerp2(o00+3, o10+3, o01+3, o11+3)
}
