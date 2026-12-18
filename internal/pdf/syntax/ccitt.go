package syntax

// CCITTFaxDecode filter (ITU-T T.4/T.6 fax compression, G3 1D/2D and G4).
// Decoding flow and tolerance semantics align with pdf.js's CCITTFaxDecoder
// (ported from xpdf, Apache-2.0, see NOTICE): polarity defaults to 1=white 0=black
// (inverted only with BlackIs1), EndOfBlock defaults to true, output rows are
// byte-padded to (Columns+7)/8 bytes with MSB first.

const (
	ccittEOL     = -2
	ccittEOF     = -1
	twoDimPass   = 0
	twoDimHoriz  = 1
	twoDimVert0  = 2
	twoDimVertR1 = 3
	twoDimVertL1 = 4
	twoDimVertR2 = 5
	twoDimVertL2 = 6
	twoDimVertR3 = 7
	twoDimVertL3 = 8
)

// ccittParms holds CCITTFaxDecode parameters from /DecodeParms (defaults follow
// ISO 32000 Table 10; Columns capped at 65536 and Rows at 1<<24 against
// pathological declarations, out-of-range values fall back to defaults).
type ccittParms struct {
	k, columns, rows int
	endOfLine        bool
	encodedByteAlign bool
	endOfBlock       bool
	blackIs1         bool
}

// BlackIs1 reports the /BlackIs1 parameter of the first CCITTFaxDecode filter in the
// filter chain (sample polarity for expanding 1bpp bitmaps: default 0=black 1=white).
// Returns false if the chain contains no CCITT filter.
func BlackIs1(dict *Dict, resolve func(Object) Object) bool {
	for i, f := range filterNames(dict, resolve) {
		if f == "CCITTFaxDecode" || f == "CCF" {
			return ccittParmsOf(dict, resolve, i).blackIs1
		}
	}
	return false
}

// ccittParmsOf returns the CCITT parameters of the idx-th filter in the chain.
func ccittParmsOf(dict *Dict, resolve func(Object) Object, idx int) ccittParms {
	p := ccittParms{columns: 1728, endOfBlock: true}
	d := filterParmDict(dict, resolve, idx)
	if d == nil {
		return p
	}
	p.k = int(toInt(d.Get("K")))
	if p.columns = int(toInt(d.Get("Columns"))); p.columns <= 0 {
		p.columns = 1728
	}
	if p.columns > 1<<16 {
		p.columns = 1 << 16
	}
	if p.rows = int(toInt(d.Get("Rows"))); p.rows < 0 || p.rows > 1<<24 {
		p.rows = 0
	}
	p.endOfLine = boolOf(d.Get("EndOfLine"))
	p.encodedByteAlign = boolOf(d.Get("EncodedByteAlign"))
	if v := d.Get("EndOfBlock"); v != nil {
		p.endOfBlock = boolOf(v)
	}
	p.blackIs1 = boolOf(d.Get("BlackIs1"))
	return p
}

// ccittFaxDecode decodes to 1bpp bitmap bytes (rows padded to byte boundaries).
// Non-zero Rows caps the row count; output is truncated at maxOut. Partial rows
// decoded before a short stream end are kept.
func ccittFaxDecode(raw []byte, p ccittParms, maxOut int64) []byte {
	d := newCCITTDecoder(raw, p)
	limit := maxOut
	if p.rows > 0 {
		if v := int64(p.rows) * int64((p.columns+7)/8); v < limit {
			limit = v
		}
	}
	out := make([]byte, 0, 1<<16)
	for int64(len(out)) < limit {
		b := d.nextChar()
		if b < 0 {
			break
		}
		out = append(out, byte(b))
	}
	return out
}

// ccittDecoder produces a fax bitmap one byte at a time. codingLine stores the
// current row's run endpoints (index is the run number, even=white odd=black,
// rows always start with a white run).
type ccittDecoder struct {
	src []byte
	pos int

	inputBuf  uint32
	inputBits int

	k, columns, rows int
	endOfLine        bool
	byteAlign        bool
	eoblock          bool
	blackIs1         bool

	codingLine []int
	refLine    []int
	codingPos  int
	row        int
	nextLine2D bool
	outputBits int
	rowsDone   bool
	eof        bool
	err        bool
}

