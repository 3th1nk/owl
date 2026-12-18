package build

// Layout-model (PP-DocLayoutV2) operators: logical attention/decoding ops and
// the indexing family. All are logical-domain ops (GridSample's 4D inputs go
// through toLogical); multi-output ops (TopK/Split) register extra outputs in
// b.vals and node() returns the first output.

import (
	"fmt"
	"math"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/compute/shapes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
)

// Constant folding (static evaluation at graph-build time).

// foldInts evaluates an integer tensor (flat values + shape) from a constant
// chain. Supports initializers (Int64/Int32/Float), constVals (Shape domain),
// and pure-constant subgraphs of Identity/Cast/Reshape/Unsqueeze/Squeeze/Concat/
// Gather/Slice/Add/Sub/Mul/Div/Range. Used at graph-build time for TopK's k,
// Expand/Tile target shapes, and Range/scalars. Depth cap guards against cycles.
func (b *builder) foldInts(name string, depth int) ([]int64, []int, bool) {
	if depth > 32 {
		return nil, nil, false
	}
	if cv, ok := b.constVals[name]; ok {
		return append([]int64{}, cv...), []int{len(cv)}, true
	}
	if t := b.m.Graph.Initializer(name); t != nil {
		switch t.DataType {
		case onnx.Int64:
			return append([]int64{}, t.Int64s()...), dimsOfT(t), true
		case onnx.Int32:
			v := t.Int32s()
			out := make([]int64, len(v))
			for i, x := range v {
				out[i] = int64(x)
			}
			return out, dimsOfT(t), true
		case onnx.Float:
			f := t.Floats()
			out := make([]int64, len(f))
			for i, x := range f {
				if x != float32(int64(x)) {
					return nil, nil, false
				}
				out[i] = int64(x)
			}
			return out, dimsOfT(t), true
		}
		return nil, nil, false
	}
	n, ok := b.byOut[name]
	if !ok {
		return nil, nil, false
	}
	switch n.OpType {
	case "Identity", "Cast":
		return b.foldInts(n.Inputs[0], depth+1)
	case "Reshape":
		v, _, ok := b.foldInts(n.Inputs[0], depth+1)
		if !ok {
			return nil, nil, false
		}
		tgt, _, ok := b.foldInts(n.Inputs[1], depth+1)
		if !ok {
			return nil, nil, false
		}
		shp, ok := resolveShape(tgt, len(v))
		if !ok {
			return nil, nil, false
		}
		return v, shp, true
	case "Unsqueeze":
		v, _, ok := b.foldInts(n.Inputs[0], depth+1)
		if !ok {
			return nil, nil, false
		}
		axes, ok := b.foldAxes(n)
		if !ok {
			return nil, nil, false
		}
		return v, unsqueezeShape([]int{len(v)}, axes), true
	case "Squeeze":
		// Folded values are always 1D vectors; nothing to squeeze
		return b.foldInts(n.Inputs[0], depth+1)
	case "Concat":
		ax := int(attrInt(n, "axis", 0))
		if ax != 0 {
			return nil, nil, false // folded chain is always 1D; only axis=0 is supported
		}
		var out []int64
		for _, in := range n.Inputs {
			v, _, ok := b.foldInts(in, depth+1)
			if !ok {
				return nil, nil, false
			}
			out = append(out, v...)
		}
		return out, []int{len(out)}, true
	case "Gather":
		data, _, ok := b.foldInts(n.Inputs[0], depth+1)
		if !ok || len(data) == 0 {
			return nil, nil, false
		}
		idx, _, ok := b.foldInts(n.Inputs[1], depth+1)
		if !ok {
			return nil, nil, false
		}
		out := make([]int64, 0, len(idx))
		for _, i := range idx {
			if i < 0 {
				i += int64(len(data))
			}
			if i < 0 || i >= int64(len(data)) {
				return nil, nil, false
			}
			out = append(out, data[i])
		}
		return out, []int{len(out)}, true
	case "Slice":
		data, _, ok := b.foldInts(n.Inputs[0], depth+1)
		if !ok || len(data) != 1 {
			return nil, nil, false // folded chains are supported only as 1D single-element values
		}
		starts, _, ok := b.foldInts(n.Inputs[1], depth+1)
		ends, _, ok2 := b.foldInts(n.Inputs[2], depth+1)
		if !ok || !ok2 || len(starts) != 1 || len(ends) != 1 {
			return nil, nil, false
		}
		s, e := starts[0], ends[0]
		if s < 0 {
			s += int64(len(data))
		}
		if e < 0 {
			e += int64(len(data))
		}
		if s < 0 || e > int64(len(data)) || s > e {
			return nil, nil, false
		}
		return append([]int64{}, data[s:e]...), []int{int(e - s)}, true
	case "Add", "Sub", "Mul", "Div":
		a, _, ok := b.foldInts(n.Inputs[0], depth+1)
		if !ok {
			return nil, nil, false
		}
		bv, _, ok := b.foldInts(n.Inputs[1], depth+1)
		if !ok || len(a) != len(bv) {
			return nil, nil, false
		}
		out := make([]int64, len(a))
		for i := range a {
			switch n.OpType {
			case "Add":
				out[i] = a[i] + bv[i]
			case "Sub":
				out[i] = a[i] - bv[i]
			case "Mul":
				out[i] = a[i] * bv[i]
			case "Div":
				if bv[i] == 0 {
					return nil, nil, false
				}
				out[i] = a[i] / bv[i]
			}
		}
		return out, []int{len(out)}, true
	case "Range":
		starts, _, ok1 := b.foldInts(n.Inputs[0], depth+1)
		limit, _, ok2 := b.foldInts(n.Inputs[1], depth+1)
		delta, _, ok3 := b.foldInts(n.Inputs[2], depth+1)
		if !ok1 || !ok2 || !ok3 || len(starts) != 1 || len(limit) != 1 || len(delta) != 1 || delta[0] == 0 {
			return nil, nil, false
		}
		var out []int64
		for v := starts[0]; (delta[0] > 0 && v < limit[0]) || (delta[0] < 0 && v > limit[0]); v += delta[0] {
			out = append(out, v)
		}
		return out, []int{len(out)}, true
	}
	return nil, nil, false
}

