// Package build compiles onnx.Model (the ONNX graphs of the three OCR models)
// into gomlx forward graphs.
//
// Layout: the whole graph uses a channels-last (NHWC) physical layout, the only
// one gomlx fast convolutions accept; ONNX axis semantics (NCHW) are converted
// by the axis mapping in build.go. Dynamic ops (Shape/Reshape/Slice) are
// resolved at compile time from static input shapes -- OCR model input shapes
// are fixed.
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

// Options are compile options: static input shapes (logical NCHW).
// The batch dim may be dynamic (dynamic dims are -1; the caller supplies the
// shape string "N3HW").
type Options struct {
	// BatchSize is the batch size; when > 0 it replaces the dynamic batch dim in the input shape.
	BatchSize int
	// InputNCHW is the logical input shape (NCHW domain); -1 marks a dynamic batch dim.
	InputNCHW []int
	// DwGrouped makes depthwise convolution use general grouped convolution (2D)
	// instead of the 1D-expansion fast path. Since compute v0.1.45, 2D depthwise
	// conv has NHWC/NCHW SIMD kernels; the engine uses this path by default
	// (measured faster than 1D expansion). false is kept for comparison;
	// backends that only support 2D convolution (e.g. mps) must also set it true.
	DwGrouped bool
	// DebugOutput replaces the model output with the given node's output (for
	// truncated compilation and layer-by-layer cross-checks).
	DebugOutput string
}

// Compiled is a compiled executable model: single input, single output (true for all three OCR models).
type Compiled struct {
	exec *model.Exec
}

// LayoutCompiled is the layout model build artifact: 3 inputs (in graph
// declaration order; the rank-4 image is physically NHWC) + 2 outputs ([N,8]
// detected rows + [B] boxes per page, PP-DocLayoutV2 form).
type LayoutCompiled struct {
	exec *model.Exec
}

// Compile compiles a model into an executable forward pass. Input tensors are
// fed in NHWC physical layout for opts.InputNCHW.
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
			panic(err) // MustNewExec's callback propagates graph-build errors via panic
		}
		return outs[0]
	})
	return &Compiled{exec: exec}, nil
}

// CompileLayout compiles the layout model (3 inputs, 2 outputs). Input order
// matches m.Graph.Inputs declarations (V2: im_shape/image/scale_factor); image
// is fed in physical NHWC.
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
			panic(err) // callback propagates graph-build errors via panic
		}
		return outs
	})
	return &LayoutCompiled{exec: exec}, nil
}

// MustRunLayout runs the layout forward pass. args order matches CompileLayout's declaration.
func (c *LayoutCompiled) MustRunLayout(args ...*tensors.Tensor) []*tensors.Tensor {
	return c.exec.MustCall(args)
}

// Finalize releases the compiled artifact.
func (c *LayoutCompiled) Finalize() { c.exec.Finalize() }

// MustRun runs the forward pass. in is physically NHWC (axes reordered from InputNCHW).
func (c *Compiled) MustRun(in *tensors.Tensor) *tensors.Tensor {
	return c.exec.MustCall1(in)
}

// Finalize releases the compiled artifact.
func (c *Compiled) Finalize() { c.exec.Finalize() }

// checkOps verifies the model op list is within the builder's supported whitelist.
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
		// layout model (PP-DocLayoutV2) batch
		"LayerNormalization": true, "Expand": true, "Tile": true, "Range": true,
		"CumSum": true, "Clip": true, "Log": true, "Sin": true, "Cos": true,
		"Floor": true, "Abs": true, "Mod": true, "Min": true, "Max": true,
		"Where": true, "And": true, "Or": true, "Not": true,
		"Less": true, "LessOrEqual": true, "GreaterOrEqual": true, "Greater": true,
		"Equal": true, "NotEqual": true, "ArgMax": true, "ReduceMax": true,
		"ReduceSum": true, "Split": true, "TopK": true,
		"GatherND": true, "GatherElements": true, "ScatterND": true,
		"ScatterElements": true, "GridSample": true, "Einsum": true,
		// formula model (PP-FormulaNet encoder) batch
		"ConstantOfShape": true, "Pad": true,
	}
	for _, n := range nodes {
		if !supported[n.OpType] {
			return fmt.Errorf("ocr: model contains unsupported operator %s (node %s)", n.OpType, n.Name)
		}
	}
	return nil
}

