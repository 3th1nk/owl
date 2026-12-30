// Package interpret implements a text-operator interpreter for PDF content
// streams: graphics state stack, text matrices, and show operators (Tj/TJ/'/")
// producing character facts (Unicode, page coordinates, font size). Format
// semantics follow ISO 32000 chapter 9; tolerant parsing follows
// hayro-interpret (Apache-2.0, see NOTICE). Graphics-paint operators consume
// operands but emit nothing; Type3 CharProcs are not executed, and Type3
// advance widths use /Widths * FontMatrix[0].
package interpret

import (
	"context"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Glyph is a character fact.
type Glyph struct {
	Text    string  // decoded text (output of one show operator)
	X, Y    float64 // user-space coordinates of the text start (origin bottom-left)
	X1      float64 // text end x (advanced by widths, origin bottom-left)
	Size    float64 // font size (Tf value, unscaled)
	FontRef string  // font resource name (e.g. /F1) for upstream font lookup
	// Logical is true when the whole text comes from a single code's
	// multi-character ToUnicode dst (ligature glyph dst, logical order per
	// spec); RTL line reversal leaves these characters unreversed.
	Logical bool
	// FontName is the font base name (/BaseFont) as a boldness signal for the assembly layer; may be empty.
	FontName string
	// Rotated is true when the text matrix contains a rotation component
	// (tm b != 0, e.g. arXiv vertical margin watermark stamps); skew (c != 0
	// shear only) does not count. The assembly layer excludes such text as
	// heading candidates.
	Rotated bool
	// SP is the /StructParents of the content stream producing this text (the
	// marked-content namespace key of a page or Form XObject); MCID is the
	// marked-content sequence number containing the text (innermost BDC with
	// an MCID, ISO 32000 14.6.2). Both are -1 when tracking is off or the
	// stream is untagged -- the Tagged PDF structure tree locates content by
	// (SP, MCID).
	SP   int
	MCID int
	// Untrusted is true when the decode produced this text without positive
	// mapping evidence (Unicode source missed, or identity CID passthrough
	// without any Unicode source); it does not change the text, but lets the
	// backend re-recognize such spans via OCR when one is injected.
	Untrusted bool
}

// FontProvider returns the font (with widths) for a resource name.
type FontProvider func(resourceName string) *font.Font

// TextStats summarizes font-decode outcomes across one page's content stream
// (Form XObjects included): the decode workload the text layer attempted and
// what it produced. The gap between them is page-level evidence of a silently
// broken text layer — decode attempts whose glyphs are skipped leave no Glyph
// facts, so line/span-level signals cannot see them.
type TextStats struct {
	ShowSegs       int // show-operator string segments processed (non-empty)
	ShowBytes      int // raw bytes fed to font decode
	EmptyDecodes   int // segments whose decode produced no text (glyph skipped)
	EmittedChars   int // runes carried by emitted glyphs
	UntrustedChars int // runes emitted without positive mapping evidence
	FFFDChars      int // emitted replacement-character runes
}

// Seg is a user-space line segment (a vector path product, for table border detection).
type Seg struct {
	X0, Y0, X1, Y1 float64
}

// pathPoint is a user-space point during path construction.
type pathPoint struct {
	x, y float64
}

// FontResolver resolves a font by resource name (resource dict -> font dict -> font.Font).
// It is structurally identical to FontProvider; the alias is kept for existing call sites.
type FontResolver = FontProvider

// ImagePlacementState is the drawing state in effect at an image Do placement:
// the media extraction's watermark signals (ISO 32000 8.7.5.2 / 8.3.2).
type ImagePlacementState struct {
	Alpha   float64 // ExtGState /ca non-stroking alpha (1 = opaque; <1 = watermark-shaped)
	Rotated bool    // CTM carries rotation/skew (b or c beyond epsilon; tiled watermarks rotate, pasted content is axis-aligned)
}

// FormProvider returns, by resource name, a Form XObject's content stream,
// transform matrix, local font table, object identity (id is used for cycle
// detection and must be stable per object, e.g. the *Stream pointer in the
// parse cache), and child provider (the Form's own /Resources/XObject for
// nested Do; nil means no child XObjects). xoRef resolves image resource
// names to object numbers in the same child dict (the image placement callback
// fetches streams by it; nil keeps the outer one). ok is false when the
// reference is missing (Do skips).
type FormProvider func(name string) (content []byte, matrix [6]float64, fonts FontProvider, child FormProvider, xoRef func(name string) (syntax.Ref, bool), id any, ok bool)

// gsState is the saved graphics state for q/Q (ISO 32000 8.2): the subset of
// state the interpreter tracks beyond its scalar fields.
type gsState struct {
	ctm   [6]float64
	alpha float64 // ExtGState /ca non-stroking alpha in effect (1 = opaque)
}

// Interpreter interprets a single page's content stream (may be several concatenated streams).
type Interpreter struct {
	forms FormProvider // Form XObject resolver callback; nil makes Do skip
	out   []Glyph
	paths []Seg

	ctx         context.Context // time budget (G4), injected via SetContext; nil means never cancelled
	err         error           // interruption reason (ctx cancelled); Run checks it and exits early
	activeForms map[any]bool    // active Form object identities: cycle pruning (depth limit does not bound breadth)
	ctm         [6]float64      // current transformation matrix
	alpha       float64         // current non-stroking alpha from gs (ISO 32000 8.7.5.2); 1 (opaque) until a gs sets it
	stack       []gsState
	tmSet       bool
	tm          [6]float64 // text matrix
	tlm         [6]float64 // text line matrix
	leading     float64
	tf          string // current font resource name
	tfSize      float64
	tz          float64 // horizontal scaling (percent)
	tc          float64 // character spacing (Tc)
	tw          float64 // word spacing (Tw)
	fonts       FontProvider
	depth       int // Form nesting depth
	maxOut      int

	spResolver     func(id any) int                                                           // object identity -> /StructParents; nil disables marked-content tracking
	propsRes       func(id any, name string) *syntax.Dict                                     // /Properties resource lookup (DP and named BDC)
	xoRef          func(name string) (syntax.Ref, bool)                                       // current stream XObject name -> object number; nil disables resolution
	gsRes          func(name string) syntax.Object                                            // current stream ExtGState name -> gs dict object (resolved by the caller's resolve); nil disables gs
	imagePlacement func(name string, bbox [4]float64, ref syntax.Ref, st ImagePlacementState) // image placement callback; nil disables tracking
	curID          any                                                                        // object identity of the current content stream (page dict or Form stream)
	sp             int                                                                        // current stream /StructParents; -1 if untagged
	mcid           int                                                                        // active MCID (innermost BDC with an MCID); -1 if none
	mcidPrev       []int                                                                      // marked-content nesting stack: BDC pushes the old value, EMC pops
	mcActual       []*mcActualText                                                            // marked-content ActualText stack: BDC pushes per level, EMC pops

	path      []pathPoint // current path points (under construction)
	stats     TextStats   // decode workload vs production (TextStats)
	pathRect  *[4]float64 // rectangle built by re (x y w h); nil for non-rect paths
	hasStroke bool        // whether this path has line segments (vs a single point)
}

// mcActualText holds one marked-content level's replacement text (ISO 32000
// 14.11.2.2: /Span<</ActualText ...>> BDC declares replacement text for the
// sequence, e.g. typesetting soft hyphens or ligature expansion; text need not
// correspond 1:1 to visible glyphs).
type mcActualText struct {
	text string
	used bool // first glyph has already carried the replacement text
}

// maxOperands caps the operand buffer: prevents allocation blowup when a
// garbage content stream only accumulates numbers without operators (measured
// on the full corpus poppler-90-0-fuzzed).
const maxOperands = 100_000

// maxDepth limits q/Q nesting and Form XObject recursion.
const maxDepth = 64

// thinStroke is the max thickness (pt) for a filled rectangle to count as a line segment (common table-border drawing).
const thinStroke = 3.0

// SetForms sets the Form XObject resolver callback (nil makes Do skip).
func (in *Interpreter) SetForms(fp FormProvider) { in.forms = fp }

// New creates an interpreter with the initial CTM inherited from the page
// (e.g. a rotated page's matrix). A nil fonts (missing page resources) is
// replaced by a resolver that always returns nil -- decoding falls back to
// Latin-1, and calling a nil function would panic.
func New(initialCTM [6]float64, fonts FontProvider, maxGlyphs int) *Interpreter {
	if fonts == nil {
		fonts = func(string) *font.Font { return nil }
	}
	return &Interpreter{ctm: initialCTM, alpha: 1, fonts: fonts, tz: 100, maxOut: maxGlyphs, activeForms: map[any]bool{}, sp: -1, mcid: -1}
}

// SetStructParents enables marked-content tracking: a callback mapping object
// identity (page dict or Form stream) -> that stream's /StructParents. Once
// set, Glyph carries SP/MCID (the content location keys of the Tagged PDF
// structure tree); otherwise both stay -1 with zero overhead.
func (in *Interpreter) SetStructParents(fn func(id any) int) { in.spResolver = fn }

// SetProperties injects /Properties resource lookup (current stream object
// identity -> resource name -> property dict), so DP and named BDC can get MCID.
func (in *Interpreter) SetProperties(fn func(id any, name string) *syntax.Dict) { in.propsRes = fn }

// SetIdentity sets the page-level content stream's object identity and refreshes
// /StructParents; runForm switches it automatically when entering a Form.
func (in *Interpreter) SetIdentity(id any) {
	in.curID = id
	if in.spResolver != nil {
		in.sp = in.spResolver(id)
	}
}

// SetImagePlacement registers the image placement callback: when a Do XObject
// is not resolved as a Form (i.e. an image/non-Form object) and its object
// number resolves in the current stream's resources, invoke with the resource
// name, the page bounding box of the unit square transformed by CTM, and the
// drawing state in effect at the Do (media extraction uses it as the watermark
// signal -- semi-transparent or rotated placements are watermark-shaped).
// Tagged PDF /Alt linked to an image via OBJR /Obj can participate in reading
// order by geometry; Media extraction fetches the stream by object number.
// Images inside Form XObjects also trigger it after runForm swaps in the child
// provider -- their names live in the Form's own resource dict, which the
// page-level dict cannot resolve.
func (in *Interpreter) SetImagePlacement(fn func(name string, bbox [4]float64, ref syntax.Ref, st ImagePlacementState)) {
	in.imagePlacement = fn
}

// SetXObjectRefs sets page-level XObject resource name -> object number
// resolution; runForm swaps it for the Form's /Resources/XObject resolution on entry.
func (in *Interpreter) SetXObjectRefs(fn func(name string) (syntax.Ref, bool)) { in.xoRef = fn }

// SetExtGStates sets the current stream's ExtGState resource name -> gs dict
// object lookup (the object may be an indirect reference; the caller resolves
// it in Run's resolve). nil disables the gs operator. Form-level ExtGState
// tables are not swapped: a gs inside a Form keeps the inherited alpha (the
// dominant watermark shape sets gs at page level before the Form/image Do).
func (in *Interpreter) SetExtGStates(fn func(name string) syntax.Object) { in.gsRes = fn }

// SetContext injects a time budget: Run/Do loops check for cancellation and
// exit early while retaining collected Glyph/Paths (page degradation keeping
// collected content).
func (in *Interpreter) SetContext(ctx context.Context) { in.ctx = ctx }

// Err returns the interruption reason (ctx cancellation); nil on normal completion.
func (in *Interpreter) Err() error { return in.err }

// Glyphs returns the character facts.
func (in *Interpreter) Glyphs() []Glyph { return in.out }

// TextStats returns the accumulated font-decode statistics (page level,
// Forms included).
func (in *Interpreter) TextStats() TextStats { return in.stats }

// Paths returns the vector path segment set.
func (in *Interpreter) Paths() []Seg { return in.paths }

// transform applies CTM to path coordinates, producing user space.
func (in *Interpreter) transform(x, y float64) pathPoint {
	return pathPoint{
		x: in.ctm[0]*x + in.ctm[2]*y + in.ctm[4],
		y: in.ctm[1]*x + in.ctm[3]*y + in.ctm[5],
	}
}

// Run interprets one content stream. operands is the operand buffer, cleared per operator.
func (in *Interpreter) Run(content []byte, resolve func(syntax.Object) syntax.Object) {
	p := &contentParser{src: content}
	var operands []syntax.Object

	endOp := func(op string) {
		in.apply(op, operands, resolve)
		operands = operands[:0]
	}

	for {
		if in.ctx != nil && in.ctx.Err() != nil {
			in.err = in.ctx.Err()
			return
		}
		p.skipSpace()
		if p.pos >= len(p.src) {
			if len(operands) > 0 {
				operands = operands[:0]
			}
			return
		}
		c := p.src[p.pos]
		switch {
		case c == '/' || c == '(' || c == '[' || c == '<' || c == '+' || c == '-' ||
			c == '.' || (c >= '0' && c <= '9'):
			if v, ok := p.parseOperand(); ok {
				if len(operands) >= maxOperands {
					operands = operands[:0] // garbage stream stacking numbers without operators: drop and restart
				}
				operands = append(operands, v)
			}
		default:
			kw := p.parseName()
			if kw != "" {
				endOp(kw)
			} else {
				p.pos++ // Stray delimiter like ]: parseName does not consume it; force advance to avoid a zero-advance loop
			}
		}
	}
}

// apply executes one operator.
func (in *Interpreter) apply(op string, operands []syntax.Object, resolve func(syntax.Object) syntax.Object) {
	nums := func(n int) []float64 {
		out := make([]float64, n)
		for i := 0; i < n && i < len(operands); i++ {
			out[i] = toNum(operands[i])
		}
		return out
	}
	strOf := func(v syntax.Object) []byte {
		if s, ok := v.(syntax.String); ok {
			return s
		}
		return nil
	}

	switch op {
	case "q": // save graphics state
		if len(in.stack) < maxDepth {
			in.stack = append(in.stack, gsState{ctm: in.ctm, alpha: in.alpha})
		}
	case "Q": // restore
		if len(in.stack) > 0 {
			s := in.stack[len(in.stack)-1]
			in.ctm, in.alpha = s.ctm, s.alpha
			in.stack = in.stack[:len(in.stack)-1]
		}
	case "cm":
		if m := nums(6); len(m) == 6 {
			in.ctm = mul([6]float64(m), in.ctm)
		}
	case "gs": // set graphics state from an ExtGState dict (ISO 32000 8.7.5.2)
		// Only /ca (non-stroking alpha) is consumed: media extraction uses it as
		// the watermark signal. Missing dict, name or value leaves the current
		// state; values are clamped to [0,1].
		if name, ok := operands[0].(syntax.Name); ok && in.gsRes != nil {
			if d, _ := resolve(in.gsRes(string(name))).(*syntax.Dict); d != nil {
				if v, ok := d.Get("ca").(syntax.Int); ok {
					in.alpha = clamp01(float64(v))
				} else if v, ok := d.Get("ca").(syntax.Real); ok {
					in.alpha = clamp01(float64(v))
				}
			}
		}
	case "BT":
		in.tmSet = false
		in.leading = 0
	case "Tf":
		if len(operands) >= 2 {
			if name, ok := operands[0].(syntax.Name); ok {
				in.tf = string(name)
			}
			in.tfSize = toNum(operands[1])
		}
	case "TL":
		if m := nums(1); len(m) == 1 {
			in.leading = m[0]
		}
	case "Tc":
		if m := nums(1); len(m) == 1 {
			in.tc = m[0]
		}
	case "Tw":
		if m := nums(1); len(m) == 1 {
			in.tw = m[0]
		}
	case "Tz":
		if m := nums(1); len(m) == 1 {
			in.tz = m[0]
		}
	case "Td":
		if m := nums(2); len(m) == 2 {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.newLine(m[0], m[1])
		}
	case "TD":
		if m := nums(2); len(m) == 2 {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.leading = -m[1]
			in.newLine(m[0], m[1])
		}
	case "Tm":
		if m := nums(6); len(m) == 6 {
			in.tm = [6]float64(m)
			in.tlm = in.tm
			in.tmSet = true
		}
	case "T*":
		if !in.tmSet {
			in.resetTextLine()
		}
		in.newLine(0, -in.leading)
	case "Tj", "'", `"`:
		if op == "'" {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.newLine(0, -in.leading)
		} else if op == `"` {
			if len(operands) >= 3 {
				if !in.tmSet {
					in.resetTextLine()
				}
				in.newLine(0, -toNum(operands[2]))
			}
		}
		// The last operand is the string (' and " numeric operands are leading/char spacing).
		if s := strOf(lastOperand(operands, -1)); s != nil {
			in.showText(s)
		}
	case "TJ":
		if arr, ok := lastOperand(operands, -1).(syntax.Array); ok {
			for _, item := range arr {
				switch it := item.(type) {
				case syntax.String:
					in.showText(it)
				case syntax.Int:
					in.shiftText(float64(it))
				case syntax.Real:
					in.shiftText(float64(it))
				}
			}
		}
	case "m": // moveto: start a new subpath
		if m := nums(2); len(m) == 2 {
			in.endSubpath()
			pt := in.transform(m[0], m[1])
			in.path = append(in.path, pt)
			in.hasStroke = false
		}
	case "l": // lineto
		if m := nums(2); len(m) == 2 && len(in.path) > 0 {
			in.path = append(in.path, in.transform(m[0], m[1]))
			in.hasStroke = true
		}
	case "c", "v", "y": // curve: approximate with a line to the endpoint (table borders do not use curves)
		if m := nums(6); len(m) == 6 && len(in.path) > 0 {
			in.path = append(in.path, in.transform(m[4], m[5]))
			in.hasStroke = true
		} else if m := nums(4); op == "v" || op == "y" {
			if len(in.path) > 0 {
				in.path = append(in.path, in.transform(m[2], m[3]))
				in.hasStroke = true
			}
		}
	case "h": // close current subpath
		if len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
	case "re": // rectangle: four corners as a closed path
		if m := nums(4); len(m) == 4 {
			in.endSubpath()
			x, y, w, h := m[0], m[1], m[2], m[3]
			pts := []pathPoint{
				in.transform(x, y),
				in.transform(x+w, y),
				in.transform(x+w, y+h),
				in.transform(x, y+h),
			}
			in.path = append(in.path, pts...)
			in.path = append(in.path, pts[0])
			in.hasStroke = true
			in.pathRect = &[4]float64{x, y, w, h}
		}
	case "S", "s": // stroke (s closes first)
		if op == "s" && len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
		in.emitPath(true, false)
	case "f", "F", "f*": // fill: thin rectangles count as line segments
		in.emitPath(false, true)
	case "B", "B*", "b", "b*": // fill + stroke
		if op == "b" && len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
		in.emitPath(true, true)
	case "n": // no paint: discard path
		in.endSubpath()
	case "Do":
		if len(operands) >= 1 && in.forms != nil && in.depth < maxDepth {
			if name, ok := operands[0].(syntax.Name); ok {
				if in.ctx != nil && in.ctx.Err() != nil {
					in.err = in.ctx.Err()
					return
				}
				if !in.runForm(string(name)) && in.imagePlacement != nil {
					// Non-Form XObject (image): callback with the page bbox of the
					// unit square transformed by CTM. bbox = [x0, y0, x1, y1]
					// (user space). The name must resolve to an object number in
					// the current stream resources (page-level SetXObjectRefs or
					// Form child swap), otherwise skip.
					a := in.transform(0, 0)
					b := in.transform(1, 1)
					c := in.transform(0, 1)
					d := in.transform(1, 0)
					minX := math.Min(math.Min(a.x, b.x), math.Min(c.x, d.x))
					maxX := math.Max(math.Max(a.x, b.x), math.Max(c.x, d.x))
					minY := math.Min(math.Min(a.y, b.y), math.Min(c.y, d.y))
					maxY := math.Max(math.Max(a.y, b.y), math.Max(c.y, d.y))
					if in.xoRef != nil {
						if ref, ok := in.xoRef(string(name)); ok {
							st := ImagePlacementState{Alpha: in.alpha, Rotated: in.rotatedCTM()}
							in.imagePlacement(string(name), [4]float64{minX, minY, maxX, maxY}, ref, st)
						}
					}
				}
			}
		}
	case "BMC":
		// Marked-content sequence start (no property dict, ISO 32000 Table
		// 320): push paired with EMC so an inner /Artifact BMC ... EMC does
		// not pop an outer BDC's MCID and ActualText early.
		in.mcidPrev = append(in.mcidPrev, in.mcid)
		in.mcActual = append(in.mcActual, nil)
	case "BDC", "DP":
		// Marked-content sequence start (ISO 32000 14.6.2): property dict or
		// /Properties resource name; MCID is in the dict. When nested, the
		// innermost one with an MCID wins -- style tags without MCID (e.g. a
		// Span inside a heading) do not shadow the outer content item.
		in.mcidPrev = append(in.mcidPrev, in.mcid)
		var pd *syntax.Dict
		if len(operands) >= 2 {
			var props syntax.Object
			switch t := operands[1].(type) {
			case *syntax.Dict:
				props = t
			case syntax.Name:
				props = in.lookupProps(string(t))
			case syntax.String:
				props = in.lookupProps(string(t))
			}
			pd, _ = props.(*syntax.Dict)
		}
		if pd != nil {
			if v, ok := pd.Get("MCID").(syntax.Int); ok && int(v) >= 0 {
				in.mcid = int(v)
			}
		}
		if op == "BDC" {
			// /ActualText (14.11.2.2): declares replacement text for this
			// sequence's content (independent of MCID tracking; Spans without
			// MCID can declare it too; soft-hyphen typesetting case, same
			// semantics as poppler's beginActualText).
			var act *mcActualText
			if pd != nil {
				if s, ok := pd.Get("ActualText").(syntax.String); ok {
					if text := syntax.TextString(s); text != "" {
						act = &mcActualText{text: text}
					}
				}
			}
			in.mcActual = append(in.mcActual, act)
		}
	case "EMC":
		// Marked-content sequence end: restore outer MCID and ActualText.
		if len(in.mcidPrev) > 0 {
			in.mcid = in.mcidPrev[len(in.mcidPrev)-1]
			in.mcidPrev = in.mcidPrev[:len(in.mcidPrev)-1]
		}
		if len(in.mcActual) > 0 {
			in.mcActual = in.mcActual[:len(in.mcActual)-1]
		}
	case "BI":
		// Inline images are handled outside contentParser.parseOperand: skip to EI.
	}
}

// lookupProps resolves marked-content properties via /Properties (current
// stream identity included; page and Form each have their own resource tables).
func (in *Interpreter) lookupProps(name string) syntax.Object {
	if in.propsRes == nil {
		return nil
	}
	return in.propsRes(in.curID, name)
}

// endSubpath discards the path under construction.
func (in *Interpreter) endSubpath() {
	in.path = in.path[:0]
	in.pathRect = nil
	in.hasStroke = false
}

// emitPath emits the current path's segments and clears it. stroke marks
// stroking operators (emit every edge); fillRect allows thin rectangles from
// fill operators.
func (in *Interpreter) emitPath(stroke, fillRect bool) {
	defer in.endSubpath()
	if len(in.path) < 2 {
		return
	}
	thinRect := false
	if !stroke && in.pathRect != nil {
		// Fill: only thin rectangles (table-border drawing) yield segments.
		if in.pathRect[2] <= thinStroke || in.pathRect[3] <= thinStroke {
			thinRect = true
		}
	}
	if !stroke && !thinRect {
		return
	}
	if len(in.paths) > 200_000 {
		return
	}
	for i := 1; i < len(in.path); i++ {
		a, b := in.path[i-1], in.path[i]
		in.paths = append(in.paths, Seg{X0: a.x, Y0: a.y, X1: b.x, Y1: b.y})
	}
}

// runForm recursively interprets a Form XObject: content stream, /Matrix
// pre-multiplied into CTM, local font table override. Text and path output
// merge into the same interpretation result. Re-entering the same Form object
// (cycle A -> B -> A) is pruned immediately -- maxDepth only bounds depth, and
// a cycle would expand exponentially within that depth and hang. Cycle
// detection uses object identity, not resource name: same-named Form chains
// of different objects are valid nesting (Acrobat FillSign's three-level Fm0
// chain, see issue19484_1), so pruning by name would false-positive. While
// inside a Form, Do name resolution switches to its child provider (the Form's
// own /Resources/XObject, matching pdf.js's resource stack semantics) and
// restores on exit.
func (in *Interpreter) runForm(name string) bool {
	content, matrix, fonts, child, xoRef, id, ok := in.forms(name)
	if !ok || len(content) == 0 {
		return false
	}
	if in.activeForms[id] {
		return true
	}
	in.activeForms[id] = true
	defer delete(in.activeForms, id)
	savedForms, savedXO := in.forms, in.xoRef
	if child != nil {
		in.forms = child
		if xoRef != nil {
			in.xoRef = xoRef
		}
	}
	defer func() { in.forms, in.xoRef = savedForms, savedXO }()
	// Save current state: CTM, alpha, text matrices, font, marked-content state.
	savedCTM, savedAlpha, savedTM, savedTLM, savedTmSet := in.ctm, in.alpha, in.tm, in.tlm, in.tmSet
	savedTF, savedTFSize, savedFonts := in.tf, in.tfSize, in.fonts
	savedID, savedSP, savedMCID, savedPrev := in.curID, in.sp, in.mcid, in.mcidPrev

	in.ctm = mul(matrix, in.ctm)
	if fonts != nil {
		in.fonts = fonts
	}
	// Form content streams have an independent marked-content namespace: MCID
	// sequences do not cross streams, so the stack is cleared and SP swapped
	// (matching poppler's per-Form Gfx semantics).
	in.mcidPrev = nil
	in.mcid = -1
	if in.spResolver != nil {
		in.curID = id
		in.sp = in.spResolver(id)
	}
	in.depth++
	in.Run(content, nil)
	in.depth--

	in.ctm, in.alpha, in.tm, in.tlm, in.tmSet = savedCTM, savedAlpha, savedTM, savedTLM, savedTmSet
	in.tf, in.tfSize, in.fonts = savedTF, savedTFSize, savedFonts
	in.curID, in.sp, in.mcid, in.mcidPrev = savedID, savedSP, savedMCID, savedPrev
	return true
}

// clamp01 clamps a value to [0,1] (ExtGState alpha range).
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// rotateEps is the CTM b/c magnitude above which a placement counts as
// rotated/skewed (sin(0.06 deg) scale; rounding artifacts like 1e-15 do not
// trigger it, watermarks rotate by degrees).
const rotateEps = 1e-3

// rotatedCTM reports whether the current CTM's linear part carries rotation or
// skew (b or c beyond epsilon). Pasted content (photos, signatures, seals in
// table cells) is axis-aligned; tiled image watermarks typically rotate.
func (in *Interpreter) rotatedCTM() bool {
	return math.Abs(in.ctm[1]) > rotateEps || math.Abs(in.ctm[2]) > rotateEps
}

// resetTextLine initializes the text matrix for tolerant parsing of Tm without BT.
func (in *Interpreter) resetTextLine() {
	in.tm = [6]float64{1, 0, 0, 1, 0, 0}
	in.tlm = in.tm
	in.tmSet = true
}

// newLine translates the line matrix by (tx, ty).
func (in *Interpreter) newLine(tx, ty float64) {
	in.tlm = mul([6]float64{1, 0, 0, 1, tx, ty}, in.tlm)
	in.tm = in.tlm
}

// showText emits character facts for one show operator and precisely advances
// the text matrix by widths (ISO 32000 9.4.4: tx = (w/1000 * Tfs + Tc + Tw*isSpace) * Th).
func (in *Interpreter) showText(data []byte) {
	if len(in.out) >= in.maxOut {
		in.advanceText(data)
		return
	}
	startX, startY := in.textOrigin()
	startTm := in.tm

	if len(data) > 0 {
		in.stats.ShowSegs++
		in.stats.ShowBytes += len(data)
	}
	text := ""
	logical := false
	untrusted := false
	fontName := ""
	if f := in.fonts(in.tf); f != nil {
		text, logical, untrusted = f.DecodeExState(data)
		fontName = f.Name
	} else {
		// No font resource at all: raw byte passthrough, mapping unproven.
		text = strings.Map(func(r rune) rune {
			if r < 0x20 {
				return -1
			}
			return r
		}, string(data))
		untrusted = true
	}
	// Whitespace-only segments (standalone space glyphs inside TJ are normal
	// typesetting for word separation) still emit glyphs: dropping them glues
	// words together (arial_unicode_en_cidfont's <0001> space segment); poppler
	// also keeps them. Only empty decode results are skipped.
	if text == "" {
		in.stats.EmptyDecodes++
		in.advanceText(data)
		return
	}

	endTm := mul(translate(in.advanceText(data), 0), startTm)
	endX := in.ctm[0]*endTm[4] + in.ctm[2]*endTm[5] + in.ctm[4]

	size := in.currentSize()
	// Marked-content /ActualText (ISO 32000-1 14.9.4 / 14.11.2.2): an outer
	// declaration replaces its whole subtree (including nested BDCs); the first
	// emitted glyph carries it and the rest are emptied (geometry advance is
	// kept, matching poppler's ActualText nesting-count semantics and the
	// structure tree /ActualText convention).
	for i := 0; i < len(in.mcActual); i++ {
		if act := in.mcActual[i]; act != nil {
			if act.used {
				text = ""
			} else {
				// /ActualText is explicit replacement text: mapping evidence is moot.
				text = act.text
				logical = true
				untrusted = false
				act.used = true
			}
			break
		}
	}
	in.out = append(in.out, Glyph{Text: text, X: startX, Y: startY, X1: endX, Size: size, FontRef: in.tf, Logical: logical, FontName: fontName, Rotated: startTm[1] != 0, SP: in.sp, MCID: in.mcid, Untrusted: untrusted})
	for _, r := range text {
		if r == 0xFFFD {
			in.stats.FFFDChars++
		}
	}
	in.stats.EmittedChars += utf8.RuneCountInString(text)
	if untrusted {
		in.stats.UntrustedChars += utf8.RuneCountInString(text)
	}
}

// advanceText advances the text matrix by widths and returns the horizontal advance in user space.
func (in *Interpreter) advanceText(data []byte) float64 {
	f := in.fonts(in.tf)
	th := in.tz / 100
	var total float64
	ws := 1.0 / 1000
	if f != nil {
		ws = f.AdvanceScale()
	}
	if f != nil && f.Kind == font.KindType0 {
		for i := 0; i+1 < len(data); i += 2 {
			cid := int(data[i])<<8 | int(data[i+1])
			w := f.GlyphWidth(cid)
			total += w*ws*in.tfSize + in.tc
		}
	} else {
		for _, c := range data {
			w := 500.0
			if f != nil {
				w = f.GlyphWidth(int(c))
			}
			total += w*ws*in.tfSize + in.tc
			if c == 32 {
				total += in.tw
			}
		}
	}
	total *= th
	in.tm = mul([6]float64{1, 0, 0, 1, total, 0}, in.tm)
	return total
}

// textOrigin returns the text matrix origin transformed to user space by CTM.
func (in *Interpreter) textOrigin() (float64, float64) {
	return in.ctm[0]*in.tm[4] + in.ctm[2]*in.tm[5] + in.ctm[4],
		in.ctm[1]*in.tm[4] + in.ctm[3]*in.tm[5] + in.ctm[5]
}

// currentSize returns the current font size scaled by CTM.
func (in *Interpreter) currentSize() float64 {
	size := in.tfSize * math.Hypot(in.ctm[0]*in.tm[0]+in.ctm[1]*in.tm[1],
		in.ctm[2]*in.tm[0]+in.ctm[3]*in.tm[1])
	if size == 0 {
		size = in.tfSize
	}
	return size
}

// shiftText translates the text matrix along the text line (TJ number: -v/1000 * Tfs * Th).
func (in *Interpreter) shiftText(v float64) {
	tx := -v / 1000 * in.tfSize * (in.tz / 100)
	in.tm = mul([6]float64{1, 0, 0, 1, tx, 0}, in.tm)
}

// translate builds a translation matrix.
func translate(tx, ty float64) [6]float64 {
	return [6]float64{1, 0, 0, 1, tx, ty}
}

// mul computes the matrix product a * b (PDF row-vector convention).
func mul(a, b [6]float64) [6]float64 {
	return [6]float64{
		a[0]*b[0] + a[1]*b[2],
		a[0]*b[1] + a[1]*b[3],
		a[2]*b[0] + a[3]*b[2],
		a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4],
		a[4]*b[1] + a[5]*b[3] + b[5],
	}
}

