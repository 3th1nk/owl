package ocr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gomlx/compute"
)

func TestCloseFinalizesBackend(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	b := e.backend
	if b == nil {
		t.Fatal("engine has no backend")
	}
	if b.IsFinalized() {
		t.Fatal("backend finalized before Close")
	}
	e.Close()
	if !b.IsFinalized() {
		t.Fatal("Close did not finalize the engine backend")
	}
	e.Close() // idempotent
	if !b.IsFinalized() {
		t.Fatal("backend not finalized after idempotent Close")
	}
}

func TestCloseWaitsForActiveCalls(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	b := e.backend
	if err := e.enter(); err != nil {
		t.Fatalf("enter: %v", err)
	}
	done := make(chan struct{})
	go func() {
		e.Close()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Close returned while an active call was still running")
	case <-time.After(50 * time.Millisecond):
	}
	if err := e.enter(); err == nil {
		t.Fatal("enter succeeded while engine is closing")
	}
	e.leave()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after active calls drained")
	}
	if !b.IsFinalized() {
		t.Fatal("backend not finalized after Close drained")
	}
}

func TestCallAfterCloseReturnsError(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e.Close()
	if _, err := e.Recognize(1, 1, make([]uint8, 3)); err == nil || !strings.Contains(err.Error(), "engine is closed") {
		t.Fatalf("Recognize after Close = %v, want engine is closed error", err)
	}
	if _, err := e.RecognizeTextRegion(1, 1, make([]uint8, 3), [4]float64{0, 0, 1, 1}); err == nil || !strings.Contains(err.Error(), "engine is closed") {
		t.Fatalf("RecognizeTextRegion after Close = %v, want engine is closed error", err)
	}
}

func TestNewErrorFinalizesBackend(t *testing.T) {
	orig := gobackendNew
	defer func() { gobackendNew = orig }()

	cases := []struct {
		name string
		opts func() []Option
	}{
		{"missing det model", func() []Option { return []Option{WithModelDir(t.TempDir())} }},
		{"invalid rec model", func() []Option {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "rec.onnx"), []byte("not an onnx model"), 0o644); err != nil {
				t.Fatal(err)
			}
			return []Option{WithRecModelDir(dir)}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var created compute.Backend
			gobackendNew = func(cfg string) (compute.Backend, error) {
				b, err := orig(cfg)
				if err == nil {
					created = b
				}
				return b, err
			}
			t.Cleanup(func() { gobackendNew = orig })

			eng, err := New(c.opts()...)
			if err == nil {
				eng.Close()
				t.Fatal("New should fail")
			}
			if created == nil {
				t.Fatal("backend was never created")
			}
			if !created.IsFinalized() {
				t.Fatal("New error path did not finalize the backend")
			}
		})
	}
}
