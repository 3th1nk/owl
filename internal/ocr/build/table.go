package build

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/ml/model"
)

// CompileTableEncoder compiles the encoder of the table-structure model (SLANet).
// The decoder head is an ONNX Loop (autoregressive GRU) that a static graph
// cannot express, so only the encoder is compiled: cut the dependency closure at
// outName (encoder feature sequence tensor [N,HW,96]), then append the shared
// linear projection of the decoder-head attention (feat*W_proj) at the tail.
// One forward pass outputs [N,HW,352] -- first 256 columns are projected
// features, last 96 are raw features (needed by attention context aggregation).
// The GRU loop is hand-decoded in the pipeline using the Loop-carried weights.
func CompileTableEncoder(backend compute.Backend, m *onnx.Model, opts Options, outName, projName string) (*Compiled, error) {
	nodes := closure(m, outName)
	if err := checkOpsNodes(nodes); err != nil {
		return nil, err
	}
	projW := m.Graph.Initializer(projName)
	if projW == nil || len(projW.Dims) != 2 {
		return nil, fmt.Errorf("ocr: projection weight %s missing or not 2D", projName)
	}
	opts.DebugOutput = outName
	b := &builder{m: m, opts: opts, include: nodeSet(nodes)}
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		b.g = x.Graph()
		outs, err := b.run([]*graph.Node{x})
		if err != nil {
			panic(err) // MustNewExec callback propagates graph-build errors via panic
		}
		feat := outs[0]
		wn, err := b.constNode(projW)
		if err != nil {
			panic(err)
		}
		proj, err := b.matMul(feat, wn)
		if err != nil {
			panic(err)
		}
		return graph.Concatenate([]*graph.Node{proj, feat}, 2)
	})
	return &Compiled{exec: exec}, nil
}

// closure collects the dependency node closure of outName (topological order).
func closure(m *onnx.Model, outName string) []*onnx.Node {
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
	visit(outName)
	return out
}

func nodeSet(nodes []*onnx.Node) map[string]bool {
	s := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		s[n.Outputs[0]] = true
	}
	return s
}