// foldScalar folds a single-element constant.
func (b *builder) foldScalar(name string) (int64, bool) {
	v, _, ok := b.foldInts(name, 0)
	if !ok || len(v) != 1 {
		return 0, false
	}
	return v[0], true
}

// foldAxes returns Squeeze/Unsqueeze axes (input in opset 13+, attribute before).
func (b *builder) foldAxes(n *onnx.Node) ([]int, bool) {
	var axes []int64
	if len(n.Inputs) >= 2 && n.Inputs[1] != "" {
		if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil {
			axes = t.Int64s()
		} else if v, _, ok := b.foldInts(n.Inputs[1], 1); ok {
			axes = v
		}
	} else {
		axes = attrInts(n, "axes")
	}
	if axes == nil {
		return nil, false
	}
	return asInts(axes), true
}

func resolveShape(tgt []int64, n int) ([]int, bool) {
	out := make([]int, len(tgt))
	unk := -1
	total := 1
	for i, d := range tgt {
		if d == -1 {
			if unk >= 0 {
				return nil, false
			}
			unk = i
			out[i] = 1
			continue
		}
		if d <= 0 {
			return nil, false
		}
		out[i] = int(d)
		total *= int(d)
	}
	if unk >= 0 {
		if total == 0 || n%total != 0 {
			return nil, false
		}
		out[unk] = n / total
		return out, true
	}
	return out, total == n
}

func unsqueezeShape(in []int, axes []int) []int {
	r := len(in) + len(axes)
	used := map[int]bool{}
	for _, a := range axes {
		if a < 0 {
			a += r
		}
		used[a] = true
	}
	out := make([]int, 0, r)
	j := 0
	for i := 0; i < r; i++ {
		if used[i] {
			out = append(out, 1)
		} else {
			out = append(out, in[j])
			j++
		}
	}
	return out
}

func dimsOfT(t *onnx.Tensor) []int {
	out := make([]int, len(t.Dims))
	for i, d := range t.Dims {
		out[i] = int(d)
	}
	if len(out) == 0 {
		out = []int{1}
	}
	return out
}

// Element-wise / reduction / shape ops.

