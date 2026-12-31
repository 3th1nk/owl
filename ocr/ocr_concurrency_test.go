package ocr_test

// Concurrency contract test: a single Engine shared by multiple goroutines.
// The engine's lazy model/compile caches are mutex-protected; inference itself
// relies on gomlx model.Exec supporting concurrent MustCall from multiple
// goroutines (upstream documents execution as concurrent-safe under the
// in-flight RLock and ships a concurrent-donation test for the gobackend).
// This test locks the contract empirically: 8 goroutines recognize two page
// sizes concurrently (exercising two shape-specialized det executors and two
// rec widths, i.e. the compile-cache race window) and every output must match
// the serial reference byte for byte. Run under -race for the Go-level memory
// contract; upstream assembly kernels are not race-instrumented.

import (
	"fmt"
	"sync"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func TestConcurrentRecognize(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	type page struct {
		w, h int
		rgb  []uint8
	}
	pages := []page{
		{320, 120, syntheticPage(320, 120)},
		{480, 160, syntheticPage(480, 160)},
	}
	refs := make([]string, len(pages))
	for i, p := range pages {
		lines, err := eng.RecognizePage(nil, p.w, p.h, p.rgb)
		if err != nil {
			t.Fatalf("serial reference %d: %v", i, err)
		}
		if len(lines) == 0 {
			t.Fatalf("serial reference %d: no text lines detected, pipeline did not run", i)
		}
		refs[i] = signature(lines)
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for gw := range workers {
		wg.Add(1)
		go func(gw int) {
			defer wg.Done()
			p := pages[gw%len(pages)]
			for round := 0; round < 2; round++ {
				lines, err := eng.RecognizePage(nil, p.w, p.h, p.rgb)
				if err != nil {
					errs[gw] = fmt.Errorf("worker %d round %d: %w", gw, round, err)
					return
				}
				if sig := signature(lines); sig != refs[gw%len(pages)] {
					errs[gw] = fmt.Errorf("worker %d round %d: output differs from serial reference", gw, round)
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
