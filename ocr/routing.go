package ocr

// Automatic script routing across external PP-OCRv5 recognition packs.
//
// A root directory holds one subdirectory per script/language pack (each with
// rec.onnx). Each pack's character table defines which Unicode scripts it
// targets; the engine picks a pack per page by script fit on a few longest
// lines, then recognizes the page with that pack and retries individual lines
// with the other packs when the result does not fit its pack. RTL output is
// normalized by the existing rtlNormalize pass.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/infer"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

type scriptClass uint8

const (
	scriptOther scriptClass = iota
	scriptLatin
	scriptCyrillic
	scriptGreek
	scriptArabic
	scriptHebrew
	scriptHan
	scriptHiragana
	scriptKatakana
	scriptHangul
	scriptThai
	scriptDevanagari
	scriptTamil
	scriptTelugu
	scriptClassCount
)

type scriptMask uint32

func scriptBit(sc scriptClass) scriptMask {
	if sc <= scriptOther || sc >= scriptClassCount {
		return 0
	}
	return 1 << uint(sc-scriptLatin)
}

func scriptOfRune(r rune) scriptClass {
	switch {
	case unicode.Is(unicode.Hangul, r):
		return scriptHangul
	case unicode.Is(unicode.Han, r):
		return scriptHan
	case unicode.Is(unicode.Hiragana, r):
		return scriptHiragana
	case unicode.Is(unicode.Katakana, r):
		return scriptKatakana
	case unicode.Is(unicode.Hebrew, r):
		return scriptHebrew
	case unicode.Is(unicode.Arabic, r) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF):
		return scriptArabic
	case unicode.Is(unicode.Thai, r):
		return scriptThai
	case unicode.Is(unicode.Devanagari, r):
		return scriptDevanagari
	case unicode.Is(unicode.Tamil, r):
		return scriptTamil
	case unicode.Is(unicode.Telugu, r):
		return scriptTelugu
	case unicode.Is(unicode.Greek, r):
		return scriptGreek
	case unicode.Is(unicode.Cyrillic, r):
		return scriptCyrillic
	case unicode.Is(unicode.Latin, r):
		return scriptLatin
	}
	return scriptOther
}

const (
	routeSampleMax = 4
	routeRatioMin  = 0.5
	routeScoreMin  = 0.25
)

// recLanguage is one recognition pack in multi-model routing mode.
type recLanguage struct {
	name    string
	model   *infer.Model
	chars   []string
	targets scriptMask
}

// evaluate scores a recognition result against the pack's target scripts:
// fit is confidence * script hit ratio (0 when no letters are present),
// ratio is the hit ratio (1 for packs with no script profile), and letters is
// the number of letter runes in the text.
func (l *recLanguage) evaluate(text string, conf float64) (fit, ratio float64, letters int) {
	hits := 0
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		if l.targets == 0 {
			hits++
			continue
		}
		sc := scriptOfRune(r)
		if sc != scriptOther && l.targets&scriptBit(sc) != 0 {
			hits++
		}
	}
	if letters == 0 {
		return 0, 0, 0
	}
	if l.targets == 0 {
		return conf, 1, letters
	}
	ratio = float64(hits) / float64(letters)
	return conf * ratio, ratio, letters
}

// dominantScript returns the script class with the most letter runes.
func dominantScript(text string) scriptClass {
	var counts [scriptClassCount]int
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		counts[scriptOfRune(r)]++
	}
	best, bestN := scriptOther, 0
	for sc := scriptLatin; sc < scriptClassCount; sc++ {
		if counts[sc] > bestN {
			best, bestN = sc, counts[sc]
		}
	}
	return best
}

// orientationUnreliableScript reports scripts for which the upstream
// PP-LCNet textline orientation model misclassifies upright lines as 180°
// (PaddleOCR issue #18531). When the raw-orientation result already matches
// one of these scripts, the orientation classifier's flip is ignored.
func orientationUnreliableScript(sc scriptClass) bool {
	switch sc {
	case scriptHangul, scriptThai, scriptDevanagari, scriptTelugu:
		return true
	}
	return false
}

// chooseOrientation picks between a raw-orientation and a 180°-flipped result
// for the same pack, preferring higher script fit (then confidence).
func chooseOrientation(l *recLanguage, rawText string, rawConf float64, hasFlip bool, flipText string, flipConf float64) (string, float64, float64) {
	rFit, rRatio, rLetters := l.evaluate(rawText, rawConf)
	if !hasFlip {
		return rawText, rawConf, rFit
	}
	fFit, _, fLetters := l.evaluate(flipText, flipConf)
	if rLetters > 0 && rRatio >= routeRatioMin && orientationUnreliableScript(dominantScript(rawText)) {
		return rawText, rawConf, rFit
	}
	if fFit > rFit || (fFit == rFit && fLetters > rLetters) {
		return flipText, flipConf, fFit
	}
	if rFit > fFit || rLetters > fLetters {
		return rawText, rawConf, rFit
	}
	if flipConf > rawConf {
		return flipText, flipConf, fFit
	}
	return rawText, rawConf, rFit
}