// Margin 8: pdf.js typed arrays silently drop out-of-bounds writes, while Go needs
// an explicit margin plus clamping to avoid out-of-bounds panics on garbage data
// (see addPixels/addPixelsNeg).
func newCCITTDecoder(src []byte, p ccittParms) *ccittDecoder {
	d := &ccittDecoder{
		src: src,
		k:   p.k, columns: p.columns, rows: p.rows,
		endOfLine: p.endOfLine, byteAlign: p.encodedByteAlign,
		eoblock: p.endOfBlock, blackIs1: p.blackIs1,
		codingLine: make([]int, p.columns+9),
		refLine:    make([]int, p.columns+10),
	}
	d.codingLine[0] = d.columns
	d.nextLine2D = d.k < 0
	// Skip leading zero padding; if the following 1 starts a 12-bit EOL, eat it.
	for code := d.lookBits(12); code == 0; code = d.lookBits(12) {
		d.eatBits(1)
	}
	if d.lookBits(12) == 1 {
		d.eatBits(12)
	}
	if d.k > 0 { // G3 mixed mode: tag bit after EOL selects 1D/2D rows
		d.nextLine2D = d.lookBits(1) == 0
		d.eatBits(1)
	}
	return d
}

func (d *ccittDecoder) lookBits(n int) int {
	for d.inputBits < n {
		if d.pos >= len(d.src) {
			if d.inputBits == 0 {
				return ccittEOF
			}
			// Pad with zeros at stream end (same as pdf.js); decode even with less than one codeword left.
			return int((d.inputBuf << uint(n-d.inputBits)) & uint32(0xffff>>uint(16-n)))
		}
		d.inputBuf = d.inputBuf<<8 | uint32(d.src[d.pos])
		d.pos++
		d.inputBits += 8
	}
	return int((d.inputBuf >> uint(d.inputBits-n)) & uint32(0xffff>>uint(16-n)))
}

func (d *ccittDecoder) eatBits(n int) {
	d.inputBits -= n
	if d.inputBits < 0 {
		d.inputBits = 0
	}
}

// findTableCode probes codewords by length (the prefix-code search path for
// EndOfBlock=false), aligning with pdf.js _findTableCode: returns (valid, value, full match).
func (d *ccittDecoder) findTableCode(start, end int, table [][2]int, limit int) (bool, int, bool) {
	for i := start; i <= end; i++ {
		code := d.lookBits(i)
		if code == ccittEOF {
			return true, 1, false
		}
		if i < end {
			code <<= uint(end - i)
		}
		if limit == 0 || code >= limit {
			if idx := code - limit; idx < len(table) {
				if p := table[idx]; p[0] == i {
					d.eatBits(i)
					return true, p[1], true
				}
			}
		}
	}
	return false, 0, false
}

func (d *ccittDecoder) getTwoDimCode() int {
	if d.eoblock {
		p := ccittTwoDimTable[d.lookBits(7)]
		if p[0] > 0 {
			d.eatBits(p[0])
			return p[1]
		}
	} else if ok, v, full := d.findTableCode(1, 7, ccittTwoDimTable[:], 0); ok && full {
		return v
	}
	return ccittEOF
}

func (d *ccittDecoder) getWhiteCode() int {
	if d.eoblock {
		code := d.lookBits(12)
		if code == ccittEOF {
			return 1
		}
		var p [2]int
		if code>>5 == 0 {
			p = ccittWhiteTable1[code]
		} else {
			p = ccittWhiteTable2[code>>3]
		}
		if p[0] > 0 {
			d.eatBits(p[0])
			return p[1]
		}
	} else {
		if ok, v, _ := d.findTableCode(1, 9, ccittWhiteTable2[:], 0); ok {
			return v
		}
		if ok, v, _ := d.findTableCode(11, 12, ccittWhiteTable1[:], 0); ok {
			return v
		}
	}
	d.eatBits(1)
	return 1
}

func (d *ccittDecoder) getBlackCode() int {
	if d.eoblock {
		code := d.lookBits(13)
		if code == ccittEOF {
			return 1
		}
		var p [2]int
		switch {
		case code>>7 == 0:
			p = ccittBlackTable1[code]
		case code>>9 == 0:
			p = ccittBlackTable2[(code>>1)-64]
		default:
			p = ccittBlackTable3[code>>7]
		}
		if p[0] > 0 {
			d.eatBits(p[0])
			return p[1]
		}
	} else {
		if ok, v, _ := d.findTableCode(2, 6, ccittBlackTable3[:], 0); ok {
			return v
		}
		if ok, v, _ := d.findTableCode(7, 12, ccittBlackTable2[:], 64); ok {
			return v
		}
		if ok, v, _ := d.findTableCode(10, 13, ccittBlackTable1[:], 0); ok {
			return v
		}
	}
	d.eatBits(1)
	return 1
}

