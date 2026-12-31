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

func TestDetNormalizeZeroStdReturnsError(t *testing.T) {
	eng, err := ocr.New(ocr.WithDetNormalize([3]float64{0.5, 0.5, 0.5}, [3]float64{0.2, 0, 0.2}))
	if err == nil {
		eng.Close()
		t.Fatal("zero DetStd entry should return an error")
	}
	if !strings.Contains(err.Error(), "DetStd") {
		t.Errorf("error message should mention DetStd, got: %v", err)
	}
}