// lineAcceptable reports whether a page model's result fits its target script
// well enough to keep without trying the other packs.
func lineAcceptable(l *recLanguage, text string, conf float64) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	fit, ratio, letters := l.evaluate(text, conf)
	if letters == 0 {
		return conf >= routeScoreMin
	}
	if l.targets == 0 {
		return fit >= routeScoreMin
	}
	return ratio >= routeRatioMin && fit >= routeScoreMin
}

// betterAlternative reports whether an alternative pack's result should
// replace the page pack's result on a line.
func betterAlternative(altText string, altConf, altFit float64, curText string, curConf, curFit float64) bool {
	if strings.TrimSpace(altText) == "" {
		return false
	}
	if strings.TrimSpace(curText) == "" {
		return true
	}
	if altFit > curFit+1e-9 {
		return true
	}
	if altFit == curFit && altFit == 0 && curConf == 0 && altConf > 0 {
		return true
	}
	return false
}

// scriptMaskFromName maps common pack directory names to a script when the
// character table does not yield a distinctive script.
func scriptMaskFromName(name string) scriptMask {
	n := strings.ToLower(name)
	for _, kv := range []struct {
		key string
		sc  scriptClass
	}{
		{"arabic", scriptArabic},
		{"cyrillic", scriptCyrillic},
		{"eslav", scriptCyrillic},
		{"korean", scriptHangul},
		{"thai", scriptThai},
		{"latin", scriptLatin},
		{"english", scriptLatin},
		{"greek", scriptGreek},
		{"devanagari", scriptDevanagari},
		{"tamil", scriptTamil},
		{"telugu", scriptTelugu},
		{"chinese", scriptHan},
	} {
		if strings.Contains(n, kv.key) {
			return scriptBit(kv.sc)
		}
	}
	return 0
}

// buildScriptProfiles derives each pack's target script mask from its
// character table: a script with at least 20 letters in the table that no
// other loaded pack covers more of is distinctive to this pack. Shared Latin/
// Greek base characters appear in every PP-OCRv5 table and are not
// distinctive; packs without a distinctive script fall back to their name.
func buildScriptProfiles(langs []recLanguage) {
	counts := make([][scriptClassCount]int, len(langs))
	for i := range langs {
		for _, ch := range langs[i].chars {
			for _, r := range ch {
				if !unicode.IsLetter(r) {
					continue
				}
				if sc := scriptOfRune(r); sc != scriptOther {
					counts[i][sc]++
				}
			}
		}
	}
	for i := range langs {
		var mask scriptMask
		for sc := scriptLatin; sc < scriptClassCount; sc++ {
			if counts[i][sc] < 20 {
				continue
			}
			maxOther := 0
			for j := range langs {
				if j != i && counts[j][sc] > maxOther {
					maxOther = counts[j][sc]
				}
			}
			if counts[i][sc] > maxOther {
				mask |= scriptBit(sc)
			}
		}
		if mask == 0 {
			mask = scriptMaskFromName(langs[i].name)
		}
		langs[i].targets = mask
	}
}

// loadRecLanguages loads one recognition pack per immediate subdirectory of
// root that contains rec.onnx.
func loadRecLanguages(root string) ([]recLanguage, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("ocr: rec model root: %w", err)
	}
	var out []recLanguage
	cleanup := func() {
		for _, l := range out {
			if l.model != nil {
				l.model.Finalize()
			}
		}
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dir := filepath.Join(root, ent.Name())
		data, rerr := os.ReadFile(filepath.Join(dir, "rec.onnx"))
		if rerr != nil {
			if os.IsNotExist(rerr) {
				continue
			}
			cleanup()
			return nil, fmt.Errorf("ocr: rec model %s: %w", ent.Name(), rerr)
		}
		m, lerr := infer.Load(data)
		if lerr != nil {
			cleanup()
			return nil, fmt.Errorf("ocr: rec model %s: %w", ent.Name(), lerr)
		}
		chars, cerr := recModelChars(m, dir)
		if cerr != nil {
			m.Finalize()
			cleanup()
			return nil, fmt.Errorf("ocr: rec model %s: %w", ent.Name(), cerr)
		}
		out = append(out, recLanguage{name: ent.Name(), model: m, chars: chars})
	}
	if len(out) == 0 {
		return nil, errInvalid("rec model root contains no subdirectory with rec.onnx")
	}
	buildScriptProfiles(out)
	return out, nil
}