// layerNorm computes y = (x - mean)/sqrt(var + eps) * scale + bias, normalized along axis (logical domain).
func (b *builder) layerNorm(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	axis := int(attrInt(n, "axis", -1))
	if axis < 0 {
		axis += x.Rank()
	}
	eps := float64(attrFloat(n, "epsilon", 1e-5))
	scale, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	bias, err := b.input(n, 2)
	if err != nil {
		return nil, err
	}
	mean := graph.ReduceAndKeep(x, graph.ReduceMean, axis)
	c := graph.Sub(x, mean)
	v := graph.ReduceAndKeep(graph.Mul(c, c), graph.ReduceMean, axis)
	inv := graph.Div(f32x(b.g, 1), graph.Sqrt(graph.Add(v, f32x(b.g, float32(eps)))))
	y := graph.Mul(c, inv)
	sc := b.broadcastAtAxis(scale, x.Shape().Dimensions, axis)
	bi := b.broadcastAtAxis(bias, x.Shape().Dimensions, axis)
	return graph.Add(graph.Mul(y, sc), bi), nil
}

// broadcastAtAxis broadcasts v to target, with v's axes occupying
// [axis, axis+rank); other new axes are broadcast.
func (b *builder) broadcastAtAxis(v *graph.Node, target []int, axis int) *graph.Node {
	if v.Rank() == len(target) && sameDims(v.Shape().Dimensions, target) {
		return v
	}
	excl := make([]int, 0, len(target)-v.Rank())
	for i := 0; i < len(target); i++ {
		if i < axis || i >= axis+v.Rank() {
			excl = append(excl, i)
		}
	}
	return graph.ExpandAndBroadcast(v, target, excl)
}

// expandOp uses a target shape from a constant chain; right-aligned broadcast.
func (b *builder) expandOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	tgt, _, ok := b.foldInts(n.Inputs[1], 0)
	if !ok {
		return nil, fmt.Errorf("Expand target shape is not a constant chain")
	}
	dims := make([]int, len(tgt))
	for i, d := range tgt {
		if d < 0 {
			return nil, fmt.Errorf("Expand target shape has negative dim %d", d)
		}
		dims[i] = int(d)
	}
	xd := append([]int(nil), x.Shape().Dimensions...)
	if len(xd) > len(dims) {
		return nil, fmt.Errorf("Expand input rank %d > target rank %d", len(xd), len(dims))
	}
	for len(xd) < len(dims) {
		xd = append([]int{1}, xd...)
	}
	for i := range dims {
		if xd[i] != dims[i] && xd[i] != 1 {
			return nil, fmt.Errorf("Expand shape incompatible: input %v target %v", xd, dims)
		}
	}
	r := x
	if !sameDims(x.Shape().Dimensions, xd) {
		r = graph.Reshape(x, xd...)
	}
	if sameDims(r.Shape().Dimensions, dims) {
		return r, nil
	}
	return graph.BroadcastToDims(r, dims...), nil
}

// tileOp repeats along each axis (repeats comes from a constant chain).
func (b *builder) tileOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	rep, _, ok := b.foldInts(n.Inputs[1], 0)
	if !ok || len(rep) != x.Rank() {
		return nil, fmt.Errorf("Tile repeats not a constant chain or rank mismatch")
	}
	for axis, r := range rep {
		if r <= 1 {
			continue
		}
		ops := make([]*graph.Node, r)
		for i := range ops {
			ops[i] = x
		}
		x = graph.Concatenate(ops, axis)
	}
	return x, nil
}

// rangeOp builds a constant tensor directly; start/limit/delta must all be build-time constants.
func (b *builder) rangeOp(n *onnx.Node) (*graph.Node, error) {
	isFloat := b.foldIsFloat(n.Inputs[0]) || b.foldIsFloat(n.Inputs[1]) || b.foldIsFloat(n.Inputs[2])
	if vi, ok := b.viByName[n.Outputs[0]]; ok && len(vi.Shape) > 0 {
		// declared dtype takes precedence
		isFloat = vi.ElemType == onnx.Float
	}
	s, _, ok1 := b.foldInts(n.Inputs[0], 0)
	l, _, ok2 := b.foldInts(n.Inputs[1], 0)
	d, _, ok3 := b.foldInts(n.Inputs[2], 0)
	if !ok1 || !ok2 || !ok3 {
		return nil, fmt.Errorf("Range input is not a constant chain")
	}
	if len(s) != 1 || len(l) != 1 || len(d) != 1 || d[0] == 0 {
		return nil, fmt.Errorf("Range input not scalar or delta=0")
	}
	var vals []int64
	for v := s[0]; (d[0] > 0 && v < l[0]) || (d[0] < 0 && v > l[0]); v += d[0] {
		vals = append(vals, v)
	}
	if vals == nil {
		vals = []int64{}
	}
	if isFloat {
		f := make([]float32, len(vals))
		for i, v := range vals {
			f[i] = float32(v)
		}
		return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(f, len(f))), nil
	}
	return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(vals, len(vals))), nil
}

