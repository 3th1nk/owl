package font

import "testing"

// CFF Expert-family predefined tables (Adobe Technical Note #5176 appendices;
// arrays ported from pdf.js charsets.js/encodings.js, Apache-2.0, see NOTICE).
// ExpertCharset/ExpertSubsetCharset map GID i to a glyph name (GID 0 is
// .notdef); ExpertEncoding maps a 1-byte code to a glyph name ("" = unmapped).

// cffSIDByName is the standard string table inverted (name -> SID).
var cffSIDByName = func() map[string]int {
	m := make(map[string]int, len(cffStandardStrings))
	for i, n := range cffStandardStrings {
		m[n] = i
	}
	return m
}()

// cffExpertCharsetNames is the predefined Expert charset (GID -> glyph name).
var cffExpertCharsetNames = [...]string{
	".notdef", "space", "exclamsmall", "Hungarumlautsmall", "dollaroldstyle", "dollarsuperior",
	"ampersandsmall", "Acutesmall", "parenleftsuperior", "parenrightsuperior", "twodotenleader",
	"onedotenleader", "comma", "hyphen", "period", "fraction", "zerooldstyle", "oneoldstyle",
	"twooldstyle", "threeoldstyle", "fouroldstyle", "fiveoldstyle", "sixoldstyle", "sevenoldstyle",
	"eightoldstyle", "nineoldstyle", "colon", "semicolon", "commasuperior", "threequartersemdash",
	"periodsuperior", "questionsmall", "asuperior", "bsuperior", "centsuperior", "dsuperior",
	"esuperior", "isuperior", "lsuperior", "msuperior", "nsuperior", "osuperior", "rsuperior",
	"ssuperior", "tsuperior", "ff", "fi", "fl", "ffi", "ffl", "parenleftinferior", "parenrightinferior",
	"Circumflexsmall", "hyphensuperior", "Gravesmall", "Asmall", "Bsmall", "Csmall", "Dsmall", "Esmall",
	"Fsmall", "Gsmall", "Hsmall", "Ismall", "Jsmall", "Ksmall", "Lsmall", "Msmall", "Nsmall", "Osmall",
	"Psmall", "Qsmall", "Rsmall", "Ssmall", "Tsmall", "Usmall", "Vsmall", "Wsmall", "Xsmall", "Ysmall",
	"Zsmall", "colonmonetary", "onefitted", "rupiah", "Tildesmall", "exclamdownsmall", "centoldstyle",
	"Lslashsmall", "Scaronsmall", "Zcaronsmall", "Dieresissmall", "Brevesmall", "Caronsmall",
	"Dotaccentsmall", "Macronsmall", "figuredash", "hypheninferior", "Ogoneksmall", "Ringsmall",
	"Cedillasmall", "onequarter", "onehalf", "threequarters", "questiondownsmall", "oneeighth",
	"threeeighths", "fiveeighths", "seveneighths", "onethird", "twothirds", "zerosuperior",
	"onesuperior", "twosuperior", "threesuperior", "foursuperior", "fivesuperior", "sixsuperior",
	"sevensuperior", "eightsuperior", "ninesuperior", "zeroinferior", "oneinferior", "twoinferior",
	"threeinferior", "fourinferior", "fiveinferior", "sixinferior", "seveninferior", "eightinferior",
	"nineinferior", "centinferior", "dollarinferior", "periodinferior", "commainferior", "Agravesmall",
	"Aacutesmall", "Acircumflexsmall", "Atildesmall", "Adieresissmall", "Aringsmall", "AEsmall",
	"Ccedillasmall", "Egravesmall", "Eacutesmall", "Ecircumflexsmall", "Edieresissmall", "Igravesmall",
	"Iacutesmall", "Icircumflexsmall", "Idieresissmall", "Ethsmall", "Ntildesmall", "Ogravesmall",
	"Oacutesmall", "Ocircumflexsmall", "Otildesmall", "Odieresissmall", "OEsmall", "Oslashsmall",
	"Ugravesmall", "Uacutesmall", "Ucircumflexsmall", "Udieresissmall", "Yacutesmall", "Thornsmall",
	"Ydieresissmall",
}