// recModelChars loads a recognition pack's character table (blank + dict +
// space): ONNX "character" metadata first, dict.txt in the pack directory
// second (same convention as WithRecModelDir).
func recModelChars(m *infer.Model, dir string) ([]string, error) {
	if ch := m.Metadata("character"); ch != "" {
		dict, err := parseDict([]byte(ch))
		if err != nil {
			return nil, fmt.Errorf("character table: %w", err)
		}
		return append(append([]string{"blank"}, dict...), " "), nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "dict.txt"))
	if err != nil {
		return nil, fmt.Errorf("no character metadata and no dict.txt: %w", err)
	}
	dict, err := parseDict(data)
	if err != nil {
		return nil, fmt.Errorf("dict.txt: %w", err)
	}
	return append(append([]string{"blank"}, dict...), " "), nil
}

// pickRouteSamples chooses up to routeSampleMax longest text lines for page
// model selection (more characters give a stronger script signal).
func pickRouteSamples(crops []*imops.Image) []int {
	idx := make([]int, len(crops))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool {
		a, b := crops[idx[i]], crops[idx[j]]
		if a.W != b.W {
			return a.W > b.W
		}
		if a.H != b.H {
			return a.H > b.H
		}
		return idx[i] < idx[j]
	})
	if len(idx) > routeSampleMax {
		idx = idx[:routeSampleMax]
	}
	sort.Ints(idx)
	return idx
}

// recognizeSubset runs one recognition pack on the indexed crops.
func (e *Engine) recognizeSubset(ctx context.Context, modelIdx int, crops []*imops.Image, idxs []int) ([]string, []float64, error) {
	texts := make([]string, len(idxs))
	scores := make([]float64, len(idxs))
	if len(idxs) == 0 {
		return texts, scores, nil
	}
	sub := make([]*imops.Image, len(idxs))
	for k, i := range idxs {
		sub[k] = crops[i]
	}
	for _, group := range pipeline.PlanRecBatches(sub, e.opts.RecBatchSize) {
		if err := pollCtx(ctx); err != nil {
			return nil, nil, err
		}
		bt, bs, err := e.runRecBatchFor(modelIdx, sub, group)
		if err != nil {
			return nil, nil, err
		}
		for k, idx := range group.Indices {
			texts[idx], scores[idx] = bt[k], bs[k]
		}
	}
	return texts, scores, nil
}

// recognizeOrientedSubset recognizes the indexed crops with one pack,
// comparing raw and 180°-flipped results for lines whose classifier angle was
// 180 (flipped map holds the pre-rotated crops).
func (e *Engine) recognizeOrientedSubset(ctx context.Context, modelIdx int, crops []*imops.Image, flipped map[int]*imops.Image, idxs []int) ([]string, []float64, []float64, error) {
	rawT, rawS, err := e.recognizeSubset(ctx, modelIdx, crops, idxs)
	if err != nil {
		return nil, nil, nil, err
	}
	var fpos []int
	var fImgs []*imops.Image
	for k, i := range idxs {
		if fc := flipped[i]; fc != nil {
			fpos = append(fpos, k)
			fImgs = append(fImgs, fc)
		}
	}
	flipT := make([]string, len(idxs))
	flipS := make([]float64, len(idxs))
	hasFlip := make([]bool, len(idxs))
	if len(fImgs) > 0 {
		fIdxs := make([]int, len(fImgs))
		for k := range fIdxs {
			fIdxs[k] = k
		}
		ft, fs, ferr := e.recognizeSubset(ctx, modelIdx, fImgs, fIdxs)
		if ferr != nil {
			return nil, nil, nil, ferr
		}
		for k, pos := range fpos {
			flipT[pos], flipS[pos], hasFlip[pos] = ft[k], fs[k], true
		}
	}
	lang := &e.recLangs[modelIdx]
	texts := make([]string, len(idxs))
	scores := make([]float64, len(idxs))
	fits := make([]float64, len(idxs))
	for k := range idxs {
		texts[k], scores[k], fits[k] = chooseOrientation(lang, rawT[k], rawS[k], hasFlip[k], flipT[k], flipS[k])
	}
	return texts, scores, fits, nil
}

