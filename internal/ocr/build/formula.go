package build

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	"github.com/gomlx/gomlx/ml/model"
)

// CompileFormulaEncoder 编译公式识别模型（PP-FormulaNet）的 encoder 部分。
//
// 模型顶层 = PPHGNetV2 backbone + projection + cross-attention K/V 预计算，
// decoder 是单个 ONNX Loop 子图（MBart 自回归 + KV cache，cache 长度每步 +1，
// 静态图不可表达）。本函数把 Loop 子图捕获的全部顶层节点输出（cross K/V 组
// 与 encoder 状态）作为编译输出，一次前向全部产出；decoder 由 pipeline 侧
// 按 Loop 载荷手写（SLANet 先例同款）。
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
	// 以捕获名集合为输出闭包编译（浅拷贝 Graph 换 Outputs，节点集共享只读）
	var outInfos []onnx.ValueInfo
	byName := map[string]onnx.ValueInfo{}
	for _, vi := range m.Graph.ValueInfos {
		byName[vi.Name] = vi
	}
	for _, name := range captured {
		vi, ok := byName[name]
		if !ok {
			vi = onnx.ValueInfo{Name: name} // 缺声明：仅名字（builder.run 以名为出口）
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
			panic(err) // 回调以 panic 传播建图错误
		}
		return outs
	})
	return &FormulaCompiled{exec: exec, outs: captured}, nil
}

// findLoop 返回图中第一个 Loop 节点。
func findLoop(g *onnx.Graph) *onnx.Node {
	for _, n := range g.Nodes {
		if n.OpType == "Loop" {
			return n
		}
	}
	return nil
}

// capturedOutputs 返回子图引用且由顶层节点产出的名字（排除 initializer 与
// 子图内部可见名），拓扑无关按图节点序返回。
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

// closureMulti 收集多个输出名的依赖节点闭包（拓扑序，无重复）。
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

// FormulaCompiled 为公式 encoder 编译产物：单输入 [B,1,384,384]（物理 NHWC
// 单通道），多输出（捕获名序）。
type FormulaCompiled struct {
	exec *model.Exec
	outs []string
}

// MustRunFormula 执行 encoder 前向，输出与 CapturedNames 同序。
func (c *FormulaCompiled) MustRunFormula(in *tensors.Tensor) []*tensors.Tensor {
	return c.exec.MustCall(in)
}

// CapturedNames 返回输出名（诊断与 decoder 对位用）。
func (c *FormulaCompiled) CapturedNames() []string { return c.outs }

// Finalize 释放编译产物。
func (c *FormulaCompiled) Finalize() { c.exec.Finalize() }