func (d *ccittDecoder) addPixels(a1 int, blackPixels int) {
	cl := d.codingLine
	cp := d.codingPos
	if a1 > cl[cp] {
		if a1 > d.columns {
			a1 = d.columns
			d.err = true
		}
		if (cp&1)^blackPixels != 0 {
			cp++
		}
		if cp >= len(cl) {
			cp = len(cl) - 1
			d.err = true
		}
		cl[cp] = a1
		d.codingPos = cp
	}
}

func (d *ccittDecoder) addPixelsNeg(a1 int, blackPixels int) {
	cl := d.codingLine
	cp := d.codingPos
	if a1 > cl[cp] {
		if a1 > d.columns {
			a1 = d.columns
			d.err = true
		}
		if (cp&1)^blackPixels != 0 {
			cp++
		}
		if cp >= len(cl) {
			cp = len(cl) - 1
			d.err = true
		}
		cl[cp] = a1
	} else if a1 < cl[cp] {
		if a1 < 0 {
			a1 = 0
			d.err = true
		}
		for cp > 0 && a1 < cl[cp-1] {
			cp--
		}
		cl[cp] = a1
	}
	d.codingPos = cp
}

// nextChar produces the next bitmap byte (MSB first), returning -1 when the stream or rows are exhausted.
func (d *ccittDecoder) nextChar() int {
	// After eof, pending outputBits of the current row must still be flushed (trailing
	// zero padding reaching stream end sets eof; the pure-JS pdf.js build truncates the
	// last row's remaining bytes here, owl does not copy that defect).
	if d.eof && d.outputBits == 0 {
		return -1
	}
	cl, ref := d.codingLine, d.refLine
	columns := d.columns

	if d.outputBits == 0 {
		if d.rowsDone {
			d.eof = true
		}
		if d.eof {
			return -1
		}
		d.err = false

		var blackPixels int
		if d.nextLine2D {
			i := 0
			for ; cl[i] < columns; i++ {
				ref[i] = cl[i]
			}
			ref[i] = columns
			ref[i+1] = columns
			cl[0] = 0
			d.codingPos = 0
			refPos := 0
			blackPixels = 0

			for cl[d.codingPos] < columns {
				mode := d.getTwoDimCode()
				switch mode {
				case twoDimPass:
					if refPos+1 < len(ref) {
						d.addPixels(ref[refPos+1], blackPixels)
						if ref[refPos+1] < columns {
							refPos += 2
						}
					} else {
						refPos = len(ref) - 2
					}
				case twoDimHoriz:
					var code1, code2, code3 int
					if blackPixels != 0 {
						for {
							code3 = d.getBlackCode()
							code1 += code3
							if code3 < 64 {
								break
							}
						}
						for {
							code3 = d.getWhiteCode()
							code2 += code3
							if code3 < 64 {
								break
							}
						}
					} else {
						for {
							code3 = d.getWhiteCode()
							code1 += code3
							if code3 < 64 {
								break
							}
						}
						for {
							code3 = d.getBlackCode()
							code2 += code3
							if code3 < 64 {
								break
							}
						}
					}
					d.addPixels(cl[d.codingPos]+code1, blackPixels)
					if cl[d.codingPos] < columns {
						d.addPixels(cl[d.codingPos]+code2, blackPixels^1)
					}
					for refPos+2 < len(ref) && ref[refPos] <= cl[d.codingPos] && ref[refPos] < columns {
						refPos += 2
					}
				case twoDimVertR3, twoDimVertR2, twoDimVertR1, twoDimVert0:
					var delta int
					switch mode {
					case twoDimVertR3:
						delta = 3
					case twoDimVertR2:
						delta = 2
					case twoDimVertR1:
						delta = 1
					}
					if refPos < len(ref) {
						d.addPixels(ref[refPos]+delta, blackPixels)
					}
					blackPixels ^= 1
					if cl[d.codingPos] < columns {
						refPos++
						for refPos+1 < len(ref) && ref[refPos] <= cl[d.codingPos] && ref[refPos] < columns {
							refPos += 2
						}
					}
				case twoDimVertL3, twoDimVertL2, twoDimVertL1:
					var delta int
					switch mode {
					case twoDimVertL3:
						delta = 3
					case twoDimVertL2:
						delta = 2
					case twoDimVertL1:
						delta = 1
					}
					if refPos < len(ref) {
						d.addPixelsNeg(ref[refPos]-delta, blackPixels)
					}
					blackPixels ^= 1
					if cl[d.codingPos] < columns {
						if refPos > 0 {
							refPos--
						} else {
							refPos++
						}
						for refPos+1 < len(ref) && ref[refPos] <= cl[d.codingPos] && ref[refPos] < columns {
							refPos += 2
						}
					}
				case ccittEOF:
					d.addPixels(columns, 0)
					d.eof = true
				default: // bad 2D code: finish row tolerantly (same as pdf.js)
					d.addPixels(columns, 0)
					d.err = true
				}
			}
		} else {
			cl[0] = 0
			d.codingPos = 0
			blackPixels = 0
			for cl[d.codingPos] < columns {
				var code1, code3 int
				if blackPixels != 0 {
					for {
						code3 = d.getBlackCode()
						code1 += code3
						if code3 < 64 {
							break
						}
					}
				} else {
					for {
						code3 = d.getWhiteCode()
						code1 += code3
						if code3 < 64 {
							break
						}
					}
				}
				d.addPixels(cl[d.codingPos]+code1, blackPixels)
				blackPixels ^= 1
			}
		}

		gotEOL := false
		if d.byteAlign {
			d.inputBits &^= 7
		}
		if !d.eoblock && d.row == d.rows-1 {
			d.rowsDone = true
		} else {
			code1 := d.lookBits(12)
			if d.endOfLine {
				for code1 != ccittEOF && code1 != 1 {
					d.eatBits(1)
					code1 = d.lookBits(12)
				}
			} else {
				for code1 == 0 {
					d.eatBits(1)
					code1 = d.lookBits(12)
				}
			}
			if code1 == 1 {
				d.eatBits(12)
				gotEOL = true
			} else if code1 == ccittEOF {
				d.eof = true
			}
		}
		if !d.eof && d.k > 0 && !d.rowsDone {
			d.nextLine2D = d.lookBits(1) == 0
			d.eatBits(1)
		}
		if d.eoblock && gotEOL && d.byteAlign {
			// RTC (return to control): 6 consecutive EOLs mark stream end; no data follows.
			if code1 := d.lookBits(12); code1 == 1 {
				d.eatBits(12)
				if d.k > 0 {
					d.lookBits(1)
					d.eatBits(1)
				}
				if d.k >= 0 {
					for i := 0; i < 4; i++ {
						d.eatBits(12)
						if d.k > 0 {
							d.lookBits(1)
							d.eatBits(1)
						}
					}
				}
				d.eof = true
			}
		} else if d.err && d.endOfLine {
			// After a row error, resync to EOL and restore 1D/2D state from the tag bit.
			code1 := d.lookBits(13)
			for code1 != ccittEOF && code1>>1 != 1 {
				d.eatBits(1)
				code1 = d.lookBits(13)
			}
			if code1 == ccittEOF {
				d.eof = true
				return -1
			}
			d.eatBits(12)
			if d.k > 0 {
				d.eatBits(1)
				d.nextLine2D = code1&1 == 0
			}
		}

		if cl[0] > 0 {
			d.codingPos = 0
			d.outputBits = cl[0]
		} else {
			d.codingPos = 1
			d.outputBits = cl[1]
		}
		d.row++
	}

	var c int
	if d.outputBits >= 8 {
		if d.codingPos&1 == 0 {
			c = 0xff // even run index is white: 1 bit = white
		}
		d.outputBits -= 8
		if d.outputBits == 0 && cl[d.codingPos] < columns {
			d.codingPos++
			d.outputBits = cl[d.codingPos] - cl[d.codingPos-1]
		}
	} else {
		bits := 8
		for bits > 0 {
			if d.outputBits > bits {
				c <<= uint(bits)
				if d.codingPos&1 == 0 {
					c |= 0xff >> uint(8-bits)
				}
				d.outputBits -= bits
				bits = 0
			} else {
				c <<= uint(d.outputBits)
				if d.codingPos&1 == 0 {
					c |= 0xff >> uint(8-d.outputBits)
				}
				bits -= d.outputBits
				d.outputBits = 0 // current run consumed (cleared as in pdf.js; missing this repeats the segment)
				// Skip zero-length runs to advance (infinite-loop guard, see above).
				for cl[d.codingPos] < columns {
					d.codingPos++
					d.outputBits = cl[d.codingPos] - cl[d.codingPos-1]
					if d.outputBits > 0 {
						break
					}
				}
				if d.outputBits == 0 && bits > 0 {
					c <<= uint(bits) // end-of-row zero padding
					bits = 0
				}
			}
		}
	}
	if d.blackIs1 {
		c ^= 0xff
	}
	return c
}
