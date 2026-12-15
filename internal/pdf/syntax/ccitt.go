package syntax

// CCITTFaxDecode 滤镜（ITU-T T.4/T.6 传真压缩，G3 一维/二维与 G4）。
// 解码流程与容错语义对齐 pdf.js 的 CCITTFaxDecoder（xpdf 同源移植，
// Apache-2.0，见 NOTICE）：极性缺省 1=白 0=黑（BlackIs1 才取反）、
// EndOfBlock 缺省 true、输出行按 (Columns+7)/8 字节补齐且 MSB 在前。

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

// ccittParms 为 /DecodeParms 中 CCITTFaxDecode 的参数（缺省随 ISO 32000
// Table 10；Columns 上限 65536、Rows 上限 1<<24 防病态声明，超限按缺省）。
type ccittParms struct {
	k, columns, rows int
	endOfLine        bool
	encodedByteAlign bool
	endOfBlock       bool
	blackIs1         bool
}

// BlackIs1 报告滤镜链中第一个 CCITTFaxDecode 滤镜的 /BlackIs1 参数
// （1bpp 位图展开时的样本极性：缺省 0=黑 1=白）。链中无 CCITT 返回 false。
func BlackIs1(dict *Dict, resolve func(Object) Object) bool {
	for i, f := range filterNames(dict, resolve) {
		if f == "CCITTFaxDecode" || f == "CCF" {
			return ccittParmsOf(dict, resolve, i).blackIs1
		}
	}
	return false
}

// ccittParmsOf 取滤镜链第 idx 个滤镜的 CCITT 参数。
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

// ccittFaxDecode 解码为 1bpp 位图字节（行补齐到字节边界）。Rows 非 0 时
// 按声明行数封顶；输出在 maxOut 处截断。流尾数据不足时保留已解出的行。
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

// ccittDecoder 为逐字节产出的传真位图解码器。codingLine 保存当前行游程
// 端点（下标即游程序号，偶数白奇数黑，行恒以白游程起头）。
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

// 余量 8：pdf.js 的定型数组对越界写入静默丢弃，Go 需显式余量+钳制
// 防垃圾数据越界 panic（见 addPixels/addPixelsNeg）。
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
	// 跳过行首零填充；紧随的 1 若是 12 位 EOL 则吃掉。
	for code := d.lookBits(12); code == 0; code = d.lookBits(12) {
		d.eatBits(1)
	}
	if d.lookBits(12) == 1 {
		d.eatBits(12)
	}
	if d.k > 0 { // G3 混合模式：EOL 后的标记位区分一维/二维行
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
			// 流尾按零补齐（pdf.js 同款），不足一个码字也照常解码。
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

// findTableCode 逐长度试探码字（EndOfBlock=false 时的前缀码搜索路径），
// 对齐 pdf.js _findTableCode：返回 (有效, 码值, 完整匹配)。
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

// nextChar 产出一行位图的下一字节（MSB 在前），流尽或行数用尽返回 -1。
func (d *ccittDecoder) nextChar() int {
	// eof 后仍须冲刷当前行挂起的 outputBits（行尾吃零到流尾即置 eof，
	// pdf.js 纯 JS 版此处会截断最后一行的剩余字节，owl 不沿用该缺陷）。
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
				default: // 坏二维码：行收尾容错（pdf.js 同款）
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
			// RTC（返回控制）：6 连 EOL 即流尾，其后不再有数据。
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
			// 行出错后重新同步到 EOL，并按标记位恢复一维/二维状态。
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
			c = 0xff // 偶数游程序号为白段：1 位=白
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
				d.outputBits = 0 // 当前游程已消费（pdf.js 同款清零，漏写则同段重复产出）
				// 跳过零长游程推进到下一游程（死循环守卫，见上）。
				for cl[d.codingPos] < columns {
					d.codingPos++
					d.outputBits = cl[d.codingPos] - cl[d.codingPos-1]
					if d.outputBits > 0 {
						break
					}
				}
				if d.outputBits == 0 && bits > 0 {
					c <<= uint(bits) // 行尾零填充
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