// cffExpertSubsetCharsetNames is the predefined ExpertSubset charset.
var cffExpertSubsetCharsetNames = [...]string{
	".notdef", "space", "dollaroldstyle", "dollarsuperior", "parenleftsuperior", "parenrightsuperior",
	"twodotenleader", "onedotenleader", "comma", "hyphen", "period", "fraction", "zerooldstyle",
	"oneoldstyle", "twooldstyle", "threeoldstyle", "fouroldstyle", "fiveoldstyle", "sixoldstyle",
	"sevenoldstyle", "eightoldstyle", "nineoldstyle", "colon", "semicolon", "commasuperior",
	"threequartersemdash", "periodsuperior", "asuperior", "bsuperior", "centsuperior", "dsuperior",
	"esuperior", "isuperior", "lsuperior", "msuperior", "nsuperior", "osuperior", "rsuperior",
	"ssuperior", "tsuperior", "ff", "fi", "fl", "ffi", "ffl", "parenleftinferior", "parenrightinferior",
	"hyphensuperior", "colonmonetary", "onefitted", "rupiah", "centoldstyle", "figuredash",
	"hypheninferior", "onequarter", "onehalf", "threequarters", "oneeighth", "threeeighths",
	"fiveeighths", "seveneighths", "onethird", "twothirds", "zerosuperior", "onesuperior",
	"twosuperior", "threesuperior", "foursuperior", "fivesuperior", "sixsuperior", "sevensuperior",
	"eightsuperior", "ninesuperior", "zeroinferior", "oneinferior", "twoinferior", "threeinferior",
	"fourinferior", "fiveinferior", "sixinferior", "seveninferior", "eightinferior", "nineinferior",
	"centinferior", "dollarinferior", "periodinferior", "commainferior",
}

// cffExpertEncodingNames is the predefined Expert encoding (code -> glyph name).
var cffExpertEncodingNames = [...]string{
	"", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "",
	"", "", "", "", "", "", "", "space", "exclamsmall", "Hungarumlautsmall", "", "dollaroldstyle",
	"dollarsuperior", "ampersandsmall", "Acutesmall", "parenleftsuperior", "parenrightsuperior",
	"twodotenleader", "onedotenleader", "comma", "hyphen", "period", "fraction", "zerooldstyle",
	"oneoldstyle", "twooldstyle", "threeoldstyle", "fouroldstyle", "fiveoldstyle", "sixoldstyle",
	"sevenoldstyle", "eightoldstyle", "nineoldstyle", "colon", "semicolon", "commasuperior",
	"threequartersemdash", "periodsuperior", "questionsmall", "", "asuperior", "bsuperior",
	"centsuperior", "dsuperior", "esuperior", "", "", "", "isuperior", "", "", "lsuperior", "msuperior",
	"nsuperior", "osuperior", "", "", "rsuperior", "ssuperior", "tsuperior", "", "ff", "fi", "fl",
	"ffi", "ffl", "parenleftinferior", "", "parenrightinferior", "Circumflexsmall", "hyphensuperior",
	"Gravesmall", "Asmall", "Bsmall", "Csmall", "Dsmall", "Esmall", "Fsmall", "Gsmall", "Hsmall",
	"Ismall", "Jsmall", "Ksmall", "Lsmall", "Msmall", "Nsmall", "Osmall", "Psmall", "Qsmall", "Rsmall",
	"Ssmall", "Tsmall", "Usmall", "Vsmall", "Wsmall", "Xsmall", "Ysmall", "Zsmall", "colonmonetary",
	"onefitted", "rupiah", "Tildesmall", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "",
	"", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "exclamdownsmall",
	"centoldstyle", "Lslashsmall", "", "", "Scaronsmall", "Zcaronsmall", "Dieresissmall", "Brevesmall",
	"Caronsmall", "", "Dotaccentsmall", "", "", "Macronsmall", "", "", "figuredash", "hypheninferior",
	"", "", "Ogoneksmall", "Ringsmall", "Cedillasmall", "", "", "", "onequarter", "onehalf",
	"threequarters", "questiondownsmall", "oneeighth", "threeeighths", "fiveeighths", "seveneighths",
	"onethird", "twothirds", "", "", "zerosuperior", "onesuperior", "twosuperior", "threesuperior",
	"foursuperior", "fivesuperior", "sixsuperior", "sevensuperior", "eightsuperior", "ninesuperior",
	"zeroinferior", "oneinferior", "twoinferior", "threeinferior", "fourinferior", "fiveinferior",
	"sixinferior", "seveninferior", "eightinferior", "nineinferior", "centinferior", "dollarinferior",
	"periodinferior", "commainferior", "Agravesmall", "Aacutesmall", "Acircumflexsmall", "Atildesmall",
	"Adieresissmall", "Aringsmall", "AEsmall", "Ccedillasmall", "Egravesmall", "Eacutesmall",
	"Ecircumflexsmall", "Edieresissmall", "Igravesmall", "Iacutesmall", "Icircumflexsmall",
	"Idieresissmall", "Ethsmall", "Ntildesmall", "Ogravesmall", "Oacutesmall", "Ocircumflexsmall",
	"Otildesmall", "Odieresissmall", "OEsmall", "Oslashsmall", "Ugravesmall", "Uacutesmall",
	"Ucircumflexsmall", "Udieresissmall", "Yacutesmall", "Thornsmall", "Ydieresissmall",
}

