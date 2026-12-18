// Package build 把 onnx.Model（OCR 三模型的 ONNX 图）编译为 gomlx 前向图。
//
// 布局：全图采用 channels-last（NHWC）物理布局，gomlx 的快速卷积只认它；
// ONNX 的轴语义（NCHW）经 build.go 的轴映射换算。动态算子（Shape/Reshape/
// Slice）按静态输入形状在编译期解析——OCR 模型的输入形状固定。
// 设计见 docs/design.md 8.2。
package build

import (
	"fmt"
	"os"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	"github.com/gomlx/gomlx/ml/model"
)

// Options 为编译选项：输入的静态形状（逻辑 NCHW）。
// 批维允许动态行进（动态维由 -1 表示，形状字符串 "N3HW" 由调用方给出）。
type Options struct {
	// BatchSize 为批大小；大于 0 时替换输入形状中的动态批维。
	BatchSize int
	// InputNCHW 为输入的逻辑形状（NCHW 域），批维用 -1 表示动态。
	InputNCHW []int
	// DwGrouped 为 true 时深度卷积走通用分组卷积（2D），不走 1D 展开
	// 快捷路径。compute v0.1.45 起 2D 深度卷积有 NHWC/NCHW SIMD 核，
	// 引擎缺省走此路径（实测快于 1D 展开）；false 保留供对照使用，
	// mps 等仅支持 2D 卷积的后端亦须为 true。
	DwGrouped bool
	// DebugOutput 指定以某节点输出替代模型输出（截断编译与分层对拍用）。
	DebugOutput string
}

// Compiled 为编译好的可执行模型：单输入单输出（OCR 三模型均如此）。
type Compiled struct {
	exec *model.Exec
}

// LayoutCompiled 为版面模型编译产物：3 输入（按图声明序，rank4 的 image 物理布局
// NHWC）+ 2 输出（[N,8] 检测行 + [B] 逐页框数，PP-DocLayoutV2 形态）。
type LayoutCompiled struct {
	exec *model.Exec
}

// Compile 把模型编译为可执行前向。输入张量按 opts.InputNCHW 的 NHWC 物理布局喂入。
func Compile(backend compute.Backend, m *onnx.Model, opts Options) (*Compiled, error) {
	if err := checkOps(m); err != nil {
		return nil, err
	}
	if len(m.Graph.Outputs) != 1 {
		return nil, fmt.Errorf("ocr: only single-output models supported, got %d outputs", len(m.Graph.Outputs))
	}
	b := &builder{m: m, opts: opts}
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		b.g = x.Graph()
		outs, err := b.run([]*graph.Node{x})
		if err != nil {
			panic(err) // MustNewExec 的回调以 panic 传播建图错误
		}
		return outs[0]
	})
	return &Compiled{exec: exec}, nil
}

// CompileLayout 编译版面模型（3 输入 2 输出）。输入顺序与 m.Graph.Inputs 声明一致
// （V2 为 im_shape/image/scale_factor），image 按物理 NHWC 喂入。
func CompileLayout(backend compute.Backend, m *onnx.Model, opts Options) (*LayoutCompiled, error) {
	if err := checkOps(m); err != nil {
		return nil, err
	}
	if len(m.Graph.Inputs) != 3 || len(m.Graph.Outputs) < 1 {
		return nil, fmt.Errorf("ocr: layout model expects 3 inputs, got %d/%d", len(m.Graph.Inputs), len(m.Graph.Outputs))
	}
	b := &builder{m: m, opts: opts}
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x0, x1, x2 *graph.Node) []*graph.Node {
		b.g = x0.Graph()
		outs, err := b.run([]*graph.Node{x0, x1, x2})
		if err != nil {
			panic(err) // 回调以 panic 传播建图错误
		}
		return outs
	})
	return &LayoutCompiled{exec: exec}, nil
}

// MustRunLayout 执行版面前向。args 顺序与 CompileLayout 声明一致。
func (c *LayoutCompiled) MustRunLayout(args ...*tensors.Tensor) []*tensors.Tensor {
	return c.exec.MustCall(args)
}

// Finalize 释放编译产物。
func (c *LayoutCompiled) Finalize() { c.exec.Finalize() }