// foldIsFloat reports whether a constant chain's element type is float (direct lookup for initializer/Cast).
func (b *builder) foldIsFloat(name string) bool {
	if t := b.m.Graph.Initializer(name); t != nil {
		return t.DataType == onnx.Float
	}
	if n, ok := b.byOut[name]; ok {
		if n.OpType == "Cast" {
			return attrInt(n, "to", 0) == int64(onnx.Float)
		}
		return b.foldIsFloat(n.Inputs[0])
	}
	return false
}

// clipOp implements the opset 13 three-input form; min/max are optional
// (default +/-Inf). Attribute strings use the existing attrStr (ops_conv.go).
func (b *builder) clipOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	lo := b.clipBound(n, 1, float32(math.Inf(-1)), x)
	hi := b.clipBound(n, 2, float32(math.Inf(1)), x)
	return graph.Clamp(lo, x, hi), nil
}

// clipBound returns input i (an initializer scalar or runtime node) broadcast to x.
func (b *builder) clipBound(n *onnx.Node, i int, def float32, x *graph.Node) *graph.Node {
	if i >= len(n.Inputs) || n.Inputs[i] == "" {
		return f32x(b.g, def)
	}
	if t := b.m.Graph.Initializer(n.Inputs[i]); t != nil {
		if f := t.Floats(); len(f) > 0 {
			return f32x(b.g, f[0])
		}
	}
	v, err := b.input(n, i)
	if err != nil {
		return f32x(b.g, def)
	}
	if v.Rank() == 0 || (v.Rank() == 1 && v.Shape().Dimensions[0] == 1) {
		return b.broadcastScalarAxis(v, x)
	}
	return v
}

// cumSum computes a prefix sum along the last axis via a triangular matrix on
// the float path (exact for values < 2^24); exclusive/reverse are unsupported
// (both 0 in V2).
func (b *builder) cumSum(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	if attrInt(n, "exclusive", 0) != 0 || attrInt(n, "reverse", 0) != 0 {
		return nil, fmt.Errorf("CumSum exclusive/reverse unsupported")
	}
	axis := int(attrInt(n, "axis", -1))
	if axis < 0 {
		axis += x.Rank()
	}
	if x.Rank() != 2 {
		return nil, fmt.Errorf("CumSum only supports rank2")
	}
	if axis == 0 {
		x = graph.TransposeAllDims(x, 1, 0)
	}
	d := x.Shape().Dimensions[1]
	// MatMul contracts X axis 1 with L axis 0: C[b,i] = sum_j X[b,j]*L[j,i];
	// L[j,i] = 1 when j <= i (upper triangular storage) gives the prefix sum
	mask := make([]float32, d*d)
	for i := 0; i < d; i++ {
		for j := 0; j <= i; j++ {
			mask[j*d+i] = 1
		}
	}
	l := graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(mask, d, d))
	xf := graph.ConvertDType(x, dtypes.Float32)
	out := graph.MatMul(xf, l)
	out = graph.ConvertDType(out, x.DType())
	if axis == 0 {
		out = graph.TransposeAllDims(out, 1, 0)
	}
	return out, nil
}

// modOp implements fmod=0 (sign follows the divisor). Integer inputs round-trip through float32 (exact for values < 2^24).
func (b *builder) modOp(n *onnx.Node) (*graph.Node, error) {
	if attrInt(n, "fmod", 0) != 0 {
		return nil, fmt.Errorf("Mod fmod=1 unsupported")
	}
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	y, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	orig := x.DType()
	fx := graph.ConvertDType(x, dtypes.Float32)
	fy := graph.ConvertDType(y, dtypes.Float32)
	q := graph.Floor(graph.Div(fx, fy))
	r := graph.Sub(fx, graph.Mul(q, fy))
	return graph.ConvertDType(r, orig), nil
}

