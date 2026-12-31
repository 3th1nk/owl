package ocr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

func syntheticChars(extra []rune) []string {
	chars := []string{"blank"}
	// Shared Latin/Greek base present in every PP-OCRv5 character table.
	for r := rune('A'); r <= rune('Z'); r++ {
		chars = append(chars, string(r))
	}
	for r := rune(0x0391); r < rune(0x0391+24); r++ {
		chars = append(chars, string(r))
	}
	for _, r := range extra {
		chars = append(chars, string(r))
	}
	chars = append(chars, " ")
	return chars
}

// TestBuildScriptProfiles checks that distinctive scripts are assigned from
// character tables while shared Latin/Greek base characters are not treated as
// a pack's target.
func TestBuildScriptProfiles(t *testing.T) {
	arabic, cyrillic, korean, thai, latin := make([]rune, 30), make([]rune, 30), make([]rune, 30), make([]rune, 30), make([]rune, 30)
	for i := 0; i < 30; i++ {
		arabic[i] = rune(0x0627 + i)   // Arabic letters
		cyrillic[i] = rune(0x0410 + i) // Cyrillic capital letters
		korean[i] = rune(0xAC00 + i)   // Hangul syllables
		thai[i] = rune(0x0E01 + i)     // Thai letters
		latin[i] = rune(0x00C0 + i)    // Latin-1 accented letters
	}
	langs := []recLanguage{
		{name: "rec-arabic", chars: syntheticChars(arabic)},
		{name: "rec-cyrillic", chars: syntheticChars(cyrillic)},
		{name: "rec-korean", chars: syntheticChars(korean)},
		{name: "rec-thai", chars: syntheticChars(thai)},
		{name: "rec-latin", chars: syntheticChars(latin)},
	}
	buildScriptProfiles(langs)
	want := []scriptMask{
		scriptBit(scriptArabic),
		scriptBit(scriptCyrillic),
		scriptBit(scriptHangul),
		scriptBit(scriptThai),
		scriptBit(scriptLatin),
	}
	for i, l := range langs {
		if l.targets != want[i] {
			t.Errorf("%s targets = %#x, want %#x", l.name, l.targets, want[i])
		}
	}
}

// TestEvaluateScriptFit checks the script-fit score used for routing and
// per-line overrides: matching script text scores high, wrong-script text
// scores zero, and digit-only text has no letter evidence.
func TestEvaluateScriptFit(t *testing.T) {
	arabic := &recLanguage{name: "arabic", targets: scriptBit(scriptArabic)}
	cyrillic := &recLanguage{name: "cyrillic", targets: scriptBit(scriptCyrillic)}
	fit, ratio, letters := arabic.evaluate("مرحبا بالعالم", 0.9)
	if letters == 0 || ratio != 1 || fit != 0.9 {
		t.Errorf("Arabic text fit = (%v,%v,%d), want (0.9,1,positive)", fit, ratio, letters)
	}
	if fit, ratio, letters := arabic.evaluate("Привет мир", 0.9); letters == 0 || ratio != 0 || fit != 0 {
		t.Errorf("Cyrillic text scored fit=%v ratio=%v on Arabic pack (letters %d)", fit, ratio, letters)
	}
	if fit, ratio, letters := cyrillic.evaluate("Привет мир", 0.9); letters == 0 || ratio != 1 || fit != 0.9 {
		t.Errorf("Cyrillic text fit = (%v,%v,%d), want (0.9,1,positive)", fit, ratio, letters)
	}
	if fit, ratio, letters := arabic.evaluate("123.45", 0.99); letters != 0 || fit != 0 || ratio != 0 {
		t.Errorf("digit-only text has script evidence: fit=%v ratio=%v letters=%d", fit, ratio, letters)
	}
}

// TestOrientationBugScripts verifies the scripts whose upright lines the
// upstream line-orientation classifier misclassifies (PaddleOCR #18531).
func TestOrientationBugScripts(t *testing.T) {
	for _, sc := range []scriptClass{scriptHangul, scriptThai, scriptDevanagari, scriptTelugu} {
		if !orientationUnreliableScript(sc) {
			t.Errorf("script %d should be orientation-unreliable", sc)
		}
	}
	for _, sc := range []scriptClass{scriptLatin, scriptCyrillic, scriptArabic, scriptGreek} {
		if orientationUnreliableScript(sc) {
			t.Errorf("script %d should not be orientation-unreliable", sc)
		}
	}
}

// TestChooseOrientation checks raw-vs-flipped selection: a good raw result
// beats a classifier-driven flip (Thai/Korean false-positive case), while an
// actually upside-down result is recovered from the flipped crop.
func TestChooseOrientation(t *testing.T) {
	thai := &recLanguage{name: "thai", targets: scriptBit(scriptThai)}
	text, score, _ := chooseOrientation(thai, "สวัสดีชาวโลก", 0.99, true, "regouelueyp", 0.58)
	if text != "สวัสดีชาวโลก" || score != 0.99 {
		t.Errorf("upright Thai line flipped: got (%q, %v)", text, score)
	}
	latin := &recLanguage{name: "latin", targets: scriptBit(scriptLatin)}
	text, score, _ = chooseOrientation(latin, "ɹǝddıɟ", 0.30, true, "Hello", 0.99)
	if text != "Hello" || score != 0.99 {
		t.Errorf("upside-down Latin line not recovered: got (%q, %v)", text, score)
	}
}

// TestLineAcceptable checks the per-line override trigger: wrong-script or
// empty output is rejected, while matching-script text and digits are kept.
func TestLineAcceptable(t *testing.T) {
	arabic := &recLanguage{name: "arabic", targets: scriptBit(scriptArabic)}
	if !lineAcceptable(arabic, "مرحبا", 0.8) {
		t.Errorf("matching Arabic result rejected")
	}
	if lineAcceptable(arabic, "Hello", 0.99) {
		t.Errorf("Latin text accepted for Arabic pack")
	}
	if lineAcceptable(arabic, "   ", 0.99) {
		t.Errorf("blank text accepted")
	}
	if !lineAcceptable(arabic, "2026-12-31", 0.9) {
		t.Errorf("digit-only line rejected")
	}
}

// TestPickRouteSamples checks deterministic longest-line sampling.
func TestPickRouteSamples(t *testing.T) {
	crops := []*imops.Image{
		{W: 50, H: 12}, {W: 300, H: 12}, {W: 200, H: 12},
		{W: 120, H: 12}, {W: 400, H: 12}, {W: 100, H: 12},
	}
	got := pickRouteSamples(crops)
	want := []int{1, 2, 3, 4}
	if len(got) != len(want) {
		t.Fatalf("samples = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("samples = %v, want %v", got, want)
			break
		}
	}
}

// TestRecModelRootValidation checks root-mode option errors:
// mutually exclusive with RecModelDir, empty root, and corrupt pack.
func TestRecModelRootValidation(t *testing.T) {
	root := t.TempDir()
	if _, err := New(WithRecModelRoot(root), WithRecModelDir(root)); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("RecModelRoot+RecModelDir error = %v, want mutually exclusive", err)
	}
	if _, err := New(WithRecModelRoot(root)); err == nil {
		t.Errorf("empty RecModelRoot should fail")
	}
	bad := filepath.Join(root, "arabic")
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "rec.onnx"), []byte("not an onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(WithRecModelRoot(root)); err == nil || !strings.Contains(err.Error(), "arabic") {
		t.Errorf("corrupt pack error = %v, want mention of arabic", err)
	}
}
