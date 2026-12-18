package build

import (
	"fmt"
	"os"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
)

// input returns the graph value of node input i.
func (b *builder) input(n *onnx.Node, i int) (*graph.Node, error) {
	if i >= len(n.Inputs) {
		return nil, fmt.Errorf("missing input %d", i)
	}
	v, ok := b.vals[n.Inputs[i]]
	if !ok {
		return nil, fmt.Errorf("input %s undefined", n.Inputs[i])
	}
	return v, nil
}

// reshapeTarget resolves a Reshape target shape (attribute, initializer, or
// in-graph constant node) and resolves 0/-1 into concrete dims.
func (b *builder) reshapeTarget(n *onnx.Node, x *graph.Node) ([]int, error) {
	var target []int64
	if a := n.Attr("shape"); a != nil {
		target = a.Ints
	} else if len(n.Inputs) >= 2 {
		if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
			if len(t.Dims) == 0 {
				// scalar target (p2o output) -> reshape to scalar
				target = []int64{}
			} else if target = t.Int64s(); target == nil {
				// empty-vector target (p2o output): Int64s is nil, same as "present but empty"
				target = []int64{}
			}
		} else if cv, ok := b.constVals[n.Inputs[1]]; ok {
			// shape computed in-graph (Shape->Slice->Concat chain), statically evaluated at build time
			target = cv
		} else if f, ok := b.constF[n.Inputs[1]]; ok {
			target = make([]int64, len(f))
			for i, v := range f {
				target[i] = int64(v)
			}
		} else {
			return nil, fmt.Errorf("reshape target from non-constant node %s, not supported yet", n.Inputs[1])
		}
	}
	if target == nil {
		return nil, fmt.Errorf("reshape has no target shape")
	}
	logical := b.logicalDimsOf(n.Inputs[0], x)
	out := make([]int, len(target))
	known := -1
	for i, v := range target {
		switch {
		case v == -1:
			known = i
			out[i] = 1
		case v == 0:
			if i >= len(logical) {
				return nil, fmt.Errorf("reshape dim 0 out of range")
			}
			out[i] = logical[i]
		default:
			out[i] = int(v)
		}
	}
	if known >= 0 {
		// -1 = total input elements / product of other target dims
		total := 1
		for _, d := range logical {
			total *= d
		}
		rest := 1
		for i, v := range out {
			if i != known {
				rest *= v
			}
		}
		out[known] = total / rest
	}
	return out, nil
}

// reshape: logical-domain op; the target shape is in the logical NCHW domain.
func (b *builder) reshape(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	// Shape domain: reshape an int64 constant sequence (element order unchanged, only shape changes); register for downstream evaluation
	if cv, ok := b.constVals[n.Inputs[0]]; ok {
		outDims, err := b.reshapeTarget(n, x)
		if err != nil {
			return nil, err
		}
		if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == len(cv) {
			outDims = vd
		}
		for _, o := range n.Outputs {
			b.constVals[o] = append([]int64{}, cv...)
			b.constDims[o] = outDims
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(cv, outDims...)), nil
	}
	x = b.toLogical(n.Inputs[0], x)
	// runtime target chain (arithmetic shapes that break the const chain) falls back to the declared shape
	if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == productOfInts(x.Shape().Dimensions) {
		return graph.Reshape(x, vd...), nil
	}
	target, err := b.reshapeTarget(n, x)
	if err != nil {
		return nil, err
	}
	if len(target) == 0 {
		// p2o converter output has had a rank-0 target (non-standard); treat as identity
		return x, nil
	}
	return graph.Reshape(x, target...), nil
}

// sliceParams extracts Slice starts/ends/axes (opset 9 attributes or opset 11+ inputs).
func (b *builder) sliceParams(n *onnx.Node, starts, ends, axes *[]int64) {
	b.sliceParamsSteps(n, starts, ends, axes, nil)
}