// toNum leniently extracts a number.
func toNum(v syntax.Object) float64 {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t)
	case syntax.Real:
		return float64(t)
	}
	return 0
}

// lastOperand returns the i-th operand from the end (i=-1 is last), or nil if out of range.
func lastOperand(l []syntax.Object, i int) syntax.Object {
	idx := len(l) + i
	if idx < 0 || idx >= len(l) {
		return nil
	}
	return l[idx]
}

// contentParser is the content-stream lexer: operands and operator names.
type contentParser struct {
	src []byte
	pos int
}

func (p *contentParser) skipSpace() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == 0 || c == 0xC {
			p.pos++
			continue
		}
		return
	}
}

// parseOperand parses one operand (name/string/array/number).
// Arrays may nest; inline images (BI...EI) are unsupported and skipped to EI.
func (p *contentParser) parseOperand() (syntax.Object, bool) {
	c := p.src[p.pos]
	switch c {
	case '/':
		p.pos++
		start := p.pos
		for p.pos < len(p.src) && isRegularContent(p.src[p.pos]) {
			p.pos++
		}
		return syntax.Name(p.src[start:p.pos]), true
	case '(':
		// Literal string: handle escapes (\ddd octal, \n\r\t\b\f, \( \) \\, line
		// continuation) -- invisible text (Tr 3) + custom-cmap font TJ strings
		// rely on octal escapes; without decoding the whole run emits literal
		// escape text (issue7101).
		depth := 1 // starting '(' already consumed
		var buf []byte
		p.pos++
		for p.pos < len(p.src) {
			ch := p.src[p.pos]
			if ch == '\\' {
				p.pos++
				if p.pos >= len(p.src) {
					return nil, false
				}
				e := p.src[p.pos]
				switch e {
				case 'n':
					buf = append(buf, '\n')
				case 'r':
					buf = append(buf, '\r')
				case 't':
					buf = append(buf, '\t')
				case 'b':
					buf = append(buf, 8)
				case 'f':
					buf = append(buf, 0xC)
				case '(', ')', '\\':
					buf = append(buf, e)
				case '\r': // line continuation
					if p.pos+1 < len(p.src) && p.src[p.pos+1] == '\n' {
						p.pos++
					}
				case '\n':
					// line continuation
				default:
					if e >= '0' && e <= '7' {
						v := int(e - '0')
						n := 1
						for n < 3 && p.pos+1 < len(p.src) && p.src[p.pos+1] >= '0' && p.src[p.pos+1] <= '7' {
							p.pos++
							v = v*8 + int(p.src[p.pos]-'0')
							n++
						}
						buf = append(buf, byte(v&0xFF))
					} else {
						buf = append(buf, e)
					}
				}
				p.pos++
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					p.pos++
					return syntax.String(buf), true
				}
			}
			buf = append(buf, ch)
			p.pos++
		}
		return nil, false
	case '[':
		p.pos++
		arr := syntax.Array{}
		for {
			p.skipSpace()
			if p.pos >= len(p.src) {
				return arr, true
			}
			if p.src[p.pos] == ']' {
				p.pos++
				return arr, true
			}
			if v, ok := p.parseOperand(); ok {
				arr = append(arr, v)
			}
		}
	case '<':
		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '<' {
			// Inline dict (property dict of BDC/DP etc.): parse key/value pairs;
			// MCID lives here. Keys are names, values any operand; malformed
			// streams (key without value, unclosed) close with what exists, and
			// every branch guarantees progress.
			p.pos += 2
			dict := syntax.NewDict()
			for {
				p.skipSpace()
				if p.pos >= len(p.src) {
					return dict, true
				}
				if p.src[p.pos] == '>' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
					p.pos += 2
					return dict, true
				}
				key, ok := p.parseOperand()
				if !ok {
					continue
				}
				name, isName := key.(syntax.Name)
				p.skipSpace()
				if p.pos >= len(p.src) {
					return dict, true
				}
				if p.src[p.pos] == '>' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
					p.pos += 2
					return dict, true
				}
				val, ok := p.parseOperand()
				if !ok {
					continue
				}
				if isName && val != nil {
					dict.Set(string(name), val)
				}
			}
		}
		// Hex string.
		p.pos++
		start := p.pos
		for p.pos < len(p.src) && p.src[p.pos] != '>' {
			p.pos++
		}
		out := hexToBytes(string(p.src[start:p.pos]))
		p.pos++
		return syntax.String(out), true
	default:
		start := p.pos
		for p.pos < len(p.src) {
			ch := p.src[p.pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '/' ||
				ch == '(' || ch == '[' || ch == '<' || ch == ']' || ch == '>' {
				break
			}
			p.pos++
		}
		if p.pos == start { // First char is a delimiter (e.g. stray ) in an array): empty token; force advance to avoid zero progress
			p.pos++
			return nil, false
		}
		token := string(p.src[start:p.pos])
		if f, err := strconv.ParseFloat(token, 64); err == nil {
			if f == math.Trunc(f) && !strings.ContainsAny(token, ".eE") {
				return syntax.Int(int64(f)), true
			}
			return syntax.Real(f), true
		}
		// Non-numeric token (operator in operand position) is treated as a name and ignored by apply.
		return syntax.Name(token), true
	}
}

// parseName consumes one operator name (a regular character sequence).
func (p *contentParser) parseName() string {
	start := p.pos
	for p.pos < len(p.src) && isRegularContent(p.src[p.pos]) {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

// isRegularContent reports whether c is a regular content-stream lexer char
// (excluding operator-delimiting whitespace and brackets; '>' is a spec
// delimiter -- in a dict /Name>>, the name must end at >, or the whole stream
// gets swallowed into one name).
func isRegularContent(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', 0, 0xC, '/', '(', '[', '<', ']', '>':
		return false
	}
	return true
}

// hexToBytes decodes hex (odd trailing nibble padded with 0).
func hexToBytes(s string) []byte {
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n\f", r) {
			return -1
		}
		return r
	}, s)
	if len(clean)%2 == 1 {
		clean += "0"
	}
	out := make([]byte, len(clean)/2)
	for i := 0; i < len(out); i++ {
		hi := hexDigit(clean[i*2])
		lo := hexDigit(clean[i*2+1])
		if hi < 0 || lo < 0 {
			return nil
		}
		out[i] = byte(hi<<4 | lo)
	}
	return out
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
