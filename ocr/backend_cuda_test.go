//go:build ((linux && (amd64 || arm64)) || (windows && amd64)) && !nocuda

package ocr_test

// Tests for the optional cuda GPU backend (compute-cuda, pure Go): recognition
// consistency with the go backend (gobackend CPU), and execution determinism of
// the cuda path (identical output across 10 consecutive rounds). Skipped when
// backend construction fails on machines without an NVIDIA GPU/driver. Must be
// built with GOEXPERIMENT=simd (performance kernels).

import (
	"math"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func newCUDAEngine(t *testing.T) *ocr.Engine {
	t.Helper()
	eng, err := ocr.New(ocr.WithBackend("cuda"))
	if err != nil {
		t.Skipf("cuda backend unavailable: %v", err)
	}
	t.Cleanup(func() { eng.Close() })
	return eng
}

func TestCUDABackendMatchesCPU(t *testing.T) {
	cEng := newCUDAEngine(t)
	cpuEng, err := ocr.New(ocr.WithBackend("go"))
	if err != nil {
		t.Fatalf("ocr.New(go): %v", err)
	}
	defer cpuEng.Close()

	w, h := 320, 120
	rgb := syntheticPage(w, h)
	cpuLines, err := cpuEng.RecognizePage(w, h, rgb)
	if err != nil {
		t.Fatalf("go recognize: %v", err)
	}
	if len(cpuLines) == 0 {
		t.Fatal("no text lines detected on synthetic page, test is ineffective")
	}
	cLines, err := cEng.RecognizePage(w, h, rgb)
	if err != nil {
		t.Fatalf("cuda recognize: %v", err)
	}
	if len(cLines) != len(cpuLines) {
		t.Fatalf("line count mismatch: cuda %d vs go %d", len(cLines), len(cpuLines))
	}
	maxD := 0.0
	for i := range cLines {
		if cLines[i].Text != cpuLines[i].Text {
			t.Errorf("line %d text mismatch: cuda %q vs go %q", i, cLines[i].Text, cpuLines[i].Text)
		}
		for c := 0; c < 4; c++ {
			for k := 0; k < 2; k++ {
				d := math.Abs(cLines[i].Poly[c][k] - cpuLines[i].Poly[c][k])
				if d > maxD {
					maxD = d
				}
				if d > 0.05 {
					t.Errorf("line %d vertex %d.%d coordinate diff exceeds limit: %v vs %v", i, c, k, cLines[i].Poly[c][k], cpuLines[i].Poly[c][k])
				}
			}
		}
	}
	t.Logf("cuda vs go: %d lines, text identical line by line, max polygon coordinate diff %g px", len(cLines), maxD)
}

func TestCUDADeterminismRounds(t *testing.T) {
	eng := newCUDAEngine(t)
	w, h := 320, 120
	rgb := syntheticPage(w, h)
	var sig0 string
	for round := 1; round <= 10; round++ {
		lines, err := eng.RecognizePage(w, h, rgb)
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
			t.Fatalf("round %d output differs from round 1 (nondeterministic cuda execution):\n--- round 1 ---\n%s--- round %d ---\n%s", round, sig0, round, sig)
		}
	}
}
