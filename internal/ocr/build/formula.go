package build

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	"github.com/gomlx/gomlx/ml/model"
)

// CompileFormulaEncoder compiles the encoder part of the formula recognition
// model (PP-FormulaNet).
//
// The model top level = PPHGNetV2 backbone + projection + cross-attention K/V
// precomputation; the decoder is a single ONNX Loop subgraph (MBart
// autoregression + KV cache, cache length +1 per step, not expressible as a
// static graph). This function compiles all top-level node outputs captured by
// the Loop subgraph (cross K/V groups and encoder state) as compile outputs,
// producing them all in one forward pass; the decoder is hand-written on the
// pipeline side from Loop payloads (same pattern as the SLANet precedent).
func CompileFormulaEncoder(backend compute.Backend, m *onnx.Model, opts Options) (*FormulaCompiled, error) {
	loop := findLoop(m.Graph)
	if loop == nil {
		return nil, fmt.Errorf("ocr: formula model has no Loop subgraph")
	}
	body := loop.Attr("body")
	if body == nil || body.G == nil {
		return nil, fmt.Errorf("ocr: Loop has no body subgraph")
	}
	captured := capturedOutputs(m.Graph, body.G)
	if len(captured) == 0 {
		return nil, fmt.Errorf("ocr: Loop subgraph has no outer capture")
	}
	// Compile with the captured-name set as output closure (shallow-copy Graph with replaced Outputs; node set is shared read-only)
	var outInfos []onnx.ValueInfo
	byName := map[string]onnx.ValueInfo{}
	for _, vi := range m.Graph.ValueInfos {
		byName[vi.Name] = vi
	}
	for _, name := range captured {
		vi, ok := byName[name]
		if !ok {
			vi = onnx.ValueInfo{Name: name} // missing declaration: name only (builder.run uses the name as output)
		}
		outInfos = append(outInfos, vi)
	}
	g2 := *m.Graph
	g2.Outputs = outInfos
	m2 := *m
	m2.Graph = &g2
	nodes := closureMulti(m, captured)
	if err := checkOpsNodes(nodes); err != nil {
		return nil, err
	}
	b := &builder{m: &m2, opts: opts, include: nodeSet(nodes)}
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) []*graph.Node {
		b.g = x.Graph()
		outs, err := b.run([]*graph.Node{x})
		if err != nil {
			panic(err) // callback propagates graph-build errors via panic
		}
		return outs
	})
	return &FormulaCompiled{exec: exec, outs: captured}, nil
}

// findLoop returns the first Loop node in the graph.
func findLoop(g *onnx.Graph) *onnx.Node {
	for _, n := range g.Nodes {
		if n.OpType == "Loop" {
			return n
		}
	}
	return nil
}

// capturedOutputs returns names referenced by the subgraph and produced by
// top-level nodes (excluding initializers and names visible inside the
// subgraph), in graph node order regardless of topology.
func capturedOutputs(g *onnx.Graph, body *onnx.Graph) []string {
	visible := map[string]bool{}
	for _, in := range body.Inputs {
		visible[in.Name] = true
	}
	for _, n := range body.Nodes {
		for _, o := range n.Outputs {
			visible[o] = true
		}
	}
	for _, ini := range body.Initializers {
		visible[ini.Name] = true
	}
	prod := map[string]bool{}
	for _, n := range g.Nodes {
		for _, o := range n.Outputs {
			prod[o] = true
		}
	}
	inits := map[string]bool{}
	for _, ini := range g.Initializers {
		inits[ini.Name] = true
	}
	captured := map[string]bool{}
	for _, n := range body.Nodes {
		for _, in := range n.Inputs {
			if in != "" && !visible[in] && prod[in] && !inits[in] {
				captured[in] = true
			}
		}
	}
	var out []string
	for _, n := range g.Nodes {
		for _, o := range n.Outputs {
			if captured[o] {
				out = append(out, o)
			}
		}
	}
	return out
}

// closureMulti collects the dependency node closure of multiple output names
// (topological order, no duplicates).
func closureMulti(m *onnx.Model, outNames []string) []*onnx.Node {
	prod := map[string]*onnx.Node{}
	for _, n := range m.Graph.Nodes {
		prod[n.Outputs[0]] = n
	}
	seen := map[*onnx.Node]bool{}
	var out []*onnx.Node
	var visit func(name string)
	visit = func(name string) {
		n, ok := prod[name]
		if !ok || seen[n] {
			return
		}
		seen[n] = true
		for _, in := range n.Inputs {
			visit(in)
		}
		out = append(out, n)
	}
	for _, name := range outNames {
		visit(name)
	}
	return out
}

// FormulaCompiled is the formula encoder build artifact: single input
// [B,1,384,384] (physically NHWC with one channel), multiple outputs (in
// captured-name order).
type FormulaCompiled struct {
	exec *model.Exec
	outs []string
}

// MustRunFormula runs the encoder forward pass; outputs are in CapturedNames order.
func (c *FormulaCompiled) MustRunFormula(in *tensors.Tensor) []*tensors.Tensor {
	return c.exec.MustCall(in)
}

// CapturedNames returns the output names (for diagnostics and decoder alignment).
func (c *FormulaCompiled) CapturedNames() []string { return c.outs }

// Finalize releases the compiled artifact.
func (c *FormulaCompiled) Finalize() { c.exec.Finalize() }
