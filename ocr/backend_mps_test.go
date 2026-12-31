package ocr_test

// Tests for the optional mps GPU backend: recognition consistency with the go
// backend (gobackend CPU), and execution determinism of the mps path (no SME
// bug; identical output across 10 consecutive rounds). Skipped on non-darwin
// platforms or when the backend is unavailable. Must be built with
// GOEXPERIMENT=simd (performance kernels).

import (
	"math"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func newMPSEngine(t *testing.T) *ocr.Engine {
	t.Helper()
	eng, err := ocr.New(ocr.WithBackend("mps"))
	if err != nil {
		t.Skipf("mps backend unavailable: %v", err)
	}
	t.Cleanup(func() { eng.Close() })
	return eng
}

func TestMPSBackendMatchesCPU(t *testing.T) {
	mEng := newMPSEngine(t)
	cpuEng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New(go): %v", err)
	}
	defer cpuEng.Close()

	w, h := 320, 120
	rgb := syntheticPage(w, h)
	cpuLines, err := cpuEng.RecognizePage(nil, w, h, rgb)
	if err != nil {
		t.Fatalf("go recognize: %v", err)
	}
	if len(cpuLines) == 0 {
		t.Fatal("no text lines detected on synthetic page, test is ineffective")
	}
	mLines, err := mEng.RecognizePage(nil, w, h, rgb)
	if err != nil {
		t.Fatalf("mps recognize: %v", err)
	}
	if len(mLines) != len(cpuLines) {
		t.Fatalf("line count mismatch: mps %d vs go %d", len(mLines), len(cpuLines))
	}
	maxD := 0.0
	for i := range mLines {
		if mLines[i].Text != cpuLines[i].Text {
			t.Errorf("line %d text mismatch: mps %q vs go %q", i, mLines[i].Text, cpuLines[i].Text)
		}
		for c := 0; c < 4; c++ {
			for k := 0; k < 2; k++ {
				d := math.Abs(mLines[i].Poly[c][k] - cpuLines[i].Poly[c][k])
				if d > maxD {
					maxD = d
				}
				if d > 0.05 {
					t.Errorf("line %d vertex %d.%d coordinate diff exceeds limit: %v vs %v", i, c, k, mLines[i].Poly[c][k], cpuLines[i].Poly[c][k])
				}
			}
		}
	}
	t.Logf("mps vs go: %d lines, text identical line by line, max polygon coordinate diff %g px", len(mLines), maxD)
}

func TestMPSDeterminismRounds(t *testing.T) {
	eng := newMPSEngine(t)
	w, h := 320, 120
	rgb := syntheticPage(w, h)
	var sig0 string
	for round := 1; round <= 10; round++ {
		lines, err := eng.RecognizePage(nil, w, h, rgb)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		sig := signature(lines)
		if round == 1 {
			if len(lines) == 0 {
				t.Fatal("no text lines detected on synthetic page, test is ineffective")
			}
			sig0 = sig
			continue
		}
		if sig != sig0 {
			t.Fatalf("round %d output differs from round 1 (nondeterministic mps execution):\n--- round 1 ---\n%s--- round %d ---\n%s", round, sig0, round, sig)
		}
	}
}
