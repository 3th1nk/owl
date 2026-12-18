package build

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/ml/model"
)

// CompileTableEncoder 编译表格结构识别模型（SLANet）的编码器。解码头是
// ONNX Loop（自回归 GRU），静态图不可表达，故只编译 encoder 部分：以
// outName（encoder 特征序列张量 [N,HW,96]）截断依赖闭包，并在尾部追加
// 解码头注意力的公共线性投影（feat·W_proj），单次前向输出 [N,HW,352]——
// 前 256 列为投影特征，后 96 列为原始特征（注意力的上下文聚合需要它）。
// GRU 循环在 pipeline 侧按 Loop 载荷权重手写解码。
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
			panic(err) // MustNewExec 的回调以 panic 传播建图错误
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

// closure 收集 outName 的依赖节点闭包（拓扑序）。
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