// argMaxOp follows ONNX semantics (keepdims; select_last_index=0).
func (b *builder) argMaxOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	if attrInt(n, "select_last_index", 0) != 0 {
		return nil, fmt.Errorf("ArgMax select_last_index=1 unsupported")
	}
	x = b.toLogical(n.Inputs[0], x)
	axis := int(attrInt(n, "axis", -1))
	if axis < 0 {
		axis += x.Rank()
	}
	out := graph.ArgMax(x, axis, dtypes.Int64)
	if attrInt(n, "keepdims", 0) != 0 {
		out = graph.ExpandAndBroadcast(out, replacedDim(x.Shape().Dimensions, axis, 1), []int{axis})
	}
	return out, nil
}

func replacedDim(dims []int, axis, v int) []int {
	out := append([]int(nil), dims...)
	out[axis] = v
	return out
}

// reduceOp implements ReduceMax/ReduceSum (axes as input or attribute; keepdims semantics same as ReduceMean).
func (b *builder) reduceOp(n *onnx.Node, fn func(*graph.Node, ...int) *graph.Node) (*graph.Node, error) {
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
	x = b.toLogical(n.Inputs[0], x)
	mapped := asInts(axes)
	if attrInt(n, "keepdims", 0) != 0 {
		out := graph.ReduceAndKeep(x, fn, mapped...)
		if out.Rank() == 4 && b.layoutOf(n.Inputs[0], x) == "nhwc" {
			out = graph.TransposeAllDims(out, 0, 2, 3, 1)
		}
		return out, nil
	}
	return fn(x, mapped...), nil
}

// splitOp is multi-output: sizes come from an input constant chain or equal
// split (len(outputs)). Extra outputs are registered in b.vals; returns the first output.
func (b *builder) splitOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	x = b.toLogical(n.Inputs[0], x)
	axis := int(attrInt(n, "axis", 0))
	if axis < 0 {
		axis += x.Rank()
	}
	dim := x.Shape().Dimensions[axis]
	k := len(n.Outputs)
	var sizes []int
	if len(n.Inputs) >= 2 && n.Inputs[1] != "" {
		if v, _, ok := b.foldInts(n.Inputs[1], 0); ok && len(v) > 0 {
			for _, s := range v {
				sizes = append(sizes, int(s))
			}
		} else if num := attrInt(n, "num", 0); num > 0 {
			for i := 0; i < int(num); i++ {
				sizes = append(sizes, dim/int(num))
			}
		}
	}
	if sizes == nil {
		if dim%k != 0 {
			return nil, fmt.Errorf("Split even split failed: dim %d %% %d", dim, k)
		}
		for i := 0; i < k; i++ {
			sizes = append(sizes, dim/k)
		}
	}
	off := 0
	first := (*graph.Node)(nil)
	for i, s := range sizes {
		specs := make([]graph.SliceAxisSpec, x.Rank())
		for ax := 0; ax < x.Rank(); ax++ {
			if ax == axis {
				specs[ax] = graph.AxisRange(off, off+s)
			} else {
				specs[ax] = graph.AxisRange(0, x.Shape().Dimensions[ax])
			}
		}
		out := graph.Slice(x, specs...)
		if i == 0 {
			first = out
		}
		b.vals[n.Outputs[i]] = out
		off += s
	}
	return first, nil
}

// topKOp takes k from a constant chain (static at graph-build time). indices
// are cast to int64 (ONNX semantics). largest=0 uses BottomK. The extra output
// (indices) is registered in b.vals.
func (b *builder) topKOp(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	k, ok := b.foldScalar(n.Inputs[1])
	if !ok {
		if k = attrInt(n, "k", -1); k < 0 {
			return nil, fmt.Errorf("TopK k is not a constant chain")
		}
	}
	x = b.toLogical(n.Inputs[0], x)
	axis := int(attrInt(n, "axis", -1))
	if axis < 0 {
		axis += x.Rank()
	}
	var values, indices *graph.Node
	if attrInt(n, "largest", 1) != 0 {
		values, indices = graph.TopK(x, int(k), axis)
	} else {
		values, indices = graph.BottomK(x, int(k), axis)
	}
	indices = graph.ConvertDType(indices, dtypes.Int64)
	b.vals[n.Outputs[0]] = values
	if len(n.Outputs) > 1 {
		b.vals[n.Outputs[1]] = indices
	}
	return values, nil
}

// Indexing family.