// cffExpertCharsetSIDs converts a predefined Expert-family charset to a
// GID -> SID array (nil when a glyph name is not a standard string).
func cffExpertCharsetSIDs(names []string) []int {
	sids := make([]int, len(names))
	for i, n := range names {
		sid, ok := cffSIDByName[n]
		if !ok {
			return nil
		}
		sids[i] = sid
	}
	return sids
}

// cffExpertEncodingSID returns the SID of the Expert encoding's code (false
// when the code is unmapped).
func cffExpertEncodingSID(code int) (int, bool) {
	if code < 0 || code >= len(cffExpertEncodingNames) {
		return 0, false
	}
	sid, ok := cffSIDByName[cffExpertEncodingNames[code]]
	return sid, ok
}

// TestCFFExpertTables verifies the predefined Expert family tables: charset
// entries resolve to standard string SIDs and the encoding covers the
// documented codes.
func TestCFFExpertTables(t *testing.T) {
	if cffExpertCharsetSIDs(cffExpertCharsetNames[:]) == nil {
		t.Fatalf("Expert charset has unknown names")
	}
	if cffExpertCharsetSIDs(cffExpertSubsetCharsetNames[:]) == nil {
		t.Fatalf("ExpertSubset charset has unknown names")
	}
	// Expert encoding: code 32 = space, 39 = dollaroldstyle.
	if sid, ok := cffExpertEncodingSID(32); !ok || cffStandardStrings[sid] != "space" {
		t.Errorf("ExpertEncoding[32] = %v, want space", sid)
	}
	if sid, ok := cffExpertEncodingSID(39); !ok || cffStandardStrings[sid] != "dollaroldstyle" {
		t.Errorf("ExpertEncoding[39] = %v, want dollaroldstyle", sid)
	}
	if _, ok := cffExpertEncodingSID(33); ok {
		t.Errorf("ExpertEncoding[33] should be unmapped")
	}
	// Charset spot checks: ExpertCharset[1] = space (SID 1), [2] = exclamsmall.
	if cffExpertCharsetSIDs(cffExpertCharsetNames[:])[1] != 1 {
		t.Errorf("ExpertCharset[1] != space SID")
	}
}