// MustRun 执行前向。in 的物理布局为 NHWC（形状 InputNCHW 的轴重排）。
func (c *Compiled) MustRun(in *tensors.Tensor) *tensors.Tensor {
	return c.exec.MustCall1(in)
}

// Finalize 释放编译产物。
func (c *Compiled) Finalize() { c.exec.Finalize() }

// checkOps 校验模型算子清单在建图器支持范围内（白名单）。
func checkOps(m *onnx.Model) error {
	return checkOpsNodes(m.Graph.Nodes)
}

func checkOpsNodes(nodes []*onnx.Node) error {
	supported := map[string]bool{
		"Conv": true, "MaxPool": true, "AveragePool": true, "GlobalAveragePool": true,
		"BatchNormalization": true, "Relu": true, "Sigmoid": true, "HardSigmoid": true,
		"HardSwish": true, "Cast": true,
		"Add": true, "Mul": true, "Sub": true, "Div": true, "Erf": true, "Sqrt": true,
		"Pow": true, "Exp": true, "Identity": true, "Reshape": true, "Shape": true,
		"Slice": true, "Concat": true, "MatMul": true, "Softmax": true, "Transpose": true,
		"Squeeze": true, "Unsqueeze": true, "Gather": true, "ReduceMean": true,
		"Resize": true, "ConvTranspose": true,
		// 版面模型（PP-DocLayoutV2）批
		"LayerNormalization": true, "Expand": true, "Tile": true, "Range": true,
		"CumSum": true, "Clip": true, "Log": true, "Sin": true, "Cos": true,
		"Floor": true, "Abs": true, "Mod": true, "Min": true, "Max": true,
		"Where": true, "And": true, "Or": true, "Not": true,
		"Less": true, "LessOrEqual": true, "GreaterOrEqual": true, "Greater": true,
		"Equal": true, "NotEqual": true, "ArgMax": true, "ReduceMax": true,
		"ReduceSum": true, "Split": true, "TopK": true,
		"GatherND": true, "GatherElements": true, "ScatterND": true,
		"ScatterElements": true, "GridSample": true, "Einsum": true,
		// 公式模型批（PP-FormulaNet encoder）
		"ConstantOfShape": true, "Pad": true,
	}
	for _, n := range nodes {
		if !supported[n.OpType] {
			return fmt.Errorf("ocr: model contains unsupported operator %s (node %s)", n.OpType, n.Name)
		}
	}
	return nil
}

// builder 为单次建图的上下文。全部图节点以 NHWC 物理布局承载 NCHW 逻辑张量
// （rank ≠ 4 时物理即逻辑）。
type builder struct {
	m    *onnx.Model
	g    *graph.Graph
	opts Options
	vals map[string]*graph.Node
	// layouts 记录 4D 节点的物理布局："nhwc"（卷积流）或 "logical"（NCHW 语义，
	// 物理即逻辑）。rank ≠ 4 一律 logical。
	layouts map[string]string
	// constVals 记录形状域算子（Shape/Slice/Concat/Gather）的 int64 常量值，
	// 供 Reshape 目标等下游静态求值。
	constVals map[string][]int64
	// constF 浮点常量域（Cast-to-Float 起的形状算术链），与 constVals 互斥。
	constF map[string][]float32
	// constDims 记录 constVals 常量的声明形状（const 域丢秩后 Transpose 等
	// 形状敏感算子回查用；torch 导出的 shape 元数据链）。
	constDims map[string][]int
	// include 限定执行的节点集合（nil = 全量）；截断编译（如表格模型只建
	// encoder）用。闭包外的节点连同其后代一概跳过。
	include map[string]bool
	// byOut 输出名 → 产生节点（常量折叠回溯用）。
	byOut map[string]*onnx.Node
	// viByName 中间张量声明（OWL_LAYOUT_DEBUG 形状对照用）。
	viByName map[string]onnx.ValueInfo
}