// gatherND: batch_dims=0; indices' last dim (depth) indexes all data axes.
// Lowered to a flat Gather: flat = sum idx[...,d]*stride_d.
func (b *builder) gatherND(n *onnx.Node) (*graph.Node, error) {
	if attrInt(n, "batch_dims", 0) != 0 {
		return nil, fmt.Errorf("GatherND batch_dims>0 unsupported")
	}
	data, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	indices, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	data = b.toLogical(n.Inputs[0], data)
	indices = b.toLogical(n.Inputs[1], indices)
	depth := int(indices.Shape().Dimensions[indices.Rank()-1])
	if depth > data.Rank() {
		return nil, fmt.Errorf("GatherND depth %d > data rank %d", depth, data.Rank())
	}
	// gomlx Gather matches ONNX GatherND (batch_dims=0): the last index dim
	// selects the first depth axes; output = index prefix dims + remaining data axes
	idx := graph.ConvertDType(indices, dtypes.Int64)
	return graph.Gather(data, idx), nil
}

// gatherElements indexes element-wise along axis. flat = sum_{d!=axis}
// coord_d*stride_d + indices*stride_axis; flat Gather then restore indices shape.
func (b *builder) gatherElements(n *onnx.Node) (*graph.Node, error) {
	data, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	indices, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	data = b.toLogical(n.Inputs[0], data)
	indices = b.toLogical(n.Inputs[1], indices)
	if !sameDims(data.Shape().Dimensions, indices.Shape().Dimensions) {
		return nil, fmt.Errorf("GatherElements data/indices shape mismatch: %v vs %v",
			data.Shape().Dimensions, indices.Shape().Dimensions)
	}
	axis := int(attrInt(n, "axis", 0))
	if axis < 0 {
		axis += data.Rank()
	}
	dims := data.Shape().Dimensions
	sh := shapes.Make(dtypes.Int64, dims...)
	stride := 1
	strides := make([]int, len(dims))
	for d := len(dims) - 1; d >= 0; d-- {
		strides[d] = stride
		stride *= dims[d]
	}
	var flat *graph.Node
	for d := 0; d < len(dims); d++ {
		var term *graph.Node
		if d == axis {
			term = graph.ConvertDType(indices, dtypes.Int64)
		} else {
			term = graph.ConvertDType(graph.Iota(b.g, sh, d), dtypes.Int64)
		}
		term = graph.Mul(term, graph.Const(b.g, int64(strides[d])))
		if flat == nil {
			flat = term
		} else {
			flat = graph.Add(flat, term)
		}
	}
	g := graph.Gather(graph.Reshape(data, productOf(dims)),
		graph.Reshape(flat, productOf(indices.Shape().Dimensions), 1))
	return graph.Reshape(g, indices.Shape().Dimensions...), nil
}

// scatterND: reduction=none (unique positions). gomlx ScatterUpdate index convention matches.
func (b *builder) scatterND(n *onnx.Node) (*graph.Node, error) {
	data, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	indices, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	updates, err := b.input(n, 2)
	if err != nil {
		return nil, err
	}
	data = b.toLogical(n.Inputs[0], data)
	indices = b.toLogical(n.Inputs[1], indices)
	updates = b.toLogical(n.Inputs[2], updates)
	if updates.DType() != data.DType() {
		updates = graph.ConvertDType(updates, data.DType())
	}
	return graph.ScatterUpdate(data, indices, updates, false, true), nil
}

// scatterElements scatters element-wise along axis. For rank 2, transpose the
// axis to 0 and use (row,col) index pairs; reduction is unsupported.
func (b *builder) scatterElements(n *onnx.Node) (*graph.Node, error) {
	data, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	indices, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	updates, err := b.input(n, 2)
	if err != nil {
		return nil, err
	}
	data = b.toLogical(n.Inputs[0], data)
	indices = b.toLogical(n.Inputs[1], indices)
	updates = b.toLogical(n.Inputs[2], updates)
	axis := int(attrInt(n, "axis", 0))
	if attrInt(n, "reduction", 0) != 0 {
		return nil, fmt.Errorf("ScatterElements reduction unsupported")
	}
	dims := data.Shape().Dimensions
	if axis < 0 {
		axis += len(dims)
	}
	if len(dims) != 2 || axis > 1 {
		return nil, fmt.Errorf("ScatterElements only supports rank2 axis<=1")
	}
	if axis == 1 {
		data = graph.TransposeAllDims(data, 1, 0)
		indices = graph.TransposeAllDims(indices, 1, 0)
		updates = graph.TransposeAllDims(updates, 1, 0)
	}
	// (row,col) index pairs [K,B,2]: p0=indices, p1=column Iota
	sh := shapes.Make(dtypes.Int64, indices.Shape().Dimensions...)
	p0 := graph.ConvertDType(indices, dtypes.Int64)
	p1 := graph.ConvertDType(graph.Iota(b.g, sh, 1), dtypes.Int64)
	pd := append(append([]int{}, indices.Shape().Dimensions...), 1)
	na := []int{indices.Rank()} // new last axis for the index-pair component
	pairs := graph.Concatenate([]*graph.Node{
		graph.ExpandAndBroadcast(p0, pd, na),
		graph.ExpandAndBroadcast(p1, pd, na),
	}, indices.Rank())
	if updates.DType() != data.DType() {
		updates = graph.ConvertDType(updates, data.DType())
	}
	out := graph.ScatterUpdate(data, pairs, updates, false, true)
	if axis == 1 {
		out = graph.TransposeAllDims(out, 1, 0)
	}
	return out, nil
}