// builder is the context for a single graph build. All graph nodes carry NCHW
// logical tensors in NHWC physical layout (for rank != 4, physical equals logical).
type builder struct {
	m    *onnx.Model
	g    *graph.Graph
	opts Options
	vals map[string]*graph.Node
	// layouts records the physical layout of 4D nodes: "nhwc" (convolution stream)
	// or "logical" (NCHW semantics, physical equals logical). rank != 4 is always logical.
	layouts map[string]string
	// constVals records int64 constant values of shape-domain ops
	// (Shape/Slice/Concat/Gather) for downstream static evaluation such as Reshape
	// targets.
	constVals map[string][]int64
	// constF is the float constant domain (shape arithmetic chain from
	// Cast-to-Float); mutually exclusive with constVals.
	constF map[string][]float32
	// constDims records the declared shapes of constVals constants (for
	// shape-sensitive ops like Transpose to look up after the const domain drops
	// rank; torch-exported shape metadata chain).
	constDims map[string][]int
	// include restricts the executed node set (nil = all); used for truncated
	// compilation (e.g. table model builds only the encoder). Nodes outside the
	// closure and their descendants are skipped.
	include map[string]bool
	// byOut maps output name -> producing node (for constant-folding backtracking).
	byOut map[string]*onnx.Node
	// viByName holds intermediate tensor declarations (for OWL_LAYOUT_DEBUG shape checks).
	viByName map[string]onnx.ValueInfo
}

// run builds the forward pass in graph node order. inputs are in the same order
// as m.Graph.Inputs: rank-4 inputs physically NHWC, others in the logical domain.
// Returns logical-domain outputs in m.Graph.Outputs order.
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

	// Preload initializers (for truncated compilation, load only those referenced by
	// nodes in the closure; out-of-closure constants such as Loop payloads may have
	// non-float/int forms and are skipped).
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
		if out.Rank() == 4 {
			b.layouts[n.Outputs[0]] = b.inferLayout(n)
		} else {
			b.layouts[n.Outputs[0]] = "logical"
		}
		if dbg {
			b.debugShape(n, out)
		}
	}

	for _, o := range b.m.Graph.Outputs {
		name := o.Name
		if b.opts.DebugOutput != "" {
			// Truncated compilation (table encoder etc.) uses DebugOutput as the sole output
			name = b.opts.DebugOutput
		}
		out, ok := b.vals[name]
		if !ok {
			return nil, fmt.Errorf("ocr: output %s not produced", name)
		}
		// Outputs are uniformly in logical layout (physical = logical NCHW)
		out = b.toLogical(name, out)
		b.layouts[name] = "logical"
		outs = append(outs, out)
	}
	return outs, nil
}

// viDims returns the fully static declared output shape (false for symbolic dims
// or missing declaration). Used by const-domain ops to disambiguate scalar/rank
// (constVals stores only flat values).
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

// debugShape prints the first shape mismatch against ValueInfos declarations
// (OWL_LAYOUT_DEBUG). Symbolic dims (non-empty Param) are skipped; rank-4 nhwc
// nodes are reverse-looked-up via logicalDimsOf before comparison.
func (b *builder) debugShape(n *onnx.Node, out *graph.Node) {
	vi, ok := b.viByName[n.Outputs[0]]
	if !ok || len(vi.Shape) == 0 {
		return
	}
	logical := b.logicalDimsOf(n.Outputs[0], out)
	if len(logical) != len(vi.Shape) {
		fmt.Printf("[dbg-shape] %s(%s) rank %d != declared %d (built %v / declared %v)\n",
			n.Name, n.OpType, len(logical), len(vi.Shape), logical, vi.Shape)
		return
	}
	for i, d := range vi.Shape {
		if d.Param != "" || d.Value <= 0 {
			continue
		}
		if logical[i] != int(d.Value) {
			fmt.Printf("[dbg-shape] %s(%s) axis %d built %d != declared %d (built %v / declared %v)\n",
				n.Name, n.OpType, i, logical[i], d.Value, logical, vi.Shape)
			return
		}
	}
}

// inputDims returns the logical NCHW input shape (dynamic batch dim replaced by opts.BatchSize).
func (b *builder) inputDims(rank int) []int {
	dims := make([]int, rank)
	copy(dims, b.opts.InputNCHW)
	if rank == 4 && dims[0] < 0 && b.opts.BatchSize > 0 {
		dims[0] = b.opts.BatchSize
	}
	return dims
}

