package syntax

import (
	"bytes"

	"github.com/dkrisman/gobig2"
)

// jbig2Decode decodes a JBIG2Decode stream (PDF embedded segment stream, with
// optional JBIG2Globals). gobig2's packed page bitmap is MSB-first per row
// with source bit 1=ink/0=paper; PDF image samples under default Decode [0 1]
// use bit 0=black/1=white, so invert and emit row-aligned 1bpp data. Returns
// nil on decode failure or when output exceeds maxOut (callers skip the image).
func jbig2Decode(raw, globals []byte, maxOut int64) []byte {
	dec, err := gobig2.NewDecoderEmbedded(bytes.NewReader(raw), globals)
	if err != nil {
		return nil
	}
	pp, err := dec.DecodePacked()
	if err != nil {
		return nil
	}
	if pp.Width <= 0 || pp.Height <= 0 || pp.Stride <= 0 {
		return nil
	}
	rowBytes := (pp.Width + 7) / 8
	if pp.Stride < rowBytes {
		return nil
	}
	total := int64(rowBytes) * int64(pp.Height)
	if total <= 0 || total > maxOut {
		return nil
	}
	out := make([]byte, total)
	for y := 0; y < pp.Height; y++ {
		src := pp.Data[y*pp.Stride:]
		dst := out[y*rowBytes:]
		for x := 0; x < rowBytes; x++ {
			dst[x] = ^src[x]
		}
	}
	return out
}

// jbig2Globals returns the /JBIG2Globals object from /DecodeParms of the idx-th filter in the chain.
func jbig2Globals(dict *Dict, resolve func(Object) Object, idx int) Object {
	get := func(v Object) Object {
		if resolve != nil {
			return resolve(v)
		}
		return v
	}
	parms := get(dict.Get("DecodeParms"))
	var pd *Dict
	switch t := parms.(type) {
	case *Dict:
		pd = t
	case Array:
		if idx < len(t) {
			pd, _ = get(t[idx]).(*Dict)
		}
	}
	if pd == nil {
		return nil
	}
	return pd.Get("JBIG2Globals")
}