// gridSample: bilinear / zeros padding / align_corners=0 (the only V2 form).
// Lowered to a flat Gather: four-corner interpolation with zero weight out of bounds.
func (b *builder) gridSample(n *onnx.Node) (*graph.Node, error) {
	if attrStr(n, "mode") != "bilinear" || attrStr(n, "padding_mode") != "zeros" || attrInt(n, "align_corners", -1) != 0 {
		return nil, fmt.Errorf("GridSample only supports bilinear/zeros/align_corners=0")
	}
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	grid, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	x = b.toLogical(n.Inputs[0], x)
	grid = b.toLogical(n.Inputs[1], grid)
	if x.Rank() != 4 || grid.Rank() != 4 {
		return nil, fmt.Errorf("GridSample input rank mismatch: %d/%d", x.Rank(), grid.Rank())
	}
	nb := x.Shape().Dimensions[0]
	c := x.Shape().Dimensions[1]
	h := x.Shape().Dimensions[2]
	w := x.Shape().Dimensions[3]
	h2 := grid.Shape().Dimensions[1]
	w2 := grid.Shape().Dimensions[2]
	// gx/gy are [N,H2,W2]; unnormalize: (g+1)*D/2 - 0.5
	specs := func(lo, hi int) []graph.SliceAxisSpec {
		return []graph.SliceAxisSpec{
			graph.AxisRange(0, nb), graph.AxisRange(0, h2), graph.AxisRange(0, w2), graph.AxisRange(lo, hi),
		}
	}
	gx := graph.Squeeze(graph.Slice(grid, specs(0, 1)...), 3)
	gy := graph.Squeeze(graph.Slice(grid, specs(1, 2)...), 3)
	sx := graph.Sub(graph.Mul(graph.Add(gx, f32x(b.g, 1)), f32x(b.g, float32(w)/2)), f32x(b.g, 0.5))
	sy := graph.Sub(graph.Mul(graph.Add(gy, f32x(b.g, 1)), f32x(b.g, float32(h)/2)), f32x(b.g, 0.5))
	// clamped corner indices (for Gather) and validity masks
	fx0 := graph.Floor(sx)
	fy0 := graph.Floor(sy)
	cx := graph.Sub(sx, fx0)
	cy := graph.Sub(sy, fy0)
	fx1 := graph.Add(fx0, f32x(b.g, 1))
	fy1 := graph.Add(fy0, f32x(b.g, 1))
	ix0 := graph.Clamp(fx0, f32x(b.g, 0), f32x(b.g, float32(w-1)))
	ix1 := graph.Clamp(fx1, f32x(b.g, 0), f32x(b.g, float32(w-1)))
	iy0 := graph.Clamp(fy0, f32x(b.g, 0), f32x(b.g, float32(h-1)))
	iy1 := graph.Clamp(fy1, f32x(b.g, 0), f32x(b.g, float32(h-1)))
	bound := func(v *graph.Node, lo, hi float32) *graph.Node {
		return graph.LogicalAnd(graph.GreaterOrEqual(v, f32x(b.g, lo)), graph.LessOrEqual(v, f32x(b.g, hi)))
	}
	wx0 := graph.Mul(graph.Sub(f32x(b.g, 1), cx), b.maskToF32(bound(fx0, 0, float32(w-1))))
	wx1 := graph.Mul(cx, b.maskToF32(bound(fx1, 0, float32(w-1))))
	wy0 := graph.Mul(graph.Sub(f32x(b.g, 1), cy), b.maskToF32(bound(fy0, 0, float32(h-1))))
	wy1 := graph.Mul(cy, b.maskToF32(bound(fy1, 0, float32(h-1))))
	// flatten index: idx(n,c,iy,ix) = ((n*C + c)*H + iy)*W + ix, shape [N,C,H2,W2]
	full := []int{nb, c, h2, w2}
	sh64 := shapes.Make(dtypes.Int64, full...)
	iotaN := graph.Iota(b.g, sh64, 0)
	iotaC := graph.Iota(b.g, sh64, 1)
	base := graph.Add(
		graph.Mul(iotaN, graph.Const(b.g, int64(c*h*w))),
		graph.Mul(iotaC, graph.Const(b.g, int64(h*w))),
	)
	toFullI64 := func(v *graph.Node) *graph.Node {
		bc := graph.ExpandAndBroadcast(v, full, []int{1}) // v is [N,H2,W2]; add C axis
		return graph.ConvertDType(bc, dtypes.Int64)
	}
	wFull := func(v *graph.Node) *graph.Node {
		return graph.ExpandAndBroadcast(v, full, []int{1})
	}
	flatX := graph.Reshape(x, nb*c*h*w)
	sample := func(iy, ix *graph.Node) *graph.Node {
		idx := graph.Add(graph.Add(base, graph.Mul(toFullI64(iy), graph.Const(b.g, int64(w)))), toFullI64(ix))
		// Gather index-vector convention: last dim 1 (element-wise flat indices)
		idx5 := graph.Reshape(idx, nb, c, h2, w2, 1)
		return graph.Gather(flatX, idx5)
	}
	out := graph.Add(
		graph.Add(
			graph.Mul(sample(iy0, ix0), wFull(graph.Mul(wy0, wx0))),
			graph.Mul(sample(iy0, ix1), wFull(graph.Mul(wy0, wx1))),
		),
		graph.Add(
			graph.Mul(sample(iy1, ix0), wFull(graph.Mul(wy1, wx0))),
			graph.Mul(sample(iy1, ix1), wFull(graph.Mul(wy1, wx1))),
		),
	)
	return out, nil
}