// sliceParamsSteps is as above, optionally returning steps (5th input; torch exports often carry -1 reverse).
func (b *builder) sliceParamsSteps(n *onnx.Node, starts, ends, axes, steps *[]int64) {
	if a := n.Attr("starts"); a != nil {
		*starts, *ends, *axes = a.Ints, n.Attr("ends").Ints, n.Attr("axes").Ints
		return
	}
	for _, idx := range []struct {
		pos int
		dst *[]int64
	}{{1, starts}, {2, ends}, {3, axes}, {4, steps}} {
		if idx.dst == nil || idx.pos >= len(n.Inputs) || n.Inputs[idx.pos] == "" {
			continue
		}
		if t := b.m.Graph.Initializer(n.Inputs[idx.pos]); t != nil {
			if len(t.Dims) == 0 {
				// scalar parameter -> single element
				if v := t.Int64s(); len(v) == 1 {
					*idx.dst = v
				}
			} else {
				*idx.dst = t.Int64s()
			}
			continue
		}
		// const domain (scalar arithmetic chains such as Where/Min)
		if v, ok := b.constVals[n.Inputs[idx.pos]]; ok && len(v) == 1 {
			*idx.dst = v
		} else if f, ok := b.constF[n.Inputs[idx.pos]]; ok && len(f) == 1 {
			*idx.dst = []int64{int64(f[0])}
		} else if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
			fmt.Println("[dbg] sliceParams miss", n.Name, "slot", idx.pos, n.Inputs[idx.pos])
		}
	}
}

// slice: logical-domain op; opset 9 uses attributes (starts/ends/axes), opset 11+ uses inputs.
func (b *builder) slice(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	// Shape domain: evaluate on the Go side when the input is an int64 constant.
	// With a declared shape, slice by axis semantics (torch-exported shape
	// metadata chains slice rows of 2D constants with -1 reverse steps); without
	// a shape, slice flat elements.
	if cv, ok := b.constVals[n.Inputs[0]]; ok {
		var starts, ends, axes, steps []int64
		b.sliceParamsSteps(n, &starts, &ends, &axes, &steps)
		inDims := b.constDimsOf(n.Inputs[0])
		if len(inDims) > 0 && len(starts) == len(axes) && productOfInts(inDims) == len(cv) {
			outDims := append([]int(nil), inDims...)
			ranges := make([]sliceRange, len(inDims))
			for i := range ranges {
				ranges[i] = sliceRange{0, inDims[i], 1}
			}
			for i := range starts {
				ax := int(axes[i])
				if ax < 0 {
					ax += len(inDims)
				}
				if ax < 0 || ax >= len(inDims) {
					continue
				}
				step := int64(1)
				if i < len(steps) {
					step = steps[i]
				}
				sz := inDims[ax]
				var r sliceRange
				if step < 0 {
					// reverse (observed torch-export sentinel end semantics: full-axis reverse up to the head)
					sv := sliceClampStart(int(starts[i]), sz)
					r = sliceRange{sv, -1, -1}
					outDims[ax] = sv + 1
				} else {
					sv := sliceClampStart(int(starts[i]), sz)
					ev := sliceClampEnd(int(ends[i]), sz)
					r = sliceRange{sv, ev, 1}
					outDims[ax] = ev - sv
				}
				ranges[ax] = r
			}
			out := constSliceValues(cv, inDims, ranges)
			for _, o := range n.Outputs {
				b.constVals[o] = out
				b.constDims[o] = outDims
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(out, outDims...)), nil
		}
		out := make([]int64, 0, len(cv))
		for i := range starts {
			sz := len(cv)
			sv := sliceClampStart(int(starts[i]), sz)
			ev := sliceClampEnd(int(ends[i]), sz)
			out = append(out, cv[sv:ev]...)
		}
		if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == len(out) {
			for _, o := range n.Outputs {
				b.constVals[o] = out
				b.constDims[o] = vd
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(out, vd...)), nil
		}
		for _, o := range n.Outputs {
			b.constVals[o] = out
			b.constDims[o] = []int{len(out)}
		}
		return graph.Const(b.g, out), nil
	}
	x = b.toLogical(n.Inputs[0], x)
	var starts, ends, axes []int64
	b.sliceParams(n, &starts, &ends, &axes)
	if len(starts) != len(ends) || len(starts) != len(axes) {
		return nil, fmt.Errorf("slice starts/ends/axes length mismatch")
	}
	rank := x.Rank()
	logical := b.logicalDimsOf(n.Inputs[0], x)
	specs := make([]graph.SliceAxisSpec, rank)
	for i := 0; i < rank; i++ {
		specs[i] = graph.AxisRangeToEnd(0) // default: keep all
	}
	for i := range starts {
		ax := int(axes[i])
		if ax < 0 {
			ax += rank // ONNX negative axis
		}
		s, e := int(starts[i]), int(ends[i])
		size := logical[ax]
		// torch-export sentinel: large negative start/end means "from head/to tail" (ends=-INT64_MAX form)
		if s < -(1 << 62) {
			s = 0
		}
		if e < -(1 << 62) {
			e = size
		}
		if s < 0 {
			s += size
		}
		if e < 0 {
			e += size
		}
		if s < 0 {
			s = 0
		}
		if e < 0 {
			e = 0
		}
		if e > size {
			e = size
		}
		specs[ax] = graph.AxisRange(s, e)
	}
	return graph.Slice(x, specs...), nil
}

