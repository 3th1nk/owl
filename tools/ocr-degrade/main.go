// ocr-degrade runs a single-variable OCR degradation evaluation: for each PDF
// page it renders at each requested DPI, applies one image transform per arm
// (clean, 90/180/270 rotation, small skew), runs the embedded OCR engine and
// compares the recognized text with the PDF's digital text layer (CER and
// token F1). The same pages, engine and metric are used for every arm.
//
// Usage:
//
//	ocr-degrade [-dpi 200,300] [-arms clean,rot180,skew2] [-pages 1] [-max-docs 4] <pdf>...
package main

import (
	"context"
	"flag"
	"fmt"
	"image"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
	"github.com/3th1nk/owl/ocr"
)

func main() {
	dpiList := flag.String("dpi", "200,300", "comma-separated render DPI values")
	arms := flag.String("arms", "clean,rot90,rot180,rot270,skew2,skew5,blur,noise,lowcontrast,uneven,invert,watermark", "comma-separated degradations")
	pages := flag.Int("pages", 1, "pages per PDF (first N)")
	maxDocs := flag.Int("max-docs", 0, "limit corpus PDFs (0 = all)")
	verbose := flag.Bool("v", false, "print per-document metrics")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: ocr-degrade [-dpi 200,300] [-arms clean,...] [-pages 1] [-max-docs N] <pdf>...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	dpis, err := parseDPIs(*dpiList)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ocr-degrade:", err)
		os.Exit(1)
	}
	armNames := strings.Split(*arms, ",")
	for _, a := range armNames {
		if !knownArm(a) {
			fmt.Fprintf(os.Stderr, "ocr-degrade: unknown arm %q\n", a)
			os.Exit(1)
		}
	}
	eng, err := ocr.New()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ocr-degrade: init OCR engine:", err)
		os.Exit(1)
	}
	defer eng.Close()
	ctx := context.Background()
	paths := flag.Args()
	if *maxDocs > 0 && len(paths) > *maxDocs {
		paths = paths[:*maxDocs]
	}
	fmt.Printf("%-8s %-8s %6s %8s %8s\n", "dpi", "arm", "docs", "CER", "tokenF1")
	for _, dpi := range dpis {
		for _, arm := range armNames {
			var cerSum, f1Sum float64
			n := 0
			for _, path := range paths {
				c, f, ok := evalPage(ctx, eng, path, dpi, arm, *pages)
				if !ok {
					continue
				}
				cerSum += c
				f1Sum += f
				n++
				if *verbose {
					fmt.Printf("  %-50s dpi=%d arm=%-7s CER=%.4f F1=%.4f\n", short(path), dpi, arm, c, f)
				}
			}
			if n == 0 {
				fmt.Printf("%-8d %-8s %6d %8s %8s\n", dpi, arm, 0, "-", "-")
				continue
			}
			fmt.Printf("%-8d %-8s %6d %8.4f %8.4f\n", dpi, arm, n, cerSum/float64(n), f1Sum/float64(n))
		}
	}
}

func parseDPIs(s string) ([]int, error) {
	var out []int
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("bad dpi %q", p)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no dpi values")
	}
	return out, nil
}

func knownArm(s string) bool {
	switch s {
	case "clean", "rot90", "rot180", "rot270", "skew2", "skew5",
		"blur", "noise", "lowcontrast", "uneven", "invert", "watermark":
		return true
	}
	return false
}

func short(path string) string {
	b := []rune(path)
	if len(b) > 50 {
		return "..." + string(b[len(b)-47:])
	}
	return path
}