// maskToF32 converts a bool mask to 0/1 float32.
func (b *builder) maskToF32(m *graph.Node) *graph.Node {
	return graph.ConvertDType(m, dtypes.Float32)
}

// whereOp right-aligns the three operands and broadcasts them to their union shape.
func (b *builder) whereOp(n *onnx.Node) (*graph.Node, error) {
	cond, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	a, err := b.input(n, 1)
	if err != nil {
		return nil, err
	}
	bv, err := b.input(n, 2)
	if err != nil {
		return nil, err
	}
	r := b.broadcastWhere(cond, a, bv)
	return graph.Where(r[0], r[1], r[2]), nil
}

// broadcastWhere does right-aligned broadcast to the union shape (logical domain, no layout ambiguity).
func (b *builder) broadcastWhere(ops ...*graph.Node) []*graph.Node {
	rank := 0
	for _, v := range ops {
		if v.Rank() > rank {
			rank = v.Rank()
		}
	}
	union := make([]int, rank)
	for i := range union {
		union[i] = 1
	}
	for _, v := range ops {
		d := v.Shape().Dimensions
		for i := 0; i < len(d); i++ {
			pos := rank - len(d) + i
			if d[i] != 1 && union[pos] == 1 {
				union[pos] = d[i]
			}
		}
	}
	out := make([]*graph.Node, len(ops))
	for i, v := range ops {
		out[i] = b.broadcastTo(v, union)
	}
	return out
}

// broadcastTo right-aligns and broadcasts to target.
func (b *builder) broadcastTo(v *graph.Node, target []int) *graph.Node {
	d := v.Shape().Dimensions
	if sameDims(d, target) {
		return v
	}
	rd := make([]int, len(target))
	for j := range rd {
		rd[j] = 1
	}
	for j, x := range d {
		rd[len(target)-len(d)+j] = x
	}
	r := v
	if !sameDims(d, rd) {
		r = graph.Reshape(v, rd...)
	}
	if !sameDims(rd, target) {
		r = graph.BroadcastToDims(r, target...)
	}
	return r
}

func productOf(dims []int) int {
	p := 1
	for _, d := range dims {
		p *= d
	}
	return p
}