// run 按图节点序建前向。inputs 与 m.Graph.Inputs 声明同序：rank4 输入按 NHWC
// 物理布局，其余逻辑域。返回与 m.Graph.Outputs 同序的逻辑域输出。
func (b *builder) run(inputs []*graph.Node) ([]*graph.Node, error) {
	b.vals = map[string]*graph.Node{}
	b.layouts = map[string]string{}
	b.constVals = map[string][]int64{}
	b.constF = map[string][]float32{}
	b.constDims = map[string][]int{}
	b.byOut = map[string]*onnx.Node{}
	for _, n := range b.m.Graph.Nodes {
		for _, o := range n.Outputs {
			b.byOut[o] = n
		}
	}
	dbg := os.Getenv("OWL_LAYOUT_DEBUG") != ""
	b.viByName = map[string]onnx.ValueInfo{}
	for _, vi := range b.m.Graph.ValueInfos {
		b.viByName[vi.Name] = vi
	}

	// initializer 预载（截断编译时只载闭包内节点引用到的，Loop 载荷等
	// 闭包外常量含非 float/int 形态，一并跳过）
	used := map[string]bool{}
	if b.include != nil {
		for _, n := range b.m.Graph.Nodes {
			if b.include[n.Outputs[0]] {
				for _, in := range n.Inputs {
					used[in] = true
				}
			}
		}
	}
	for _, init := range b.m.Graph.Initializers {
		if b.include != nil && !used[init.Name] {
			continue
		}
		n, err := b.constNode(init)
		if err != nil {
			return nil, err
		}
		b.vals[init.Name] = n
		if n.Rank() == 4 {
			b.layouts[init.Name] = "nhwc"
		} else {
			b.layouts[init.Name] = "logical"
		}
		if init.DataType == onnx.Int64 {
			b.constVals[init.Name] = init.Int64s()
			idims := make([]int, len(init.Dims))
			for i, d := range init.Dims {
				idims[i] = int(d)
			}
			b.constDims[init.Name] = idims
		}
		if init.DataType == onnx.Float && init.NumElements() <= 4 {
			b.constF[init.Name] = init.Floats()
		}
	}
	if len(inputs) != len(b.m.Graph.Inputs) {
		return nil, fmt.Errorf("ocr: input count %d != declared %d", len(inputs), len(b.m.Graph.Inputs))
	}
	for i, in := range b.m.Graph.Inputs {
		x := inputs[i]
		b.vals[in.Name] = x
		if len(in.Shape) == 4 {
			b.layouts[in.Name] = "nhwc"
		} else {
			b.layouts[in.Name] = "logical"
		}
	}

	var outs []*graph.Node
	for _, n := range b.m.Graph.Nodes {
		if b.include != nil && !b.include[n.Outputs[0]] {
			continue
		}
		out, err := b.node(n)
		if err != nil {
			return nil, fmt.Errorf("node %s(%s): %w", n.Name, n.OpType, err)
		}
		b.vals[n.Outputs[0]] = out
		b.layouts[n.Outputs[0]] = b.inferLayout(n)
		if dbg {
			b.debugShape(n, out)
		}
	}

	for _, o := range b.m.Graph.Outputs {
		name := o.Name
		if b.opts.DebugOutput != "" {
			// 截断编译（表格 encoder 等）以 DebugOutput 为唯一出口
			name = b.opts.DebugOutput
		}
		out, ok := b.vals[name]
		if !ok {
			return nil, fmt.Errorf("ocr: output %s not produced", name)
		}
		// 出口统一逻辑布局（物理 = 逻辑 NCHW）
		out = b.toLogical(name, out)
		b.layouts[name] = "logical"
		outs = append(outs, out)
	}
	return outs, nil
}

// viDims 取输出的全静态声明形状（符号维/缺声明返回 false）。
// const 域算子用它消歧标量/秩（constVals 只存扁平值）。
func (b *builder) viDims(name string) ([]int, bool) {
	vi, ok := b.viByName[name]
	if !ok || len(vi.Shape) == 0 {
		return nil, false
	}
	out := make([]int, 0, len(vi.Shape))
	for _, d := range vi.Shape {
		if d.Param != "" || d.Value <= 0 {
			return nil, false
		}
		out = append(out, int(d.Value))
	}
	return out, true
}

