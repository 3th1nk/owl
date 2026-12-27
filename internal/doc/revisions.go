package doc

// Tracked-change (revision) metadata: insertion/deletion marks live on CHPX
// runs as sprms (sprmCFRMark 0x0042, sprmCFRMarkDel 0x0800, sprmCIbstRMark
// 0x4804, sprmCDttmRMark 0x6805, sprmCIbstRMarkDel 0x4863, sprmCDttmRMarkDel
// 0x6864 -- the same path LibreOffice's WW8 reader takes), and the author
// names live in SttbfRMark (FIB FibRgFcLcb97 pair 51). Deleted text stays in
// the main text stream (piece table) flagged by the sprms, so spans can be
// recovered from the same mapping scanParas uses.

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

// RevisionSpan is one contiguous tracked-change region of the main text.
type RevisionSpan struct {
	Action string // "insert" or "delete"
	Author string // SttbfRMark entry (writers typically pad index 0 with "Unknown")
	Date   string // "YYYY-MM-DD HH:MM" decoded from the packed DTTM, empty when unset
	Text   string // span text; for deletions this is the removed text
}

// sttbStrings parses a Word 97 STTB (SttbfRMark): u16 0xFFFF marks the Unicode
// form followed by u16 count and u16 per-entry extra length, then per entry a
// u16 length-prefixed UTF-16LE string with its extra payload. Returns nil for
// anything else (legacy Word 6/95 form, truncated table).
func sttbStrings(tb []byte) []string {
	if len(tb) < 6 || binary.LittleEndian.Uint16(tb) != 0xFFFF {
		return nil
	}
	n := int(binary.LittleEndian.Uint16(tb[2:]))
	extra := int(binary.LittleEndian.Uint16(tb[4:]))
	pos := 6
	out := make([]string, 0, min(n, 1024))
	for i := 0; i < n; i++ {
		if pos+2 > len(tb) {
			break
		}
		cch := int(binary.LittleEndian.Uint16(tb[pos:]))
		pos += 2
		if cch < 0 || pos+2*cch > len(tb) {
			break
		}
		u := make([]uint16, cch)
		for j := 0; j < cch; j++ {
			u[j] = binary.LittleEndian.Uint16(tb[pos+j*2:])
		}
		pos += 2*cch + extra
		if pos > len(tb) {
			break
		}
		out = append(out, strings.TrimSpace(string(utf16.Decode(u))))
	}
	return out
}

// dttmString decodes a packed DTTM (2-minute granularity minutes, hour, day,
// month, year-1900, weekday) into "YYYY-MM-DD HH:MM"; empty when unset or
// implausible.
func dttmString(v uint32) string {
	if v == 0 {
		return ""
	}
	minute := int(v & 0x3F)
	hour := int(v>>6) & 0x1F
	day := int(v>>11) & 0x1F
	month := int(v>>16) & 0x0F
	year := 1900 + int(v>>20)&0x7F
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || year < 1900 || year > 2127 {
		return ""
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d %02d:%02d", year, month, day, hour, minute)
}

// pieceCPText decodes CP range [cpStart, cpEnd) within one piece (the same
// byte semantics pieceTableText builds raw with).
func pieceCPText(wordDoc []byte, p piece, cpStart, cpEnd int) string {
	if cpStart < p.cpStart {
		cpStart = p.cpStart
	}
	if cpEnd > p.cpEnd {
		cpEnd = p.cpEnd
	}
	if cpStart >= cpEnd {
		return ""
	}
	off := cpStart - p.cpStart
	count := cpEnd - cpStart
	var b strings.Builder
	if p.compressed {
		if p.fc+off+count > len(wordDoc) {
			return ""
		}
		for _, c := range wordDoc[p.fc+off : p.fc+off+count] {
			if r := win1252Rune(c); r >= 0x20 {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	if p.fc+off*2+count*2 > len(wordDoc) {
		return ""
	}
	u := make([]uint16, count)
	for j := 0; j < count; j++ {
		u[j] = binary.LittleEndian.Uint16(wordDoc[p.fc+off*2+j*2:])
	}
	for _, r := range utf16.Decode(u) {
		if r >= 0x20 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// revisionSpans groups consecutive CPs sharing the same revision marking
// (action + author + DTTM) into spans and extracts their text. Spans without
// an insertion/deletion marking are skipped; counts and text volume are
// bounded against malformed documents.
func revisionSpans(wordDoc []byte, pieces []piece, charRuns []charRun, ccpText int, authors []string) []RevisionSpan {
	const (
		maxSpans = 2000
		maxText  = 1 << 20
	)
	if ccpText <= 0 || len(charRuns) == 0 || len(pieces) == 0 {
		return nil
	}
	var (
		out       []RevisionSpan
		cur       = -1 // 0 = insert, 1 = delete; -1 = outside a span
		curAuthor string
		curDate   string
		textTotal int
		spanStart = 0
	)
	authorName := func(idx int) string {
		if idx >= 0 && idx < len(authors) {
			return authors[idx]
		}
		return "Unknown"
	}
	flush := func(cp int) {
		if cur < 0 {
			return
		}
		span := RevisionSpan{Author: curAuthor, Date: curDate}
		if cur == 0 {
			span.Action = "insert"
		} else {
			span.Action = "delete"
		}
		for _, p := range pieces {
			if p.cpStart >= cp || p.cpEnd <= spanStart || textTotal > maxText {
				continue
			}
			span.Text += pieceCPText(wordDoc, p, spanStart, cp)
			textTotal += len(span.Text)
		}
		if len(out) < maxSpans {
			out = append(out, span)
		}
		cur = -1
		spanStart = cp
	}

	for cp := 0; cp < ccpText; cp++ {
		fc, ok := cpToFC(pieces, cp)
		if !ok {
			flush(cp)
			continue
		}
		props, _ := lookupCharRun(charRuns, fc)
		action := -1
		if props.deleted {
			action = 1
		} else if props.rmark || props.rmarkAuthorSeen || props.rmarkDTTMSeen {
			// Some writers (LibreOffice DOC export) mark insertions with the
			// author/date sprms only, without the sprmCFRMark toggle.
			action = 0
		}
		author, date := "", ""
		if action == 0 {
			author = authorName(props.rmarkAuthor)
			if props.rmarkDTTMSeen {
				date = dttmString(props.rmarkDTTM)
			}
		} else if action == 1 {
			author = authorName(props.delAuthor)
			if props.delDTTMSeen {
				date = dttmString(props.delDTTM)
			}
		}
		if action != cur || author != curAuthor || date != curDate {
			flush(cp)
		}
		if action < 0 {
			continue
		}
		if cur < 0 {
			cur = action
			curAuthor, curDate = author, date
			spanStart = cp
		}
	}
	flush(ccpText)
	return out
}
