package ocr_test

// Backend selection behavior contract: an unregistered backend name must return
// an error instead of crashing the process (compute.NewWithConfig panics when
// the backend is unregistered, e.g. mps not imported on linux).

import (
	"strings"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func TestUnknownBackendReturnsError(t *testing.T) {
	eng, err := ocr.New(ocr.WithBackend("no-such-backend"))
	if err == nil {
		eng.Close()
		t.Fatal("unregistered backend name should return an error")
	}
	if !strings.Contains(err.Error(), "no-such-backend") {
		t.Errorf("error message should contain backend name, got: %v", err)
	}
}

func TestDefaultBackendPrefersCUDAWithCPUFallback(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New() default failed: %v", err)
	}
	defer eng.Close()
	got := eng.Backend()
	if got != "cuda" && got != "go" {
		t.Fatalf("unexpected default backend %q; want cuda or go", got)
	}
	if cudaEng, cudaErr := ocr.New(ocr.WithBackend("cuda")); cudaErr == nil {
		cudaEng.Close()
		if got != "cuda" {
			t.Fatalf("cuda is available on this host, so default backend should be \"cuda\", got %q", got)
		}
	} else if got != "go" {
		t.Fatalf("cuda is unavailable (%v), so default backend should fall back to \"go\", got %q", cudaErr, got)
	}
}