// constDimsOf returns a const constant's declared shape (constDims first, fallback viDims).
func (b *builder) constDimsOf(name string) []int {
	if d, ok := b.constDims[name]; ok {
		return d
	}
	if d, ok := b.viDims(name); ok {
		return d
	}
	return nil
}

// allConst reports whether all inputs are registered int64 constants and returns their values.
func (b *builder) allConst(names []string) ([][]int64, bool) {
	vals := make([][]int64, 0, len(names))
	for _, name := range names {
		if name == "" {
			continue
		}
		cv, ok := b.constVals[name]
		if !ok {
			return nil, false
		}
		vals = append(vals, cv)
	}
	return vals, len(vals) > 0
}

// concat: logical-domain op.
func (b *builder) concat(n *onnx.Node) (*graph.Node, error) {
	// Shape domain: concatenate on the Go side when all inputs are int64 constants
	if cvs, ok := b.allConst(n.Inputs); ok {
		var out []int64
		for _, cv := range cvs {
			out = append(out, cv...)
		}
		if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == len(out) && len(vd) != 1 {
			for _, o := range n.Outputs {
				b.constVals[o] = out
				b.constDims[o] = vd
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(out, vd...)), nil
		}
		for _, o := range n.Outputs {
			b.constVals[o] = out
			b.constDims[o] = []int{len(out)}
		}
		return graph.Const(b.g, out), nil
	}
	ops := make([]*graph.Node, len(n.Inputs))
	for i, name := range n.Inputs {
		v, ok := b.vals[name]
		if !ok {
			return nil, fmt.Errorf("input %s undefined", name)
		}
		ops[i] = b.toLogical(name, v)
	}
	ax := int(attrInt(n, "axis", 0)) // logical domain; axis applies as-is
	return graph.Concatenate(ops, ax), nil
}