// debugShape 对照 ValueInfos 声明打印首个形状分歧（OWL_LAYOUT_DEBUG）。
// 符号维（Param 非空）跳过；rank4 nhwc 节点经 logicalDimsOf 反查后比较。
func (b *builder) debugShape(n *onnx.Node, out *graph.Node) {
	vi, ok := b.viByName[n.Outputs[0]]
	if !ok || len(vi.Shape) == 0 {
		return
	}
	logical := b.logicalDimsOf(n.Outputs[0], out)
	if len(logical) != len(vi.Shape) {
		fmt.Printf("[dbg-shape] %s(%s) 秩 %d != 声明 %d（built %v / declared %v）\n",
			n.Name, n.OpType, len(logical), len(vi.Shape), logical, vi.Shape)
		return
	}
	for i, d := range vi.Shape {
		if d.Param != "" || d.Value <= 0 {
			continue
		}
		if logical[i] != int(d.Value) {
			fmt.Printf("[dbg-shape] %s(%s) 轴 %d built %d != declared %d（built %v / declared %v）\n",
				n.Name, n.OpType, i, logical[i], d.Value, logical, vi.Shape)
			return
		}
	}
}

// inputDims 返回输入的逻辑 NCHW 形状（动态批维替换为 opts.BatchSize）。
func (b *builder) inputDims(rank int) []int {
	dims := make([]int, rank)
	copy(dims, b.opts.InputNCHW)
	if rank == 4 && dims[0] < 0 && b.opts.BatchSize > 0 {
		dims[0] = b.opts.BatchSize
	}
	return dims
}