// evalPage renders page pages-1 (0-based 0 = first page) of path at dpi,
// applies arm, OCRs the image and compares with the digital text layer.
func evalPage(ctx context.Context, eng *ocr.Engine, path string, dpi int, arm string, pages int) (float64, float64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), "")
	if err != nil {
		return 0, 0, false
	}
	root := pdf.Root()
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return 0, 0, false
	}
	pgs := collectPages(pdf, pagesDict, 0)
	if len(pgs) == 0 {
		return 0, 0, false
	}
	pageIdx := 0
	if pages > 1 {
		pageIdx = pages - 1
	}
	if pageIdx >= len(pgs) {
		pageIdx = len(pgs) - 1
	}
	pg, err := raster.RenderPage(pdf, pgs[pageIdx], raster.Options{DPI: float64(dpi), Context: ctx})
	if err != nil || pg == nil || pg.Image == nil {
		return 0, 0, false
	}
	img := pg.Image
	switch arm {
	case "clean":
	case "rot90":
		img = rotate90(img, 90)
	case "rot180":
		img = rotate90(img, 180)
	case "rot270":
		img = rotate90(img, 270)
	case "skew2":
		img = rotateAngle(img, 2)
	case "skew5":
		img = rotateAngle(img, 5)
	case "blur":
		img = boxBlur(img)
	case "noise":
		img = addNoise(img)
	case "lowcontrast":
		img = scaleContrast(img, 0.5)
	case "uneven":
		img = unevenLighting(img)
	case "invert":
		img = invertRGBA(img)
	case "watermark":
		img = overlayWatermark(img)
	}
	lines, err := eng.RecognizeImage(ctx, img)
	if err != nil {
		return 0, 0, false
	}
	var sb strings.Builder
	for i, ln := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(ln.Text)
	}
	gtText := digitalText(ctx, path, pageIdx+1)
	gotRaw := sb.String()
	got := normalizeText(gotRaw)
	want := normalizeText(gtText)
	if len(want) == 0 {
		return 0, 0, false
	}
	return float64(levenshteinRunes([]rune(want), []rune(got))) / float64(len([]rune(want))), tokenF1(gtText, gotRaw), true
}

func digitalText(ctx context.Context, path string, page int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	doc, err := owl.Parse(ctx, owl.NewSource(path, f), owl.WithPages(strconv.Itoa(page)))
	if err != nil {
		return ""
	}
	type item struct {
		y, x float64
		text string
	}
	var items []item
	owl.Walk(doc, func(n *owl.Node) bool {
		if n == nil || n.Text == "" {
			return true
		}
		switch n.Layer {
		case owl.LayerFurniture, owl.LayerBackground, owl.LayerInvisible, owl.LayerNotes:
			return false
		}
		y, x := 0.0, 0.0
		if len(n.Prov) > 0 && n.Prov[0].BBox != nil {
			y = n.Prov[0].BBox.Y0
			x = n.Prov[0].BBox.X0
		}
		items = append(items, item{y: y, x: x, text: n.Text})
		return true
	})
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].y != items[j].y {
			return items[i].y < items[j].y
		}
		return items[i].x < items[j].x
	})
	parts := make([]string, len(items))
	for i := range items {
		parts[i] = items[i].text
	}
	return strings.Join(parts, "\n")
}

// normalizeText keeps lowercase letters and digits only so layout/whitespace
// differences do not dominate CER.
func normalizeText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func tokenize(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, string(cur))
			cur = cur[:0]
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
				flush()
				out = append(out, string(r))
				continue
			}
			cur = append(cur, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func tokenF1(want, got string) float64 {
	a, b := tokenize(want), tokenize(got)
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	ca, cb := map[string]int{}, map[string]int{}
	for _, t := range a {
		ca[t]++
	}
	for _, t := range b {
		cb[t]++
	}
	common := 0
	for t, n := range ca {
		if m := cb[t]; m > 0 {
			if m < n {
				common += m
			} else {
				common += n
			}
		}
	}
	if common == 0 {
		return 0
	}
	return 2 * float64(common) / float64(len(a)+len(b))
}

func levenshteinRunes(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func collectPages(pdf *syntax.Document, node *syntax.Dict, depth int) []*syntax.Dict {
	if node == nil || depth > 32 {
		return nil
	}
	if node.Get("Type") != nil {
		if name, ok := pdf.Resolve(node.Get("Type")).(syntax.Name); ok && name == "Page" {
			return []*syntax.Dict{node}
		}
	}
	kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array)
	if !ok {
		return nil
	}
	var out []*syntax.Dict
	for _, k := range kids {
		if d, ok := pdf.Resolve(k).(*syntax.Dict); ok {
			out = append(out, collectPages(pdf, d, depth+1)...)
		}
	}
	return out
}

func rotate90(src *image.RGBA, deg int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if deg == 90 || deg == 270 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x, y
			switch deg {
			case 90:
				dx, dy = h-1-y, x
			case 180:
				dx, dy = w-1-x, h-1-y
			case 270:
				dx, dy = y, w-1-x
			}
			si := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

func rotateAngle(src *image.RGBA, deg float64) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// Fill opaque white.
	for i := 0; i < len(dst.Pix); i += 4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = 255, 255, 255, 255
	}
	cx, cy := float64(w-1)/2, float64(h-1)/2
	rad := deg * math.Pi / 180
	cosA, sinA := math.Cos(rad), math.Sin(rad)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			sx := dx*cosA + dy*sinA + cx
			sy := -dx*sinA + dy*cosA + cy
			if sx < 0 || sy < 0 || sx > float64(w-1) || sy > float64(h-1) {
				continue
			}
			sampleBilinear(src, sx, sy, dst, x, y)
		}
	}
	return dst
}

