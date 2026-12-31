package ocr_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

// Activation test: the mps backend currently fails engine init on the pinned
// go-darwinml (upstream go-darwinml#17 NULL data pointer, PR #19 and #20/#21
// still open as of 2026-12-27). Once the fixes land and go.mod is bumped, this
// test starts running and locks the concurrent-inference contract on the GPU
// path. Skips everywhere mps is unavailable (non-darwin builds, older pins).
func TestMPSConcurrentRecognize(t *testing.T) {
	eng, err := ocr.New(ocr.WithBackend("mps"))
	if err != nil {
		t.Skipf("mps backend unavailable: %v", err)
	}
	defer eng.Close()
	pages := []struct {
		w, h int
	}{
		{320, 120}, {480, 160},
	}
	rgb0 := syntheticPage(pages[0].w, pages[0].h)
	rgb1 := syntheticPage(pages[1].w, pages[1].h)
	ref0, err := eng.RecognizePage(nil, pages[0].w, pages[0].h, rgb0)
	if err != nil {
		t.Fatalf("serial ref 0: %v", err)
	}
	ref1, err := eng.RecognizePage(nil, pages[1].w, pages[1].h, rgb1)
	if err != nil {
		t.Fatalf("serial ref 1: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for gw := range 6 {
		wg.Add(1)
		go func(gw int) {
			defer wg.Done()
			idx := gw % 2
			p := pages[idx]
			rgb := rgb0
			ref := signature(ref0)
			if idx == 1 {
				rgb, ref = rgb1, signature(ref1)
			}
			for round := 0; round < 2; round++ {
				lines, err := eng.RecognizePage(nil, p.w, p.h, rgb)
				if err != nil {
					errs[gw] = fmt.Errorf("worker %d: %w", gw, err)
					return
				}
				if signature(lines) != ref {
					errs[gw] = fmt.Errorf("worker %d: output differs from serial reference", gw)
					return
				}
			}
		}(gw)
	}
	wg.Wait()
	for gw, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", gw, err)
		}
	}
}