// node 分发单个 ONNX 节点。
func (b *builder) node(n *onnx.Node) (out *graph.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("build panic: %v (node %s %s inputs %v)", r, n.Name, n.OpType, n.Inputs)
		}
	}()
	in := func(i int) (*graph.Node, error) {
		if i >= len(n.Inputs) {
			return nil, fmt.Errorf("missing input %d", i)
		}
		v, ok := b.vals[n.Inputs[i]]
		if !ok {
			return nil, fmt.Errorf("input %s undefined", n.Inputs[i])
		}
		return v, nil
	}
	switch n.OpType {
	case "Identity":
		if cv, ok := b.constVals[n.Inputs[0]]; ok {
			for _, o := range n.Outputs {
				b.constVals[o] = cv
			}
		}
		return in(0)
	case "Conv":
		return b.conv(n)
	case "MaxPool", "AveragePool", "GlobalAveragePool", "BatchNormalization":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		x = b.toNHWC(n.Inputs[0], x)
		switch n.OpType {
		case "MaxPool", "AveragePool":
			return b.pool(n, x)
		case "BatchNormalization":
			return b.batchNorm(n, x)
		default: // GlobalAveragePool：NHWC 的 H、W 轴；输出保持 (N,1,1,C)
			return graph.ReduceAndKeep(x, graph.ReduceMean, 1, 2), nil
		}
	case "Relu":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Max(x, graph.Const(b.g, float32(0))), nil
	case "Sigmoid":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Logistic(x), nil
	case "HardSigmoid":
		return b.hardSigmoid(n)
	case "HardSwish":
		return b.hardSwish(n)
	case "Cast":
		return b.cast(n)
	case "Add", "Mul", "Sub", "Div":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		if out, ok := b.constBinop(n, x, y); ok {
			return out, nil
		}
		x, y = b.matchLayout(n.Inputs[0], x, n.Inputs[1], y)
		return b.broadcast(n.OpType, n.Inputs[0], x, n.Inputs[1], y)
	case "Erf":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Erf(x), nil
	case "Sqrt":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Sqrt(x), nil
	case "Exp":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Exp(x), nil
	case "Pow":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		return graph.Pow(x, y), nil
	case "ReduceMean":
		return b.reduceMean(n)
	case "Reshape":
		return b.reshape(n)
	case "Shape":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		dims := b.logicalDimsOf(n.Inputs[0], x)
		dims64 := make([]int64, len(dims))
		for i, d := range dims {
			dims64[i] = int64(d)
		}
		for _, o := range n.Outputs {
			b.constVals[o] = dims64
		}
		return graph.Const(b.g, dims), nil
	case "Slice":
		return b.slice(n)
	case "Concat":
		return b.concat(n)
	case "MatMul":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		x = b.toLogical(n.Inputs[0], x)
		y = b.toLogical(n.Inputs[1], y)
		return b.matMul(x, y)
	case "Softmax":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		return graph.Softmax(x, b.mapAxis(n.Inputs[0], x, int(attrInt(n, "axis", -1)))), nil
	case "Transpose":
		return b.transpose(n)
	case "Squeeze":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		// 形状域：int64 常量去 1 维
		if cv, ok := b.constVals[n.Inputs[0]]; ok {
			// 值不变，仅输入形状去 1 维
			inDims := x.Shape().Dimensions
			ax := attrInts(n, "axes")
			drop := map[int]bool{}
			if len(ax) > 0 {
				for _, a := range ax {
					aa := int(a)
					if aa < 0 {
						aa += len(inDims)
					}
					drop[aa] = true
				}
			} else {
				for i, v := range inDims {
					if v == 1 {
						drop[i] = true
					}
				}
			}
			outDims := make([]int, 0, len(inDims))
			for i, v := range inDims {
				if !drop[i] {
					outDims = append(outDims, v)
				}
			}
			// const 域丢秩，声明形状权威（标量链保真）
			if vd, ok2 := b.viDims(n.Outputs[0]); ok2 && productOfInts(vd) == len(cv) {
				outDims = vd
			}
			for _, o := range n.Outputs {
				b.constVals[o] = append([]int64{}, cv...)
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(cv, outDims...)), nil
		}
		// 逻辑域计算：仅 nhwc 物理布局的 4 维输入转回 NCHW（逻辑 rank-4
		// 张量不动——V2 注意力数学在逻辑域，无端转置会错位）
		if x.Rank() == 4 && b.layoutOf(n.Inputs[0], x) == "nhwc" {
			x = graph.TransposeAllDims(x, 0, 3, 1, 2)
		}
		ax := attrInts(n, "axes")
		if len(ax) == 0 && len(n.Inputs) >= 2 && n.Inputs[1] != "" {
			// opset13：axes 为输入
			if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
				ax = t.Int64s()
			}
		}
		if len(ax) > 0 {
			return graph.Squeeze(x, asInts(ax)...), nil
		}
		return graph.Squeeze(x), nil
	case "Unsqueeze":
		return b.unsqueeze(n)
	case "Gather":
		return b.gather(n)
	case "Resize":
		return b.resize(n)
	case "ConvTranspose":
		return b.convTranspose(n)
	case "LayerNormalization":
		return b.layerNorm(n)
	case "Expand":
		return b.expandOp(n)
	case "Tile":
		return b.tileOp(n)
	case "Range":
		return b.rangeOp(n)
	case "CumSum":
		return b.cumSum(n)
	case "Clip":
		return b.clipOp(n)
	case "Mod":
		return b.modOp(n)
	case "ArgMax":
		return b.argMaxOp(n)
	case "ReduceMax":
		return b.reduceOp(n, graph.ReduceMax)
	case "ReduceSum":
		return b.reduceOp(n, graph.ReduceSum)
	case "Split":
		return b.splitOp(n)
	case "TopK":
		return b.topKOp(n)
	case "GatherND":
		return b.gatherND(n)
	case "GatherElements":
		return b.gatherElements(n)
	case "ScatterND":
		return b.scatterND(n)
	case "ScatterElements":
		return b.scatterElements(n)
	case "GridSample":
		return b.gridSample(n)
	case "ConstantOfShape":
		return b.constantOfShape(n)
	case "Pad":
		return b.padOp(n)
	case "Einsum":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		x = b.toLogical(n.Inputs[0], x)
		y = b.toLogical(n.Inputs[1], y)
		return graph.Einsum(attrStr(n, "equation"), x, y), nil
	case "Log", "Sin", "Cos", "Floor", "Abs", "Not":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		switch n.OpType {
		case "Log":
			return graph.Log(x), nil
		case "Sin":
			return graph.Sin(x), nil
		case "Cos":
			return graph.Cos(x), nil
		case "Floor":
			return graph.Floor(x), nil
		case "Abs":
			return graph.Abs(x), nil
		default:
			return graph.LogicalNot(x), nil
		}
	case "And", "Or":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		if n.OpType == "And" {
			return graph.LogicalAnd(x, y), nil
		}
		return graph.LogicalOr(x, y), nil
	case "Where":
		if out, ok := b.constWhere(n); ok {
			return out, nil
		}
		return b.whereOp(n)
	case "Less", "LessOrEqual", "GreaterOrEqual", "Greater", "Equal", "NotEqual":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		if out, ok := b.constCompare(n); ok {
			return out, nil
		}
		x, y = b.matchLayout(n.Inputs[0], x, n.Inputs[1], y)
		x, y = b.alignShapes(n.Inputs[0], x, n.Inputs[1], y)
		switch n.OpType {
		case "Less":
			return graph.LessThan(x, y), nil
		case "LessOrEqual":
			return graph.LessOrEqual(x, y), nil
		case "GreaterOrEqual":
			return graph.GreaterOrEqual(x, y), nil
		case "Greater":
			return graph.GreaterThan(x, y), nil
		case "Equal":
			return graph.Equal(x, y), nil
		default:
			return graph.NotEqual(x, y), nil
		}
	case "Max", "Min":
		x, err := in(0)
		if err != nil {
			return nil, err
		}
		y, err := in(1)
		if err != nil {
			return nil, err
		}
		if out, ok := b.constBinop(n, x, y); ok {
			return out, nil
		}
		return b.broadcast(n.OpType, n.Inputs[0], x, n.Inputs[1], y)
	default:
		return nil, fmt.Errorf("unsupported operator %s", n.OpType)
	}
}