// transpose: logical-domain op; perm is a logical-domain permutation applied directly.
func (b *builder) transpose(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	rank := x.Rank()
	perm := attrInts(n, "perm")
	if len(perm) == 0 {
		perm = make([]int64, rank)
		for i := range perm {
			perm[i] = int64(rank - 1 - i)
		}
	}
	// Shape domain: permute an int64 constant by its declared shape (torch-exported shape metadata chain)
	if cv, ok := b.constVals[n.Inputs[0]]; ok && len(perm) > 1 {
		dims := b.constDimsOf(n.Inputs[0])
		if len(dims) == 0 {
			// output declares the original shape (tolerate symbolic dims; keep rank and positive dims only)
			if vi, ok2 := b.viByName[n.Outputs[0]]; ok2 && len(vi.Shape) == len(perm) {
				dims = make([]int, len(vi.Shape))
				valid := true
				for i, d := range vi.Shape {
					if d.Param != "" || d.Value <= 0 {
						valid = false
						break
					}
					dims[i] = int(d.Value)
				}
				if !valid {
					dims = nil
				}
			}
		}
		if len(dims) == len(perm) {
			p := make([]int, len(perm))
			for i, v := range perm {
				p[i] = int(v)
			}
			outDims := make([]int, len(dims))
			for i, pi := range p {
				outDims[i] = dims[pi]
			}
			out := make([]int64, len(cv))
			// input strides
			strides := make([]int, len(dims))
			s := 1
			for i := len(dims) - 1; i >= 0; i-- {
				strides[i] = s
				s *= dims[i]
			}
			idx := make([]int, len(dims))
			for k := range out {
				// output coords -> input linear index (perm[i] = input axis for output axis i)
				pos := 0
				for i := range outDims {
					pos += idx[i] * strides[perm[i]]
				}
				out[k] = cv[pos]
				for i := len(idx) - 1; i >= 0; i-- {
					idx[i]++
					if idx[i] < outDims[i] {
						break
					}
					idx[i] = 0
				}
			}
			for _, o := range n.Outputs {
				b.constVals[o] = out
				b.constDims[o] = outDims
			}
			if os.Getenv("OWL_PAD_DEBUG") != "" {
				fmt.Printf("[tr] %s dims=%v perm=%v in=%v out=%v\n", n.Name, dims, perm, cv, out)
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(out, outDims...)), nil
		}
	}
	x = b.toLogical(n.Inputs[0], x)
	rank = x.Rank()
	p := make([]int, rank)
	for i, v := range perm {
		p[i] = int(v)
	}
	return graph.TransposeAllDims(x, p...), nil
}

// unsqueeze: logical-domain op; values unchanged, inserts size-1 dims into the input shape.
func (b *builder) unsqueeze(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	var axes []int64
	if len(n.Inputs) >= 2 && n.Inputs[1] != "" {
		if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
			axes = t.Int64s()
		}
	} else {
		axes = attrInts(n, "axes")
	}
	// Shape domain: int64 constant
	if cv, ok := b.constVals[n.Inputs[0]]; ok {
		// const-domain tensors lose scalar rank and newRank derivation is off; fully static declared shape takes precedence
		if vi, ok := b.viByName[n.Outputs[0]]; ok && len(vi.Shape) > 0 {
			outDims := make([]int, 0, len(vi.Shape))
			bad := false
			for _, d := range vi.Shape {
				if d.Param != "" || d.Value <= 0 {
					bad = true
					break
				}
				outDims = append(outDims, int(d.Value))
			}
			if !bad {
				for _, o := range n.Outputs {
					b.constVals[o] = append([]int64{}, cv...)
				}
				return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(cv, outDims...)), nil
			}
		}
		inDims := x.Shape().Dimensions
		newRank := len(inDims) + len(axes)
		used := map[int]bool{}
		for _, a := range axes {
			aa := int(a)
			if aa < 0 {
				aa += newRank
			}
			used[aa] = true
		}
		outDims := make([]int, 0, newRank)
		j := 0
		for i := 0; i < newRank; i++ {
			if used[i] {
				outDims = append(outDims, 1)
			} else {
				outDims = append(outDims, inDims[j])
				j++
			}
		}
		for _, o := range n.Outputs {
			b.constVals[o] = append([]int64{}, cv...)
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(cv, outDims...)), nil
	}
	x = b.toLogical(n.Inputs[0], x)
	inDims := x.Shape().Dimensions
	newRank := len(inDims) + len(axes)
	used := map[int]bool{}
	for _, a := range axes {
		aa := int(a)
		if aa < 0 {
			aa += newRank
		}
		used[aa] = true
	}
	outDims := make([]int, 0, newRank)
	j := 0
	for i := 0; i < newRank; i++ {
		if used[i] {
			outDims = append(outDims, 1)
		} else {
			outDims = append(outDims, inDims[j])
			j++
		}
	}
	// Keep data as-is and Reshape directly to the target shape (InsertAxes inserts
	// sequentially, so inserting multiple axes at once is misaligned); element count
	// is unchanged and the declared shape takes precedence (corrects upstream
	// const-domain rank drift)
	if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == productOfInts(outDims) {
		outDims = vd
	}
	return graph.Reshape(x, outDims...), nil
}

