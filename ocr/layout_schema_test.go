package ocr

// Schema-pinning helper for authoring layout manifests: set
// OWL_LAYOUT_SCHEMA=<model dir> and run
//
//	go test ./ocr/ -run TestLayoutModelSchema -v
//
// It loads the directory's layout.onnx and prints the declared input
// names/order and output shapes, which a layout.json manifest must match
// (see docs/models.md).

import (
	"fmt"
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/infer"
)

func TestLayoutModelSchema(t *testing.T) {
	dir := os.Getenv("OWL_LAYOUT_SCHEMA")
	if dir == "" {
		t.Skip("set OWL_LAYOUT_SCHEMA=<model dir> to dump the layout model schema")
	}
	data, err := readModel(dir, "layout.onnx")
	if err != nil {
		t.Fatalf("read layout.onnx: %v", err)
	}
	m, err := infer.Load(data)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer m.Finalize()
	fmt.Printf("inputs (%d, fed positionally in this order):\n", m.NumInputs())
	for i := 0; i < m.NumInputs(); i++ {
		fmt.Printf("  %d: %s\n", i, m.InputName(i))
	}
	fmt.Printf("outputs (%d):\n", m.NumOutputs())
	for i := 0; i < m.NumOutputs(); i++ {
		fmt.Printf("  %d: dims %v\n", i, m.OutputDims(i))
	}
	if md := m.Metadata("character"); md != "" {
		fmt.Println("metadata character present")
	}
}