// constNode 把 initializer 转为图常量。4D Float 重排为 NHWC 物理（逻辑 NCHW
// 语义不变）；卷积核不在此列——Conv 直接从 initializer 构造核，见 ops_conv.go。
func (b *builder) constNode(t *onnx.Tensor) (*graph.Node, error) {
	dims := make([]int, len(t.Dims))
	for i, d := range t.Dims {
		dims[i] = int(d)
	}
	switch t.DataType {
	case onnx.Float:
		if len(t.Dims) == 4 {
			return graph.ConstTensor(b.g, physTensorNHWC(t)), nil
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(t.Floats(), dims...)), nil
	case onnx.Int64:
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(t.Int64s(), dims...)), nil
	case onnx.Int32:
		v := t.Int32s()
		i64 := make([]int64, len(v))
		for i, x := range v {
			i64[i] = int64(x)
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(i64, dims...)), nil
	case onnx.Bool:
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(t.Bools(), dims...)), nil
	default:
		return nil, fmt.Errorf("constant %s dtype=%d unsupported", t.Name, t.DataType)
	}
}

// logicalDims 返回节点值的逻辑形状（nhwc 4D 反映射；其余物理即逻辑）。
// 位置变体：调用处拿不到名字时用（保守按物理反查）。
func (b *builder) logicalDims(x *graph.Node) []int {
	p := x.Shape().Dimensions
	if x.Rank() != 4 {
		return append([]int(nil), p...)
	}
	for _, v := range b.vals {
		_ = v
		break
	}
	return []int{p[0], p[3], p[1], p[2]}
}

// logicalDimsOf 按登记布局返回逻辑形状。
func (b *builder) logicalDimsOf(name string, x *graph.Node) []int {
	p := x.Shape().Dimensions
	if x.Rank() != 4 || b.layoutOf(name, x) != "nhwc" {
		return append([]int(nil), p...)
	}
	return []int{p[0], p[3], p[1], p[2]}
}

// inferLayout 按算子类别推断输出布局：卷积系输出 NHWC；shape 类输出逻辑；
// 逐元素/激活继承主输入。
func (b *builder) inferLayout(n *onnx.Node) string {
	switch n.OpType {
	case "Conv", "MaxPool", "AveragePool", "GlobalAveragePool", "BatchNormalization",
		"Resize", "ConvTranspose":
		return "nhwc"
	case "Reshape", "Slice", "Concat", "Transpose", "Squeeze", "Unsqueeze",
		"Gather", "MatMul", "Shape",
		// 版面模型批：全部逻辑域
		"LayerNormalization", "Expand", "Tile", "Range", "CumSum", "Clip", "Log",
		"Sin", "Cos", "Floor", "Abs", "Mod", "Min", "Max", "Where", "And", "Or",
		"Not", "Less", "LessOrEqual", "GreaterOrEqual", "Greater", "Equal",
		"NotEqual", "ArgMax", "Split", "TopK",
		"GatherND", "GatherElements", "ScatterND", "ScatterElements",
		"GridSample", "Einsum", "ConstantOfShape":
		return "logical"
	default:
		// 逐元素、激活等：matchLayout 混合布局时双方都提升为 nhwc，故任一
		// 输入为 nhwc 即输出 nhwc；否则继承第一个输入
		for _, in := range n.Inputs {
			if in == "" {
				continue
			}
			if l, ok := b.layouts[in]; ok && l == "nhwc" {
				return "nhwc"
			}
		}
		if n.Inputs[0] != "" {
			if l, ok := b.layouts[n.Inputs[0]]; ok {
				return l
			}
		}
		return "logical"
	}
}