// gather: logical-domain op. Constant indices use Slice + Concat; runtime
// indices (TopK/argsort chains) transpose the indexed axis to 0 and use gomlx
// Gather (index vector last dim 1).
func (b *builder) gather(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	// Const domain: index into a 1D shape vector (Shape->Gather chain); register for downstream folding
	if cv, ok := b.constVals[n.Inputs[0]]; ok {
		var cidx []int64
		if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
			cidx = t.Int64s()
		} else if iv, ok2 := b.constVals[n.Inputs[1]]; ok2 {
			cidx = iv
		}
		if cidx != nil {
			out := make([]int64, 0, len(cidx))
			bad := false
			for _, i := range cidx {
				ii := int(i)
				if ii < 0 {
					ii += len(cv)
				}
				if ii < 0 || ii >= len(cv) {
					bad = true
					break
				}
				out = append(out, cv[ii])
			}
			if !bad {
				for _, o := range n.Outputs {
					b.constVals[o] = out
				}
				return graph.Const(b.g, out), nil
			}
		}
	}
	if b.m.Graph.Initializer(n.Inputs[1]) == nil {
		return b.gatherRuntime(n, x)
	}
	var idx []int64
	if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
		idx = t.Int64s()
	}
	x = b.toLogical(n.Inputs[0], x)
	ax := int(attrInt(n, "axis", 0))
	size := x.Shape().Dimensions[ax]
	parts := make([]*graph.Node, 0, len(idx))
	for _, i := range idx {
		ii := int(i)
		if ii < 0 {
			ii += size
		}
		specs := make([]graph.SliceAxisSpec, x.Rank())
		for k := range specs {
			specs[k] = graph.AxisRangeToEnd(0)
		}
		specs[ax] = graph.AxisElem(ii)
		parts = append(parts, graph.Slice(x, specs...))
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return graph.Concatenate(parts, ax), nil
}

// matMul: logical-domain op (operands come from shape-op downstream, so physical
// equals logical). ONNX MatMul (numpy.matmul) semantics: contract lhs[-1] with
// rhs[-2]. When rhs is a 2D weight, collapse lhs leading dims into one 2D multiply
// and expand back (gomlx DotGeneral requires equal batch-axis counts on both sides).
func (b *builder) matMul(x, y *graph.Node) (*graph.Node, error) {
	if y.Rank() == 2 && x.Rank() > 2 {
		xs := x.Shape().Dimensions
		m := 1
		for _, d := range xs[:len(xs)-1] {
			m *= d
		}
		k := xs[len(xs)-1]
		x2 := graph.Reshape(x, m, k)
		out := graph.DotGeneral(x2, []int{1}, nil, y, []int{0}, nil)
		out = graph.Reshape(out, append(append([]int{}, xs[:len(xs)-1]...), y.Shape().Dimensions[1])...)
		return out, nil
	}
	if x.Rank() == 2 && y.Rank() == 2 {
		return graph.DotGeneral(x, []int{1}, nil, y, []int{0}, nil), nil
	}
	lc := []int{x.Rank() - 1}
	rc := []int{y.Rank() - 2}
	lb := make([]int, 0, x.Rank()-2)
	for i := 0; i < x.Rank()-2; i++ {
		lb = append(lb, i)
	}
	rb := make([]int, 0, y.Rank()-2)
	for i := 0; i < y.Rank()-2; i++ {
		rb = append(rb, i)
	}
	if len(lb) == len(rb) {
		return graph.DotGeneral(x, lc, lb, y, rc, rb), nil
	}
	return nil, fmt.Errorf("matmul form unsupported: %v · %v", x.Shape(), y.Shape())
}

