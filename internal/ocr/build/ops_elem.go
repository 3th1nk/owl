package build

import (
	"fmt"
	"math"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
)

// batchNorm folds inference-time BN: BN(x) = x*scale' + bias',
// scale'[c] = scale[c]/sqrt(var[c]+eps), bias'[c] = bias[c] - mean[c]*scale'[c].
// Parameters are initializer constants; folding is done in Go. Rank-4 input is
// physically NHWC (channel is the last axis); lower-rank inputs stay in the
// logical domain (channel is axis 1, ONNX N,C,... convention).
func (b *builder) batchNorm(n *onnx.Node, x *graph.Node) (*graph.Node, error) {
	if len(n.Inputs) != 5 {
		return nil, fmt.Errorf("BatchNormalization inputs %d != 5", len(n.Inputs))
	}
	g := b.m.Graph
	scale, bias, mean, varr := g.Initializer(n.Inputs[1]), g.Initializer(n.Inputs[2]), g.Initializer(n.Inputs[3]), g.Initializer(n.Inputs[4])
	if scale == nil || bias == nil || mean == nil || varr == nil {
		return nil, fmt.Errorf("BN parameter tensor undefined")
	}
	eps := float64(attrFloat(n, "epsilon", 1e-5))
	c := int(scale.Dims[0])
	scaleN := make([]float32, c)
	biasN := make([]float32, c)
	sf, bf, mf, vf := scale.Floats(), bias.Floats(), mean.Floats(), varr.Floats()
	if len(sf) != c || len(bf) != c || len(mf) != c || len(vf) != c {
		return nil, fmt.Errorf("BN parameter length mismatch")
	}
	for i := 0; i < c; i++ {
		s := sf[i] / float32(math.Sqrt(float64(vf[i])+eps))
		scaleN[i] = s
		biasN[i] = bf[i] - mf[i]*s
	}
	dims := x.Shape().Dimensions
	var scNode, biNode *graph.Node
	if x.Rank() == 4 {
		// broadcast to the physical NHWC last axis
		phys := append(append([]int{}, dims[:len(dims)-1]...), c)
		scNode = b.broadcastToEnd(graph.Const(b.g, scaleN), phys)
		biNode = b.broadcastToEnd(graph.Const(b.g, biasN), phys)
	} else {
		if len(dims) < 2 || dims[1] != c {
			return nil, fmt.Errorf("BN input shape %v channel dim != %d", dims, c)
		}
		scNode = b.broadcastAtAxis(graph.Const(b.g, scaleN), dims, 1)
		biNode = b.broadcastAtAxis(graph.Const(b.g, biasN), dims, 1)
	}
	return graph.Add(graph.Mul(x, scNode), biNode), nil
}

// broadcastToEnd broadcasts a node to the target shape (numpy right-align
// semantics: lower rank gets leading 1 dims, matching rank expands size-1 dims;
// original axes stay at the end).
func (b *builder) broadcastToEnd(v *graph.Node, phys []int) *graph.Node {
	if v.Rank() == len(phys) && sameDims(v.Shape().Dimensions, phys) {
		return v
	}
	return b.broadcastTo(v, phys)
}

// hardSigmoid: y = clamp(alpha*x + beta, 0, 1). alpha/beta come from attributes
// (opset <= 15) or input initializers (opset 16+); ONNX defaults are 0.2/0.5.
func (b *builder) hardSigmoid(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	alpha, beta := attrFloat(n, "alpha", 0.2), attrFloat(n, "beta", 0.5)
	if len(n.Inputs) >= 2 && n.Inputs[1] != "" {
		if t := b.m.Graph.Initializer(n.Inputs[1]); t != nil && len(t.Floats()) > 0 {
			alpha = t.Floats()[0]
		}
	}
	if len(n.Inputs) >= 3 && n.Inputs[2] != "" {
		if t := b.m.Graph.Initializer(n.Inputs[2]); t != nil && len(t.Floats()) > 0 {
			beta = t.Floats()[0]
		}
	}
	z := graph.Add(graph.Mul(x, f32x(b.g, alpha)), f32x(b.g, beta))
	return graph.Clamp(f32x(b.g, 0), z, f32x(b.g, 1)), nil
}

// hardSwish: y = x * clamp(x/6 + 0.5, 0, 1) (inherits input layout, elementwise).
func (b *builder) hardSwish(n *onnx.Node) (*graph.Node, error) {
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	hs := graph.Clamp(f32x(b.g, 0), graph.Add(graph.Mul(x, f32x(b.g, 1.0/6.0)), f32x(b.g, 0.5)), f32x(b.g, 1))
	return graph.Mul(x, hs), nil
}