// layoutOf 查节点布局（缺省 logical）。
func (b *builder) layoutOf(name string, x *graph.Node) string {
	if l, ok := b.layouts[name]; ok {
		return l
	}
	return "logical"
}

// toLogical 把节点转到逻辑布局（4D nhwc 转 NCHW 物理，其余原样）。
func (b *builder) toLogical(name string, x *graph.Node) *graph.Node {
	if x.Rank() == 4 && b.layoutOf(name, x) == "nhwc" {
		return graph.TransposeAllDims(x, 0, 3, 1, 2)
	}
	return x
}

// toNHWC 把节点转到 NHWC 物理（4D logical 转置，其余原样）。
func (b *builder) toNHWC(name string, x *graph.Node) *graph.Node {
	if x.Rank() == 4 && b.layoutOf(name, x) == "logical" {
		return graph.TransposeAllDims(x, 0, 2, 3, 1)
	}
	return x
}

// matchLayout 把两个逐元素操作数统一到相同布局（不一致时 logical 4D 转 NHWC）。
func (b *builder) matchLayout(nx string, x *graph.Node, ny string, y *graph.Node) (*graph.Node, *graph.Node) {
	lx, ly := b.layoutOf(nx, x), b.layoutOf(ny, y)
	if lx == ly || x.Rank() != 4 || y.Rank() != 4 {
		return x, y
	}
	if ly == "logical" {
		y = b.toNHWC(ny, y)
	} else {
		x = b.toNHWC(nx, x)
	}
	return x, y
}

// mapAxis 把逻辑 NCHW 轴号（支持负数）映射为物理轴；逻辑布局下原样。
func (b *builder) mapAxis(name string, x *graph.Node, a int) int {
	rank := x.Rank()
	if a < 0 {
		a += rank
	}
	if rank != 4 || b.layoutOf(name, x) != "nhwc" {
		return a
	}
	switch a {
	case 0:
		return 0
	case 1:
		return 3
	case 2:
		return 1
	case 3:
		return 2
	default:
		return a
	}
}

// attrInt 取整型属性，缺省 def。
func attrInt(n *onnx.Node, name string, def int64) int64 {
	if a := n.Attr(name); a != nil {
		return a.I
	}
	return def
}

func attrInts(n *onnx.Node, name string) []int64 {
	if a := n.Attr(name); a != nil {
		return a.Ints
	}
	return nil
}

// f32x 把 float32 标量包装为常量节点。
func f32x(g *graph.Graph, v float32) *graph.Node {
	return graph.ConstAsDType(g, dtypes.Float32, v)
}

// constScalar 取标量常量（constVals/constF/initializer），返回值与是否浮点。
func (b *builder) constScalar(name string) (float64, bool, bool) {
	if v, ok := b.constVals[name]; ok && len(v) == 1 {
		return float64(v[0]), false, true
	}
	if f, ok := b.constF[name]; ok && len(f) == 1 {
		return float64(f[0]), true, true
	}
	if t := b.m.Graph.Initializer(name); t != nil && t.NumElements() == 1 {
		switch t.DataType {
		case onnx.Float:
			return float64(t.Floats()[0]), true, true
		case onnx.Int64:
			return float64(t.Int64s()[0]), false, true
		case onnx.Int32:
			return float64(t.Int32s()[0]), false, true
		case onnx.Bool:
			v := float64(0)
			if t.Bools()[0] {
				v = 1
			}
			return v, false, true
		}
	}
	return 0, false, false
}