// resize: logical-domain op (H/W independent index mapping; nearest has no
// interpolation coefficients). det FPN upsampling: nearest + asymmetric + floor,
// scale-based enlargement.
func (b *builder) resize(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	x = b.toLogical(n.Inputs[0], x)
	mode := attrStr(n, "mode")
	if mode != "" && mode != "nearest" {
		return nil, fmt.Errorf("resize mode %s not supported yet", mode)
	}
	dims := x.Shape().Dimensions // logical NCHW
	var outH, outW int
	var sc *onnx.Tensor
	if len(n.Inputs) >= 3 {
		sc = b.m.Graph.Initializer(n.Inputs[2])
	}
	// sizes take precedence (the two opset 13 inputs are either/or; the other is
	// an empty tensor): the SLANet FPN target size is statically evaluated from a
	// Shape->Cast->Concat chain and registered in constVals.
	if len(n.Inputs) >= 4 {
		if cv, ok := b.constVals[n.Inputs[3]]; ok && len(cv) == 4 {
			outH, outW = int(cv[2]), int(cv[3])
		}
	}
	if outH == 0 || outW == 0 {
		if sc == nil {
			return nil, fmt.Errorf("resize scales missing")
		}
		if sc.DataType == onnx.Float {
			f := sc.Floats()
			if len(f) != 4 {
				return nil, fmt.Errorf("unsupported resize scales %v", f)
			}
			outH = int(float64(dims[2]) * float64(f[2]))
			outW = int(float64(dims[3]) * float64(f[3]))
		} else {
			sizes := sc.Int64s()
			if len(sizes) != 4 {
				return nil, fmt.Errorf("unsupported resize sizes %v", sizes)
			}
			outH, outW = int(sizes[2]), int(sizes[3])
		}
	}
	// Interpolate works on NHWC H/W axes: transpose to NHWC, interpolate, and keep
	// NHWC output (layout is registered as nhwc, consistent with the conv stream).
	x = graph.TransposeAllDims(x, 0, 2, 3, 1)
	return graph.Interpolate(x, -1, outH, outW, -1).
		Nearest().AlignCorner(false).HalfPixelCenters(false).Done(), nil
}

func productOfInts(dims []int) int {
	p := 1
	for _, d := range dims {
		p *= d
	}
	return p
}

// gatherRuntime: runtime-index Gather. ONNX indexes along any axis; transpose
// that axis to 0, reshape indices to [K,1], call gomlx Gather, then restore axis
// order and shape.
func (b *builder) gatherRuntime(n *onnx.Node, x *graph.Node) (*graph.Node, error) {
	idxNode, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	x = b.toLogical(n.Inputs[0], x)
	idxNode = b.toLogical(n.Inputs[1], idxNode)
	if idxNode.DType() != dtypes.Int64 {
		idxNode = graph.ConvertDType(idxNode, dtypes.Int64)
	}
	ax := int(attrInt(n, "axis", 0))
	if ax < 0 {
		ax += x.Rank()
	}
	rank := x.Rank()
	perm := []int{ax}
	for i := 0; i < rank; i++ {
		if i != ax {
			perm = append(perm, i)
		}
	}
	if ax != 0 {
		x = graph.TransposeAllDims(x, perm...)
	}
	idxDims := idxNode.Shape().Dimensions
	rest := x.Shape().Dimensions[1:]
	flat := graph.Reshape(idxNode, append(append([]int{}, idxDims...), 1)...)
	g := graph.Gather(x, flat)
	// output axes = [index dims..., remaining data axes (perm order)]; restore original axis order
	want := append(append([]int{}, idxDims...), rest...)
	g = graph.Reshape(g, want...)
	if ax != 0 {
		// permutation from each original axis's current position in rest to target order (ascending original axes)
		permutedRest := perm[1:]
		pos := map[int]int{}
		for j, o := range permutedRest {
			pos[o] = j
		}
		perm2 := make([]int, 0, len(want))
		for i := 0; i < len(idxDims); i++ {
			perm2 = append(perm2, i)
		}
		for o := 0; o < rank; o++ {
			if o == ax {
				continue
			}
			perm2 = append(perm2, len(idxDims)+pos[o])
		}
		g = graph.TransposeAllDims(g, perm2...)
	}
	return g, nil
}