// cast: numeric domain conversion. Shape domain (int64 constant chain) propagates
// values directly; float32 data domain uses gomlx ConvertDType; everything else
// is unsupported at graph-build time (SLANet main-graph Casts are all in the shape domain).
func (b *builder) cast(n *onnx.Node) (*graph.Node, error) {
	to := attrInt(n, "to", 0)
	if f, ok := b.constF[n.Inputs[0]]; ok {
		switch to {
		case int64(onnx.Float):
			for _, o := range n.Outputs {
				b.constF[o] = append([]float32{}, f...)
			}
			return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(f, len(f))), nil
		case int64(onnx.Int64), int64(onnx.Int32):
			iv := make([]int64, len(f))
			for i, v := range f {
				iv[i] = int64(v)
			}
			for _, o := range n.Outputs {
				b.constVals[o] = iv
			}
			return graph.Const(b.g, iv), nil
		}
		return nil, fmt.Errorf("cast float constant to dtype %d unsupported", to)
	}
	if cv, ok := b.constVals[n.Inputs[0]]; ok {
		if to == int64(onnx.Float) {
			// Float constant domain (subsequent shape arithmetic continues via constBinop); rank follows declaration
			f := make([]float32, len(cv))
			for i, v := range cv {
				f[i] = float32(v)
			}
			for _, o := range n.Outputs {
				b.constF[o] = append([]float32{}, f...)
			}
			if vd, ok := b.viDims(n.Outputs[0]); ok && productOfInts(vd) == len(f) {
				return graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(f, vd...)), nil
			}
			return graph.Const(b.g, f), nil
		}
		if to != int64(onnx.Int64) && to != int64(onnx.Int32) {
			return nil, fmt.Errorf("cast constant to dtype %d unsupported", to)
		}
		for _, o := range n.Outputs {
			b.constVals[o] = append([]int64{}, cv...)
		}
		return graph.Const(b.g, cv), nil
	}
	// float/int scalar initializer is promoted directly to an int64 constant (shape assembly scenarios)
	if t := b.m.Graph.Initializer(n.Inputs[0]); t != nil && t.NumElements() <= 1 {
		v := int64(0)
		switch {
		case t.DataType == onnx.Float && len(t.Floats()) == 1:
			v = int64(t.Floats()[0])
		case t.DataType == onnx.Int32 && len(t.Int32s()) == 1:
			v = int64(t.Int32s()[0])
		case t.DataType == onnx.Int64:
			if vals := t.Int64s(); len(vals) == 1 {
				v = vals[0]
			}
		default:
			return nil, fmt.Errorf("cast initializer dtype %d unsupported", t.DataType)
		}
		for _, o := range n.Outputs {
			b.constVals[o] = []int64{v}
		}
		return graph.Const(b.g, []int64{v}), nil
	}
	x, err := b.input(n, 0)
	if err != nil {
		return nil, err
	}
	switch to {
	case int64(onnx.Float):
		return graph.ConvertDType(x, dtypes.Float32), nil
	case int64(onnx.Int32):
		return graph.ConvertDType(x, dtypes.Int32), nil
	case int64(onnx.Int64):
		return graph.ConvertDType(x, dtypes.Int64), nil
	case int64(onnx.Bool):
		// ONNX semantics: non-zero is true
		return graph.NotEqual(x, graph.ScalarZero(b.g, x.DType())), nil
	}
	return nil, fmt.Errorf("cast non-constant input to dtype %d unsupported", to)
}

// reduceMean: logical-domain op. Since opset 13, axes is an input; before that,
// an attribute. keepdims=1 keeps 1-dims; when the input is nhwc, transposes the
// 4D output back to NHWC physical.
func (b *builder) reduceMean(n *onnx.Node) (*graph.Node, error) {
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
	mapped := asInts(axes) // logical domain, axes unchanged
	if attrInt(n, "keepdims", 1) != 0 {
		out := graph.ReduceAndKeep(x, graph.ReduceMean, mapped...)
		if out.Rank() == 4 && b.layoutOf(n.Inputs[0], x) == "nhwc" {
			out = graph.TransposeAllDims(out, 0, 2, 3, 1)
		}
		return out, nil
	}
	return graph.ReduceMean(x, mapped...), nil
}

func attrFloat(n *onnx.Node, name string, def float32) float32 {
	if a := n.Attr(name); a != nil {
		return a.F
	}
	return def
}
