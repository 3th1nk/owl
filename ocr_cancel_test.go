package owl

// OCR cancellation plumbing: a page-level recognition that honors ctx must
// abort the whole parse with a context error — not degrade into the fallback
// paths (line-level re-recognition, native-text retention, layout degrade).
// The real engine's stage polling is measured on the benchmark machine; this
// test pins the propagation contract with a stub that blocks until canceled.

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"
	"time"
)

// blockingOCR simulates a long-running inference: it waits for ctx (or a
// timeout) and returns the cancellation error, like the real engine's
// stage-boundary poll.
type blockingOCR struct{ calls int }

func (b *blockingOCR) RecognizePage(ctx context.Context, _, _ int, _ []uint8) ([]OCRLine, error) {
	b.calls++
	if ctx == nil {
		return nil, errors.New("blockingOCR: nil context")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		return nil, errors.New("blockingOCR: not canceled in time")
	}
}

func TestParseImageOCRCancelAborts(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	engine := &blockingOCR{}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := Parse(ctx, NewSource("tiny.png", bytes.NewReader(buf.Bytes())), WithOCR(engine))
	elapsed := time.Since(start)
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled OCR parse error = %v, want context.Canceled (a cancel during OCR must abort, not degrade)", err)
	}
	if engine.calls != 1 {
		t.Errorf("OCR calls = %d, want 1 (abort must not loop into further pages/paths)", engine.calls)
	}
	if elapsed > 5*time.Second {
		t.Errorf("cancel returned after %v; cancellation not propagated", elapsed)
	}
}