// constantOfShape: shape constant -> filled tensor. The value attribute tensor's
// dtype determines output type; int64 outputs are registered in constVals (for
// downstream folding of torch-exported pads/mask chains).
func (b *builder) constantOfShape(n *onnx.Node) (*graph.Node, error) {
	dims, ok := b.constVals[n.Inputs[0]]
	if !ok {
		if t := b.m.Graph.Initializer(n.Inputs[0]); t != nil {
			dims = t.Int64s()
			ok = true
		}
	}
	if !ok {
		return nil, fmt.Errorf("ConstantOfShape shape %s is not a constant", n.Inputs[0])
	}
	shape := make([]int, len(dims))
	for i, d := range dims {
		if d < 0 {
			return nil, fmt.Errorf("ConstantOfShape negative dimension %d", d)
		}
		shape[i] = int(d)
	}
	ne := 1
	for _, d := range shape {
		ne *= d
	}
	a := n.Attr("value")
	if a == nil || a.T == nil {
		// default 0.0 (float)
		f := make([]float32, ne)
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(f, shape...)), nil
	}
	switch a.T.DataType {
	case onnx.Int64:
		v := int64(0)
		if iv := a.T.Int64s(); len(iv) > 0 {
			v = iv[0]
		}
		data := make([]int64, ne)
		for i := range data {
			data[i] = v
		}
		for _, o := range n.Outputs {
			b.constVals[o] = append([]int64{}, data...)
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(data, shape...)), nil
	case onnx.Float:
		v := float32(0)
		if fv := a.T.Floats(); len(fv) > 0 {
			v = fv[0]
		}
		data := make([]float32, ne)
		for i := range data {
			data[i] = v
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(data, shape...)), nil
	case onnx.Bool:
		v := false
		if bv := a.T.Bools(); len(bv) > 0 {
			v = bv[0]
		}
		data := make([]bool, ne)
		for i := range data {
			data[i] = v
		}
		if v && ne == 1 {
			return graph.Const(b.g, []bool{true}), nil
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(data, shape...)), nil
	default:
		return nil, fmt.Errorf("ConstantOfShape value dtype %d unsupported", a.T.DataType)
	}
}

