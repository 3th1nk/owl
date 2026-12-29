// Package docx provides a DOCX (WordprocessingML) reader: styles (heading
// levels and numbering references), body blocks (paragraphs/tables), text
// collection, headers/footers, footnotes/endnotes, comments, accepted-revision
// view, numbering format restoration, and OMML formula to LaTeX conversion.
// Ported semantics reference craft-libs/craft-docx (MIT OR Apache-2.0), see NOTICE.
package docx

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Styles holds heading detection, style numbering info, table style
// alignment, and character formatting (paragraph/character style rPr) from
// styles.xml.
type Styles struct {
	outline    map[string]int
	defs       map[string]styleDef
	tableAlign map[string]string       // table style id -> raw w:jc ("" when undeclared)
	tableBase  map[string]string       // table style id -> basedOn id
	charDefs   map[string]charStyleDef // character style id -> rPr formatting + chain
}

// styleDef is a paragraph style's numbering reference and inheritance chain.
type styleDef struct {
	basedOn  string
	align    string    // raw w:jc val from the style's pPr ("" when undeclared)
	char     CharProps // character formatting declared by the style's rPr
	numID    int       // numbering definition ID from style numPr; -1 if none
	ilvl     int       // level from style numPr, default 0 (inherited independently of numId)
	hasNumPr bool      // whether the style itself has numPr (its ilvl applies locally)
}

// charStyleDef is a character style's (w:style/@type="character") formatting
// and inheritance chain.
type charStyleDef struct {
	basedOn string
	char    CharProps
}

// ReadStyles parses styles.xml: tries word/styles.xml first, then the target of
// the main part's styles relationship. Returns an empty table (no heading or
// numbering detection) when missing or corrupt.
func ReadStyles(p *ooxml.Package, mainPart string) *Styles {
	s := &Styles{outline: map[string]int{}, defs: map[string]styleDef{}, tableAlign: map[string]string{}, tableBase: map[string]string{}, charDefs: map[string]charStyleDef{}}
	data, err := p.Part("word/styles.xml")
	if err == nil {
		s.parse(data)
		return s
	}
	rels := p.RelsOf(mainPart)
	if rel, ok := rels.First("styles"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			s.parse(data)
		}
	}
	return s
}

// parse parses the style sheet. Heading level is detected two ways:
//  1. w:pPr/w:outlineLvl (saturated to 0..=8);
//  2. built-in paragraph style name "heading 1".."heading 9" (first 8 chars
//     ASCII case-insensitive + a single digit, craft semantics); does not
//     override an existing outlineLvl.
//
// Also adds a fallback for styleId of the form "Heading1".."Heading9"
// (common in third-party generators; craft does not do this).
func (s *Styles) parse(data []byte) {
	root, _ := ooxml.ParseTree(data) // truncated partial tree is still usable
	for _, st := range root.ChildrenOf("style") {
		if st.Attr("type") == "table" {
			// Table styles carry paragraph properties (w:pPr) that cascade into
			// their cells; only the unconditional w:jc is tracked (conditional
			// w:tblStylePr variants such as firstRow are not).
			id := st.Attr("styleId")
			if id == "" {
				continue
			}
			if b := st.Child("basedOn"); b != nil {
				s.tableBase[id] = b.Attr("val")
			}
			if ppr := st.Child("pPr"); ppr != nil {
				if jc := ppr.Child("jc"); jc != nil {
					s.tableAlign[id] = jc.Attr("val")
				}
			}
			continue
		}
		if st.Attr("type") == "character" {
			id := st.Attr("styleId")
			if id == "" {
				continue
			}
			def := charStyleDef{}
			if b := st.Child("basedOn"); b != nil {
				def.basedOn = b.Attr("val")
			}
			if rPr := st.Child("rPr"); rPr != nil {
				def.char = parseCharProps(rPr)
			}
			s.charDefs[id] = def
			continue
		}
		if st.Attr("type") != "paragraph" {
			continue
		}
		id := st.Attr("styleId")
		if id == "" {
			continue
		}
		def := styleDef{numID: -1}
		if b := st.Child("basedOn"); b != nil {
			def.basedOn = b.Attr("val")
		}
		builtin := st.Attr("customStyle") != "1"
		level := -1

		if rPr := st.Child("rPr"); rPr != nil {
			def.char = parseCharProps(rPr)
		}
		if ppr := st.Child("pPr"); ppr != nil {
			if lvl := ppr.Child("outlineLvl"); lvl != nil {
				if v, err := strconv.Atoi(lvl.Attr("val")); err == nil {
					if v > 9 {
						v = 9
					}
					level = v
				}
			}
			if jc := ppr.Child("jc"); jc != nil {
				def.align = jc.Attr("val")
			}
			if numPr := ppr.Child("numPr"); numPr != nil {
				def.hasNumPr = true
				if e := numPr.Child("numId"); e != nil {
					if v, err := parseInt(e.Attr("val")); err == nil {
						def.numID = v
					}
				}
				if e := numPr.Child("ilvl"); e != nil {
					if v, err := parseInt(e.Attr("val")); err == nil && v >= 0 && v <= 8 {
						def.ilvl = v
					}
				}
			}
		}
		s.defs[id] = def
		if level < 0 && builtin {
			if nameEl := st.Child("name"); nameEl != nil {
				level = builtinHeadingLevel(nameEl.Attr("val"))
			}
		}
		if level < 0 {
			level = styleIDHeadingLevel(id)
		}
		if level >= 0 && level <= 8 {
			s.outline[id] = level
		}
	}
}