// node dispatches a single ONNX node.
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
		default: // GlobalAveragePool: NHWC H, W axes; output stays (N,1,1,C)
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
		// Shape domain: drop 1-dims from an int64 constant
		if cv, ok := b.constVals[n.Inputs[0]]; ok {
			// Value unchanged; only the input shape drops 1-dims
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
			// const domain drops rank; declared shape is authoritative (preserves scalar chains)
			if vd, ok2 := b.viDims(n.Outputs[0]); ok2 && productOfInts(vd) == len(cv) {
				outDims = vd
			}
			for _, o := range n.Outputs {
				b.constVals[o] = append([]int64{}, cv...)
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(cv, outDims...)), nil
		}
		// Logical-domain compute: only nhwc-physical 4D inputs are converted back to
		// NCHW (logical rank-4 tensors stay put -- V2 attention math is in the logical
		// domain; a gratuitous transpose would misalign)
		if x.Rank() == 4 && b.layoutOf(n.Inputs[0], x) == "nhwc" {
			x = graph.TransposeAllDims(x, 0, 3, 1, 2)
		}
		ax := attrInts(n, "axes")
		if len(ax) == 0 && len(n.Inputs) >= 2 && n.Inputs[1] != "" {
			// opset13: axes is an input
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

// constNode turns an initializer into a graph constant. 4D Float is reordered to
// NHWC physical (NCHW logical semantics unchanged); convolution kernels are
// excluded -- Conv builds kernels directly from initializers, see ops_conv.go.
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

// logicalDims returns the logical shape of a node value (4D nhwc reverse-mapped;
// otherwise physical equals logical). Positional variant for call sites without a
// name (conservatively reverse from physical).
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

// logicalDimsOf returns the logical shape according to the registered layout.
func (b *builder) logicalDimsOf(name string, x *graph.Node) []int {
	p := x.Shape().Dimensions
	if x.Rank() != 4 || b.layoutOf(name, x) != "nhwc" {
		return append([]int(nil), p...)
	}
	return []int{p[0], p[3], p[1], p[2]}
}

// inferLayout infers the output layout by op category: conv-family outputs NHWC;
// shape ops output logical; elementwise/activations inherit the main input.
func (b *builder) inferLayout(n *onnx.Node) string {
	switch n.OpType {
	case "Conv", "MaxPool", "AveragePool", "GlobalAveragePool", "BatchNormalization",
		"Resize", "ConvTranspose":
		return "nhwc"
	case "Reshape", "Slice", "Concat", "Transpose", "Squeeze", "Unsqueeze",
		"Gather", "MatMul", "Shape",
		// layout model batch: all logical domain
		"LayerNormalization", "Expand", "Tile", "Range", "CumSum", "Clip", "Log",
		"Sin", "Cos", "Floor", "Abs", "Mod", "Min", "Max", "Where", "And", "Or",
		"Not", "Less", "LessOrEqual", "GreaterOrEqual", "Greater", "Equal",
		"NotEqual", "ArgMax", "Split", "TopK",
		"GatherND", "GatherElements", "ScatterND", "ScatterElements",
		"GridSample", "Einsum", "ConstantOfShape":
		return "logical"
	default:
		// Elementwise, activations, etc.: matchLayout promotes both sides to nhwc on
		// mixed layouts, so any nhwc input yields nhwc output; otherwise inherit the
		// first input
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

// layoutOf looks up a node's layout (default "logical").
func (b *builder) layoutOf(name string, x *graph.Node) string {
	if l, ok := b.layouts[name]; ok {
		return l
	}
	return "logical"
}

// toLogical converts a node to logical layout (4D nhwc transposed to NCHW physical, others unchanged).
func (b *builder) toLogical(name string, x *graph.Node) *graph.Node {
	if x.Rank() == 4 && b.layoutOf(name, x) == "nhwc" {
		return graph.TransposeAllDims(x, 0, 3, 1, 2)
	}
	return x
}

// toNHWC converts a node to NHWC physical layout (4D logical transposed, others unchanged).
func (b *builder) toNHWC(name string, x *graph.Node) *graph.Node {
	if x.Rank() == 4 && b.layoutOf(name, x) == "logical" {
		return graph.TransposeAllDims(x, 0, 2, 3, 1)
	}
	return x
}

// matchLayout aligns two elementwise operands to the same layout (on mismatch, logical 4D is converted to NHWC).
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

// mapAxis maps a logical NCHW axis (negative allowed) to the physical axis; unchanged in logical layout.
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

// attrInt returns an integer attribute, defaulting to def.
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

// f32x wraps a float32 scalar as a constant node.
func f32x(g *graph.Graph, v float32) *graph.Node {
	return graph.ConstAsDType(g, dtypes.Float32, v)
}

// constScalar gets a scalar constant (constVals/constF/initializer), returning
// value, whether it is float, and whether it was found.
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

// constCompare folds a comparison of scalar constants: writes constVals (0/1)
// and returns a bool node.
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

// constWhere folds a scalar-constant Where.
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

// constBinop evaluates constant-domain binary arithmetic statically when both
// sides come from constVals/constF (or scalar initializers); writes constF for
// the float side and constVals for the int side.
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

// asInts converts []int64 to []int.
func asInts(v []int64) []int {
	out := make([]int, len(v))
	for i, x := range v {
		out[i] = int(x)
	}
	return out
}
