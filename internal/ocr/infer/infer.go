// Package infer compiles ONNX OCR models into per-shape executors via
// onnx-gomlx (upstream conversion, operator coverage, and graph fusion).
// owl no longer builds inference graphs itself; this package only adapts owl's
// calling conventions:
//
//   - 4-rank image inputs are produced NHWC by the preprocessing (owl
//     convention) and transposed to the ONNX logical layout in-graph;
//   - one Model shares one variable store across its per-shape executors, so
//     weights are uploaded once per model.
package infer

import (
	"fmt"

	"github.com/gomlx/compute"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	"github.com/gomlx/gomlx/ml/model"
	onnx "github.com/gomlx/onnx-gomlx/onnx"
	onnxparser "github.com/gomlx/onnx-gomlx/onnx/parser"
)

// Model is a parsed ONNX model with its variable store (weights uploaded once
// and shared by all per-shape executors compiled from it).
type Model struct {
	m     onnx.Model
	store *model.Store
	names []string
	ranks []int
	outs  int
}

// Load parses ONNX model data and uploads its weights.
func Load(data []byte) (*Model, error) {
	m, err := onnxparser.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("infer: parse onnx: %w", err)
	}
	store := model.NewStore()
	if err := m.VariablesToScope(store.RootScope()); err != nil {
		m.Close()
		return nil, fmt.Errorf("infer: upload weights: %w", err)
	}
	names, inShapes := m.Inputs()
	_, outShapes := m.Outputs()
	ranks := make([]int, len(names))
	for i, s := range inShapes {
		ranks[i] = s.Rank()
	}
	return &Model{m: m, store: store, names: names, ranks: ranks, outs: len(outShapes)}, nil
}

// Metadata returns one metadata_props entry (e.g. "character") or "".
func (m *Model) Metadata(key string) string {
	md := m.m.Metadata()
	return md[key]
}

// Inputs returns the model input count.
func (m *Model) NumInputs() int { return len(m.names) }

// InputName returns the declared name of input i ("" when out of range);
// inputs are fed positionally in declaration order, so the order of these
// names is the schema the caller must match.
func (m *Model) InputName(i int) string {
	if i < 0 || i >= len(m.names) {
		return ""
	}
	return m.names[i]
}

// OutputDims returns the declared shape of output i (dynamic dims are -1).
func (m *Model) OutputDims(i int) []int {
	_, shapes := m.m.Outputs()
	if i < 0 || i >= len(shapes) {
		return nil
	}
	return append([]int(nil), shapes[i].Dimensions...)
}

// NumOutputs returns the model output count.
func (m *Model) NumOutputs() int { return m.outs }

// Exec is a shape-specialized executor. Inputs are fed in owl's physical
// conventions (4-rank inputs NHWC); outputs follow the ONNX graph's logical
// layout.
type Exec struct {
	exec *model.Exec
}

// Compile specializes an executor for the given concrete input shapes: one
// dims slice per model input, in input order, exactly as the caller feeds
// them (4-rank shapes NHWC). Inputs with dynamic declared dims (-1) take the
// concrete values from dims.
func (m *Model) Compile(backend compute.Backend, dims ...[]int) (*Exec, error) {
	if len(dims) != len(m.names) {
		return nil, fmt.Errorf("infer: model takes %d inputs, got %d shape specs", len(m.names), len(dims))
	}
	for i, d := range dims {
		if len(d) != m.ranks[i] {
			return nil, fmt.Errorf("infer: input %q rank %d != declared %d", m.names[i], len(d), m.ranks[i])
		}
	}
	numOut := m.outs
	ex, err := model.NewExecCanonical(backend, m.store, func(scope *model.Scope, g *graph.Graph, xs []*graph.Node) []*graph.Node {
		args := make(map[string]*graph.Node, len(xs))
		for i, x := range xs {
			if m.ranks[i] == 4 {
				// owl preprocessing produces NHWC; the ONNX conv stack is
				// declared NCHW. TransposeAllAxes picks output axis i from
				// input axis perm[i] (same convention as the ONNX Transpose
				// op): out = [N, C, H, W].
				x = graph.TransposeAllAxes(x, 0, 3, 1, 2)
			}
			args[m.names[i]] = x
		}
		return m.m.CallGraph(scope, g, args)
	}, len(m.names), numOut, false, true, true)
	if err != nil {
		return nil, fmt.Errorf("infer: compile: %w", err)
	}
	return &Exec{exec: ex}, nil
}

// MustRun runs the forward pass. ins order matches Compile. Returns all model
// outputs in graph output order.
func (e *Exec) MustRun(ins ...*tensors.Tensor) []*tensors.Tensor {
	args := make([]any, len(ins))
	for i, t := range ins {
		args[i] = t
	}
	return e.exec.MustCall(args...)
}

// Finalize releases the compiled artifact (the Model's store is shared and
// stays alive for the other executors).
func (e *Exec) Finalize() { e.exec.Finalize() }

// Finalize releases the parsed model and its weight store; all executors
// compiled from this Model must be Finalize'd first.
func (m *Model) Finalize() {
	m.store.Finalize()
	m.m.Close()
}