// padOp: ONNX Pad (opset 13 has pads/constant_value as inputs; opset 2/3 has
// pads as an attribute). Only constant mode is supported. Concats zero/value
// blocks before and after each axis; all-zero pads short-circuit to the input
// (common when torch exports specialize dynamic pad(h%2) to a constant).
func (b *builder) padOp(n *onnx.Node) (*graph.Node, error) {
	mode := "constant"
	if a := n.Attr("mode"); a != nil {
		mode = a.S
	}
	if mode != "constant" {
		return nil, fmt.Errorf("Pad mode %s unsupported", mode)
	}
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	// pads: input 1 (constant chain) or legacy opset attribute
	var pads []int64
	if len(n.Inputs) >= 2 && n.Inputs[1] != "" {
		if cv, ok := b.constVals[n.Inputs[1]]; ok {
			pads = cv
		} else if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
			pads = t.Int64s()
		} else if f, ok := b.constF[n.Inputs[1]]; ok {
			for _, v := range f {
				pads = append(pads, int64(v))
			}
		}
	}
	if pads == nil {
		pads = attrInts(n, "pads")
	}
	if pads == nil {
		return nil, fmt.Errorf("Pad missing pads")
	}
	rank := x.Rank()
	if len(pads) > 2*rank {
		return nil, fmt.Errorf("Pad pads length %d > 2×rank(%d)", len(pads), rank)
	}
	// torch-exported dynamic pad chains may produce short pads (ort tolerates by zero-padding); trailing entries are all 0
	for len(pads) < 2*rank {
		pads = append(pads, 0)
	}
	// constant_value: constant input 2
	var fill float64
	if len(n.Inputs) >= 3 && n.Inputs[2] != "" {
		if v, _, ok := b.constScalar(n.Inputs[2]); ok {
			fill = v
		}
	}
	zero := true
	for _, p := range pads {
		if p != 0 {
			zero = false
			break
		}
	}
	if os.Getenv("OWL_PAD_DEBUG") != "" {
		fmt.Printf("[pad] %s pads=%v fill=%v zero=%v rank=%d dims=%v layout=%s\n", n.Name, pads, fill, zero, rank, x.Shape().Dimensions, b.layoutOf(n.Inputs[0], x))
	}
	if zero && fill == 0 {
		return x, nil
	}
	// In-place pad: physical layout unchanged (NHWC inputs map logical NCHW axes
	// to physical axes); output layout matches input (inferLayout treats Pad as
	// inheriting).
	if x.Rank() == 4 && b.layoutOf(n.Inputs[0], x) == "nhwc" {
		phys := make([]int64, 2*rank)
		for a := 0; a < rank; a++ {
			pa := map[int]int{0: 0, 1: 3, 2: 1, 3: 2}[a]
			phys[pa] = pads[a]
			phys[rank+pa] = pads[rank+a]
		}
		pads = phys
	}
	var g *graph.Node = x
	for ax := 0; ax < rank; ax++ {
		begin, end := pads[ax], pads[rank+ax]
		if begin < 0 || end < 0 {
			return nil, fmt.Errorf("Pad negative pads unsupported (axis %d: %d,%d)", ax, begin, end)
		}
		if begin == 0 && end == 0 {
			continue
		}
		d := g.Shape().Dimensions[ax]
		parts := make([]*graph.Node, 0, 3)
		// Fill block dtype follows the data (constant_value is often an int64 scalar
		// while data is float); rank and shape align (dims other than the padded axis
		// come from g)
		dataIsFloat := g.DType() == dtypes.Float32
		mkFill := func(n2 int) *graph.Node {
			fdims := append([]int(nil), g.Shape().Dimensions...)
			fdims[ax] = n2
			n := 1
			for _, d := range fdims {
				n *= d
			}
			if dataIsFloat {
				data := make([]float32, n)
				for i := range data {
					data[i] = float32(fill)
				}
				return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(data, fdims...))
			}
			data := make([]int64, n)
			for i := range data {
				data[i] = int64(fill)
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(data, fdims...))
		}
		if begin > 0 {
			parts = append(parts, mkFill(int(begin)))
		}
		specs := make([]graph.SliceAxisSpec, rank)
		for k := range specs {
			specs[k] = graph.AxisRangeToEnd(0)
		}
		specs[ax] = graph.AxisRange(0, d)
		parts = append(parts, graph.Slice(g, specs...))
		if end > 0 {
			parts = append(parts, mkFill(int(end)))
		}
		if len(parts) == 1 {
			continue
		}
		g = graph.Concatenate(parts, ax)
	}
	return g, nil
}

// sliceClampStart normalizes a Slice start: the large negative sentinel
// (torch-export "from head") becomes 0; other negatives add length; clamped to
// [0, sz].
func sliceClampStart(v, sz int) int {
	if v < -(1 << 62) {
		return 0
	}
	if v < 0 {
		v += sz
	}
	if v < 0 {
		v = 0
	}
	if v > sz {
		v = sz
	}
	return v
}

// sliceClampEnd normalizes a Slice end: the large negative sentinel
// (torch-export "to tail", -INT64_MAX form) becomes sz; other negatives add
// length; clamped to [0, sz].
func sliceClampEnd(v, sz int) int {
	if v < -(1 << 62) {
		return sz
	}
	if v < 0 {
		v += sz
	}
	if v < 0 {
		v = 0
	}
	if v > sz {
		v = sz
	}
	return v
}

// sliceRange is a 1D slice range (with step; end = -1 means reverse iteration down to 0 inclusive).
type sliceRange struct{ start, end, step int }

// constSliceValues extracts a sub-block of an int64 constant by per-axis ranges (row-major, supports negative steps).
func constSliceValues(cv []int64, dims []int, ranges []sliceRange) []int64 {
	if len(cv) == 0 {
		return nil
	}
	var out []int64
	var walk func(dim int, offset int)
	walk = func(dim int, offset int) {
		if dim == len(dims) {
			out = append(out, cv[offset])
			return
		}
		s := 1
		for _, d := range dims[dim+1:] {
			s *= d
		}
		r := ranges[dim]
		for i := r.start; i != r.end; i += r.step {
			walk(dim+1, offset+i*s)
		}
	}
	walk(0, 0)
	return out
}