func sampleBilinear(src *image.RGBA, sx, sy float64, dst *image.RGBA, x, y int) {
	x0, y0 := int(sx), int(sy)
	x1, y1 := x0+1, y0+1
	if x1 >= src.Bounds().Dx() {
		x1 = x0
	}
	if y1 >= src.Bounds().Dy() {
		y1 = y0
	}
	fx, fy := sx-float64(x0), sy-float64(y0)
	p := func(px, py int) [3]float64 {
		i := src.PixOffset(src.Bounds().Min.X+px, src.Bounds().Min.Y+py)
		return [3]float64{float64(src.Pix[i]), float64(src.Pix[i+1]), float64(src.Pix[i+2])}
	}
	c00, c10, c01, c11 := p(x0, y0), p(x1, y0), p(x0, y1), p(x1, y1)
	di := dst.PixOffset(x, y)
	for c := 0; c < 3; c++ {
		v := (1-fx)*(1-fy)*c00[c] + fx*(1-fy)*c10[c] + (1-fx)*fy*c01[c] + fx*fy*c11[c]
		dst.Pix[di+c] = uint8(math.Round(v))
	}
	dst.Pix[di+3] = 255
}

func boxBlur(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sr, sg, sb, n int
			for dy := -1; dy <= 1; dy++ {
				yy := y + dy
				if yy < 0 || yy >= h {
					continue
				}
				for dx := -1; dx <= 1; dx++ {
					xx := x + dx
					if xx < 0 || xx >= w {
						continue
					}
					i := src.PixOffset(b.Min.X+xx, b.Min.Y+yy)
					sr += int(src.Pix[i])
					sg += int(src.Pix[i+1])
					sb += int(src.Pix[i+2])
					n++
				}
			}
			di := dst.PixOffset(x, y)
			dst.Pix[di] = uint8(sr / n)
			dst.Pix[di+1] = uint8(sg / n)
			dst.Pix[di+2] = uint8(sb / n)
			dst.Pix[di+3] = 255
		}
	}
	return dst
}

func addNoise(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	copy(dst.Pix, src.Pix)
	seed := uint32(0x9e3779b9)
	next := func() int {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return int(seed%49) - 24
	}
	for i := 0; i < len(dst.Pix); i += 4 {
		for c := 0; c < 3; c++ {
			v := int(dst.Pix[i+c]) + next()
			if v < 0 {
				v = 0
			}
			if v > 255 {
				v = 255
			}
			dst.Pix[i+c] = uint8(v)
		}
		dst.Pix[i+3] = 255
	}
	return dst
}

func scaleContrast(src *image.RGBA, factor float64) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	copy(dst.Pix, src.Pix)
	for i := 0; i < len(dst.Pix); i += 4 {
		for c := 0; c < 3; c++ {
			v := 128 + (float64(dst.Pix[i+c])-128)*factor
			if v < 0 {
				v = 0
			}
			if v > 255 {
				v = 255
			}
			dst.Pix[i+c] = uint8(math.Round(v))
		}
		dst.Pix[i+3] = 255
	}
	return dst
}

func unevenLighting(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		fy := float64(y) / math.Max(1, float64(h-1))
		for x := 0; x < w; x++ {
			fx := float64(x) / math.Max(1, float64(w-1))
			// Illumination falls off from the top-left to bottom-right (0.65..1.0).
			k := 1.0 - 0.35*(0.5*fx+0.5*fy)
			i := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			di := dst.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				dst.Pix[di+c] = uint8(math.Round(float64(src.Pix[i+c]) * k))
			}
			dst.Pix[di+3] = 255
		}
	}
	return dst
}

func invertRGBA(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for i := 0; i < len(src.Pix); i += 4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2] = 255-src.Pix[i], 255-src.Pix[i+1], 255-src.Pix[i+2]
		dst.Pix[i+3] = 255
	}
	return dst
}

// overlayWatermark paints a light diagonal striped watermark across the page
// (deterministic, semi-transparent gray), approximating tiled text watermarks.
func overlayWatermark(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	copy(dst.Pix, src.Pix)
	const alpha = 0.18
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x+y)%220 >= 26 {
				continue
			}
			i := dst.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				v := float64(dst.Pix[i+c])*(1-alpha) + 120*alpha
				dst.Pix[i+c] = uint8(math.Round(v))
			}
			dst.Pix[i+3] = 255
		}
	}
	return dst
}