// selectPageLanguage picks the page's recognition pack by script-fit majority
// over a few sample lines (ties broken by summed fit, then confidence, then
// pack order).
func (e *Engine) selectPageLanguage(ctx context.Context, crops []*imops.Image, flipped map[int]*imops.Image) (int, error) {
	if len(e.recLangs) == 1 {
		return 0, nil
	}
	sample := pickRouteSamples(crops)
	if len(sample) == 0 {
		return 0, nil
	}
	nModels := len(e.recLangs)
	fits := make([][]float64, nModels)
	hasLetters := make([][]bool, nModels)
	confs := make([][]float64, nModels)
	for mi := range e.recLangs {
		ts, ss, _, err := e.recognizeOrientedSubset(ctx, mi, crops, flipped, sample)
		if err != nil {
			return 0, err
		}
		fits[mi] = make([]float64, len(sample))
		hasLetters[mi] = make([]bool, len(sample))
		confs[mi] = make([]float64, len(sample))
		for k := range sample {
			fit, _, letters := e.recLangs[mi].evaluate(ts[k], ss[k])
			fits[mi][k] = fit
			hasLetters[mi][k] = letters > 0
			confs[mi][k] = ss[k]
		}
	}
	wins := make([]int, nModels)
	sumFit := make([]float64, nModels)
	sumConf := make([]float64, nModels)
	anyEvidence := false
	for k := range sample {
		best, bestFit, bestConf := -1, 0.0, -1.0
		for mi := 0; mi < nModels; mi++ {
			sumConf[mi] += confs[mi][k]
			if !hasLetters[mi][k] {
				continue
			}
			if fits[mi][k] > bestFit || (fits[mi][k] == bestFit && confs[mi][k] > bestConf) {
				best, bestFit, bestConf = mi, fits[mi][k], confs[mi][k]
			}
		}
		if best >= 0 {
			wins[best]++
			sumFit[best] += bestFit
			anyEvidence = true
		}
	}
	choose := 0
	if anyEvidence {
		for mi := 1; mi < nModels; mi++ {
			if wins[mi] > wins[choose] ||
				(wins[mi] == wins[choose] && sumFit[mi] > sumFit[choose]) ||
				(wins[mi] == wins[choose] && sumFit[mi] == sumFit[choose] && sumConf[mi] > sumConf[choose]) {
				choose = mi
			}
		}
		return choose, nil
	}
	// No letter evidence (e.g. numeric-only page): pick highest mean confidence.
	bestConf := sumConf[0]
	for mi := 1; mi < nModels; mi++ {
		if sumConf[mi] > bestConf {
			choose, bestConf = mi, sumConf[mi]
		}
	}
	return choose, nil
}

// recognizeCropsRouted recognizes standalone crops (region recognition) by
// picking the best-fitting pack per crop without page context.
func (e *Engine) recognizeCropsRouted(crops []*imops.Image) ([]string, []float64, error) {
	texts := make([]string, len(crops))
	scores := make([]float64, len(crops))
	if len(crops) == 0 {
		return texts, scores, nil
	}
	idxs := make([]int, len(crops))
	for i := range idxs {
		idxs[i] = i
	}
	bestFit := make([]float64, len(crops))
	bestConf := make([]float64, len(crops))
	have := make([]bool, len(crops))
	for mi := range e.recLangs {
		ts, ss, err := e.recognizeSubset(nil, mi, crops, idxs)
		if err != nil {
			return nil, nil, err
		}
		for k := range crops {
			fit, _, _ := e.recLangs[mi].evaluate(ts[k], ss[k])
			if !have[k] || fit > bestFit[k] || (fit == bestFit[k] && ss[k] > bestConf[k]) {
				have[k] = true
				bestFit[k], bestConf[k] = fit, ss[k]
				texts[k], scores[k] = ts[k], ss[k]
			}
		}
	}
	return texts, scores, nil
}

// recognizeRouted runs page-pack selection, page recognition and per-line
// overrides with other packs.
func (e *Engine) recognizeRouted(ctx context.Context, crops []*imops.Image, angles []int) ([]string, []float64, error) {
	n := len(crops)
	if n == 0 {
		return nil, nil, nil
	}
	flipped := map[int]*imops.Image{}
	if angles != nil {
		for i, a := range angles {
			if a == 1 {
				flipped[i] = imops.Rot180(crops[i])
			}
		}
	}
	page, err := e.selectPageLanguage(ctx, crops, flipped)
	if err != nil {
		return nil, nil, err
	}
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	texts, scores, fits, err := e.recognizeOrientedSubset(ctx, page, crops, flipped, all)
	if err != nil {
		return nil, nil, err
	}
	var bad []int
	for i := 0; i < n; i++ {
		if !lineAcceptable(&e.recLangs[page], texts[i], scores[i]) {
			bad = append(bad, i)
		}
	}
	for mi := range e.recLangs {
		if mi == page || len(bad) == 0 {
			continue
		}
		at, as, afit, aerr := e.recognizeOrientedSubset(ctx, mi, crops, flipped, bad)
		if aerr != nil {
			return nil, nil, aerr
		}
		for k, orig := range bad {
			if betterAlternative(at[k], as[k], afit[k], texts[orig], scores[orig], fits[orig]) {
				texts[orig], scores[orig], fits[orig] = at[k], as[k], afit[k]
			}
		}
	}
	return texts, scores, nil
}