// OutlineLevel returns the style's heading level (0-based), or -1 for non-heading or unknown styles.
func (s *Styles) OutlineLevel(styleID string) int {
	if styleID == "" {
		return -1
	}
	if v, ok := s.outline[styleID]; ok {
		return v
	}
	return -1
}

// StyleNumbering resolves a style's numbering reference: walks the basedOn
// chain, inheriting numId and ilvl independently, each taking the nearest
// declaration on the chain (same semantics as docling); ilvl defaults to 0.
// numId <= 0 means no numbering. Stops on cycles or more than 16 levels.
func (s *Styles) StyleNumbering(styleID string) (numID, ilvl int) {
	numID, ilvl = -1, 0
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		def, ok := s.defs[id]
		if !ok {
			break
		}
		if def.hasNumPr {
			if def.numID > 0 {
				return def.numID, ilvl
			}
			if def.numID == 0 {
				return 0, 0 // style explicitly clears numbering (numId=0)
			}
			ilvl = def.ilvl // when own numPr has only ilvl, it applies locally
		}
		id = def.basedOn
	}
	return -1, 0
}

// StyleAlign resolves a style's paragraph alignment: walks the basedOn chain,
// taking the nearest w:jc declaration; empty when undeclared anywhere on the
// chain. Stops on cycles or more than 16 levels.
func (s *Styles) StyleAlign(styleID string) string {
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		def, ok := s.defs[id]
		if !ok {
			break
		}
		if def.align != "" {
			return def.align
		}
		id = def.basedOn
	}
	return ""
}

// StyleChar resolves a paragraph style's character formatting: walks the
// basedOn chain, merging each property's nearest rPr declaration. Stops on
// cycles or more than 16 levels. Only declared fields are returned; theme
// defaults (docDefaults) are not resolved, so default-styled paragraphs stay
// unstyled rather than stamped with the document font.
func (s *Styles) StyleChar(styleID string) CharProps {
	var chain []CharProps
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		def, ok := s.defs[id]
		if !ok {
			break
		}
		if def.char.declared() {
			chain = append(chain, def.char)
		}
		id = def.basedOn
	}
	var out CharProps
	for i := len(chain) - 1; i >= 0; i-- {
		out = out.mergeFrom(chain[i])
	}
	return out
}

// RunChar resolves a character style's (w:rStyle) formatting over its basedOn
// chain, same nearest-declaration-wins semantics as StyleChar.
func (s *Styles) RunChar(styleID string) CharProps {
	var chain []CharProps
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		def, ok := s.charDefs[id]
		if !ok {
			break
		}
		if def.char.declared() {
			chain = append(chain, def.char)
		}
		id = def.basedOn
	}
	var out CharProps
	for i := len(chain) - 1; i >= 0; i-- {
		out = out.mergeFrom(chain[i])
	}
	return out
}

// TableAlign resolves a table style's paragraph alignment: walks the basedOn
// chain taking the nearest w:jc declaration; empty when undeclared. Stops on
// cycles or more than 16 levels.
func (s *Styles) TableAlign(styleID string) string {
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		if a, ok := s.tableAlign[id]; ok && a != "" {
			return a
		}
		id = s.tableBase[id]
	}
	return ""
}

// builtinHeadingLevel matches craft's built-in style name logic:
// after trim, the first 8 chars must be "heading " (ASCII case-insensitive),
// and the remainder must be a single digit 1..=9; returns digit minus one.
func builtinHeadingLevel(name string) int {
	name = strings.TrimSpace(name)
	if len(name) < 9 {
		return -1
	}
	if !strings.EqualFold(name[:8], "heading ") {
		return -1
	}
	rest := name[8:]
	if len(rest) != 1 || rest[0] < '1' || rest[0] > '9' {
		return -1
	}
	return int(rest[0] - '1')
}

// styleIDHeadingLevel is a fallback: returns the level when styleId is of the
// form "Heading1".."Heading9" (case-insensitive).
func styleIDHeadingLevel(id string) int {
	if len(id) != 8 || !strings.EqualFold(id[:7], "heading") {
		return -1
	}
	d := id[7]
	if d < '1' || d > '9' {
		return -1
	}
	return int(d - '1')
}