// constCompare 标量常量比较折叠：写 constVals（0/1），返回 bool 节点。
func (b *builder) constCompare(n *onnx.Node) (*graph.Node, bool) {
	a, _, ok1 := b.constScalar(n.Inputs[0])
	bv, _, ok2 := b.constScalar(n.Inputs[1])
	if !ok1 || !ok2 {
		return nil, false
	}
	var v bool
	switch n.OpType {
	case "Less":
		v = a < bv
	case "LessOrEqual":
		v = a <= bv
	case "GreaterOrEqual":
		v = a >= bv
	case "Greater":
		v = a > bv
	case "Equal":
		v = a == bv
	default:
		v = a != bv
	}
	for _, o := range n.Outputs {
		iv := int64(0)
		if v {
			iv = 1
		}
		b.constVals[o] = []int64{iv}
	}
	return graph.Const(b.g, []bool{v}), true
}

// constWhere 标量常量 Where 折叠。
func (b *builder) constWhere(n *onnx.Node) (*graph.Node, bool) {
	c, _, okc := b.constScalar(n.Inputs[0])
	if !okc {
		if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			fmt.Println("[dbg] constWhere miss cond", n.Name, n.Inputs[0])
		}
		return nil, false
	}
	a, _, oka := b.constScalar(n.Inputs[1])
	bv, _, okb := b.constScalar(n.Inputs[2])
	if !oka || !okb {
		if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			fmt.Println("[dbg] constWhere miss branch", n.Name, n.Inputs[1], n.Inputs[2], oka, okb)
		}
		return nil, false
	}
	v := a
	if c == 0 {
		v = bv
	}
	isF := b.foldIsFloat(n.Inputs[1]) || b.foldIsFloat(n.Inputs[2])
	for _, o := range n.Outputs {
		if isF {
			b.constF[o] = []float32{float32(v)}
		} else {
			b.constVals[o] = []int64{int64(v)}
		}
	}
	if isF {
		return graph.Const(b.g, []float32{float32(v)}), true
	}
	return graph.Const(b.g, []int64{int64(v)}), true
}

// constBinop 常量域二元算术：两侧来自 constVals/constF（或标量 initializer）
// 时静态求值，浮点侧写 constF、整型侧写 constVals。
func (b *builder) constBinop(n *onnx.Node, x, y *graph.Node) (*graph.Node, bool) {
	getF := func(name string) ([]float32, bool, bool) {
		if f, ok := b.constF[name]; ok {
			return f, true, true
		}
		if cv, ok := b.constVals[name]; ok {
			f := make([]float32, len(cv))
			for i, v := range cv {
				f[i] = float32(v)
			}
			return f, false, true
		}
		if t := b.m.Graph.Initializer(name); t != nil && t.DataType == onnx.Float && t.NumElements() <= 4 {
			return t.Floats(), true, true
		}
		return nil, false, false
	}
	af, xf, ok1 := getF(n.Inputs[0])
	bf, yf, ok2 := getF(n.Inputs[1])
	if !ok1 || !ok2 || len(af) != len(bf) {
		if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			fmt.Println("[dbg] constBinop miss", n.Name, n.Inputs[0], n.Inputs[1], ok1, ok2)
		}
		return nil, false
	}
	out := make([]float32, len(af))
	for i := range af {
		switch n.OpType {
		case "Add":
			out[i] = af[i] + bf[i]
		case "Sub":
			out[i] = af[i] - bf[i]
		case "Mul":
			out[i] = af[i] * bf[i]
		case "Div":
			if bf[i] == 0 {
				return nil, false
			}
			out[i] = af[i] / bf[i]
		case "Max":
			if af[i] > bf[i] {
				out[i] = af[i]
			} else {
				out[i] = bf[i]
			}
		case "Min":
			if af[i] < bf[i] {
				out[i] = af[i]
			} else {
				out[i] = bf[i]
			}
		}
	}
	floatDomain := xf || yf
	for _, o := range n.Outputs {
		if floatDomain {
			b.constF[o] = out
		} else {
			iv := make([]int64, len(out))
			for i, f := range out {
				iv[i] = int64(f)
			}
			b.constVals[o] = iv
		}
	}
	if floatDomain {
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(out, len(out))), true
	}
	iv := make([]int64, len(out))
	for i, f := range out {
		iv[i] = int64(f)
	}
	return graph.Const(b.g, iv), true
}

// asInts 把 []int64 转为 []int。
func asInts(v []int64) []int {
	out := make([]int, len(v))
	for i, x := range v {
		out[i] = int(x)
	}
	return out
}
