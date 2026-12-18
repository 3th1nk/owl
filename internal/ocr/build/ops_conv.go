package build

import (
	"fmt"

	"github.com/gomlx/compute"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	img "github.com/gomlx/gomlx/core/tensors/images"
)

// conv builds Conv using the NHWC fast path. Kernels are constructed directly
// from initializer data as (kh,kw,cin/g,cout), bypassing constNode -- a 4D
// initializer is not necessarily a kernel (e.g. SE block broadcast bias).
func (b *builder) conv(n *onnx.Node) (*graph.Node, error) {
	if len(n.Inputs) < 2 {
		return nil, fmt.Errorf("Conv has too few inputs")
	}
	x, ok := b.vals[n.Inputs[0]]
	if !ok {
		return nil, fmt.Errorf("input %s undefined", n.Inputs[0])
	}
	kt := b.m.Graph.Initializer(n.Inputs[1])
	if kt == nil {
		return nil, fmt.Errorf("kernel %s is not an initializer, not supported yet", n.Inputs[1])
	}
	x = b.toNHWC(n.Inputs[0], x)
	kNode := graph.ConstTensor(b.g, kernelNHWC(kt))
	cb := graph.Convolve(x, kNode).ChannelsAxis(img.ChannelsLast)

	if ap := attrStr(n, "auto_pad"); ap == "SAME_UPPER" || ap == "SAME_LOWER" {
		cb = cb.PadSame()
	} else if pads := attrInts(n, "pads"); len(pads) == 4 {
		// ONNX layout [h_before, w_before, h_after, w_after]
		cb = cb.PaddingPerDim([][2]int{
			{int(pads[0]), int(pads[2])},
			{int(pads[1]), int(pads[3])},
		})
	}
	if strides := attrInts(n, "strides"); len(strides) == 2 {
		cb = cb.StridePerAxis(int(strides[0]), int(strides[1]))
	}
	if dil := attrInts(n, "dilations"); len(dil) == 2 && (dil[0] != 1 || dil[1] != 1) {
		cb = cb.DilationPerAxis(int(dil[0]), int(dil[1]))
	}
	if g := attrInt(n, "group", 1); g > 1 {
		if int64(g) == kt.Dims[0] && !b.opts.DwGrouped { // depthwise: elementwise expansion when stride is 1
			if s := attrInts(n, "strides"); len(s) == 2 && s[0] == 1 && s[1] == 1 {
				return b.dwConv(n, x)
			}
		}
		cb = cb.ChannelGroupCount(int(g))
	}
	out := cb.Done()

	// bias (optional third input)
	if len(n.Inputs) >= 3 && n.Inputs[2] != "" {
		bias, ok := b.vals[n.Inputs[2]]
		if !ok {
			return nil, fmt.Errorf("bias %s undefined", n.Inputs[2])
		}
		out = graph.Add(out, b.broadcastScalarAxis(bias, out))
	}
	return out, nil
}

// kernelNHWC reorders an ONNX convolution kernel (cout, cin/g, kh, kw) to NHWC (kh, kw, cin/g, cout).
func kernelNHWC(t *onnx.Tensor) *tensors.Tensor {
	cout, cink, kh, kw := int(t.Dims[0]), int(t.Dims[1]), int(t.Dims[2]), int(t.Dims[3])
	f := t.Floats()
	out := make([]float32, len(f))
	i := 0
	for y := 0; y < kh; y++ {
		for xx := 0; xx < kw; xx++ {
			for c := 0; c < cink; c++ {
				for o := 0; o < cout; o++ {
					out[i] = f[(o*cink+c)*kh*kw+y*kw+xx]
					i++
				}
			}
		}
	}
	return tensors.FromFlatDataAndDimensions(out, kh, kw, cink, cout)
}

// physTensorNHWC reorders a 4D Float initializer from NCHW data to an NHWC physical tensor.
func physTensorNHWC(t *onnx.Tensor) *tensors.Tensor {
	n, c, h, w := int(t.Dims[0]), int(t.Dims[1]), int(t.Dims[2]), int(t.Dims[3])
	f := t.Floats()
	out := make([]float32, len(f))
	i := 0
	for y := 0; y < n; y++ {
		for hh := 0; hh < h; hh++ {
			for ww := 0; ww < w; ww++ {
				for cc := 0; cc < c; cc++ {
					out[i] = f[((y*c+cc)*h+hh)*w+ww]
					i++
				}
			}
		}
	}
	return tensors.FromFlatDataAndDimensions(out, n, h, w, c)
}

// pool builds pooling: MaxPool uses gomlx PoolBuilder; AveragePool has no
// builder, so it is implemented as depthwise convolution with an all-1/(kh*kw)
// kernel (average pooling = fixed-weight convolution).
func (b *builder) pool(n *onnx.Node, x *graph.Node) (*graph.Node, error) {
	ks := attrInts(n, "kernel_shape")
	if len(ks) != 2 {
		return nil, fmt.Errorf("pooling %s missing kernel_shape", n.OpType)
	}
	kh, kw := int(ks[0]), int(ks[1])

	same := attrStr(n, "auto_pad") == "SAME_UPPER" || attrStr(n, "auto_pad") == "SAME_LOWER"
	var pads [4]int
	if !same {
		if p := attrInts(n, "pads"); len(p) == 4 {
			pads = [4]int{int(p[0]), int(p[1]), int(p[2]), int(p[3])}
		}
	}
	var strides [2]int
	if st := attrInts(n, "strides"); len(st) == 2 {
		strides = [2]int{int(st[0]), int(st[1])}
	}

	if n.OpType == "MaxPool" {
		pb := graph.MaxPool(x).ChannelsAxis(img.ChannelsLast)
		if same {
			pb = pb.PadSame()
		} else if pads != [4]int{} {
			pb = pb.PaddingPerDim([][2]int{{pads[0], pads[2]}, {pads[1], pads[3]}})
		} else {
			pb = pb.NoPadding()
		}
		pb = pb.StridePerAxis(strides[0], strides[1]).WindowPerAxis(kh, kw)
		return pb.Done(), nil
	}
	if n.OpType != "AveragePool" {
		return nil, fmt.Errorf("unsupported pooling %s", n.OpType)
	}
	// Average pooling = depthwise convolution (all-1/(kh*kw) kernel, group = C)
	cin := x.Shape().Dimensions[x.Rank()-1]
	inv := float32(1) / float32(kh*kw)
	k := make([]float32, kh*kw*cin)
	for i := range k {
		k[i] = inv
	}
	kNode := graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(k, kh, kw, 1, cin))
	cb := graph.Convolve(x, kNode).ChannelsAxis(img.ChannelsLast)
	if same {
		cb = cb.PadSame()
	} else if pads != [4]int{} {
		cb = cb.PaddingPerDim([][2]int{{pads[0], pads[2]}, {pads[1], pads[3]}})
	}
	if strides != [2]int{} {
		cb = cb.StridePerAxis(strides[0], strides[1])
	}
	return cb.ChannelGroupCount(cin).Done(), nil
}

// convTranspose: non-overlapping transposed convolution (stride == kernel,
// pads 0, dilation 1; det's 2x2/x2 upsampling). Equivalent implementation:
// 1x1 convolution for each spatial kernel phase (a,b), then checkerboard
// assembly -- out[2i+a][2j+b] = conv1x1(x, K[:, :, a, b]).
func (b *builder) convTranspose(n *onnx.Node) (*graph.Node, error) {
	x, ok := b.vals[n.Inputs[0]]
	if !ok {
		return nil, fmt.Errorf("input %s undefined", n.Inputs[0])
	}
	x = b.toNHWC(n.Inputs[0], x)
	kt := b.m.Graph.Initializer(n.Inputs[1])
	if kt == nil || kt.DataType != onnx.Float || len(kt.Dims) != 4 {
		return nil, fmt.Errorf("ConvTranspose invalid kernel %s", n.Inputs[1])
	}
	kh, kw := int(kt.Dims[2]), int(kt.Dims[3])
	if s := attrInts(n, "strides"); len(s) == 2 && (s[0] != int64(kh) || s[1] != int64(kw)) {
		return nil, fmt.Errorf("ConvTranspose only supports stride==kernel, got %v", s)
	}
	if p := attrInts(n, "pads"); len(p) == 4 && (p[0] != 0 || p[1] != 0 || p[2] != 0 || p[3] != 0) {
		return nil, fmt.Errorf("ConvTranspose only supports pads=0")
	}
	if d := attrInts(n, "dilations"); len(d) == 2 && (d[0] != 1 || d[1] != 1) {
		return nil, fmt.Errorf("ConvTranspose only supports dilations=1")
	}
	// Transposed convolution kernel dimension order is opposite to Conv: (C_in, C_out/g, kh, kw)
	cin, cout := int(kt.Dims[0]), int(kt.Dims[1])
	f := kt.Floats()
	phases := make([][]*graph.Node, kh)
	for pa := 0; pa < kh; pa++ {
		phases[pa] = make([]*graph.Node, kw)
		for pb := 0; pb < kw; pb++ {
			ph := make([]float32, cin*cout)
			for c := 0; c < cin; c++ {
				for o := 0; o < cout; o++ {
					ph[c*cout+o] = f[(c*cout+o)*kh*kw+pa*kw+pb]
				}
			}
			kNode := graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(ph, 1, 1, cin, cout))
			phases[pa][pb] = graph.Convolve(x, kNode).ChannelsAxis(img.ChannelsLast).Done()
		}
	}
	// Checkerboard interleave assembly: out[2i+a][2j+b] = conv output of phase (a,b).
	// (N,H,W,kh*kw,C) -> reshape to separate phase axis -> transpose to interleave -> reshape (N,2H,2W,C)
	flat := make([]*graph.Node, 0, kh*kw)
	for a := 0; a < kh; a++ {
		for b := 0; b < kw; b++ {
			flat = append(flat, phases[a][b])
		}
	}
	dims := x.Shape().Dimensions
	outC := phases[0][0].Shape().Dimensions[3] // = cout (CT.2's C_out=1 differs from input)
	q := graph.Stack(flat, 3)                  // (N,H,W,kh*kw,C): axis is relative to returned shape
	q = graph.Reshape(q, dims[0], dims[1], dims[2], kh, kw, outC)
	q = graph.TransposeAllDims(q, 0, 1, 3, 2, 4, 5) // (N,H,kh,W,kw,C)
	return graph.Reshape(q, dims[0], dims[1]*kh, dims[2]*kw, outC), nil
}

// broadcast aligns shapes before binary elementwise ops: ONNX semantics align in
// logical NCHW; under physical NHWC, the lower-rank operand is broadcast to the
// higher-rank physical shape.
func (b *builder) broadcast(op string, nx string, x *graph.Node, ny string, y *graph.Node) (*graph.Node, error) {
	x, y = b.alignShapes(nx, x, ny, y)
	switch op {
	case "Add":
		return graph.Add(x, y), nil
	case "Mul":
		return graph.Mul(x, y), nil
	case "Sub":
		return graph.Sub(x, y), nil
	case "Div":
		return graph.Div(x, y), nil
	case "Max":
		return graph.Max(x, y), nil
	case "Min":
		return graph.Min(x, y), nil
	}
	return nil, fmt.Errorf("unknown elementwise operator %s", op)
}

// alignShapes broadcasts both nodes to the same physical shape (NHWC). ONNX
// broadcast semantics are described in the logical NCHW domain (e.g. SE block's
// (N,C,1,1)); converting to physical shapes is equivalent.
func (b *builder) alignShapes(nx string, x *graph.Node, ny string, y *graph.Node) (*graph.Node, *graph.Node) {
	dx, dy := x.Shape().Dimensions, y.Shape().Dimensions
	if sameDims(dx, dy) {
		return x, y
	}
	// Logical shapes (reverse-mapped by layout) with right-aligned broadcast
	lx := b.logicalDimsOf(nx, x)
	ly := b.logicalDimsOf(ny, y)
	if sameDims(lx, ly) {
		return x, y
	}
	rank := len(lx)
	if len(ly) > rank {
		rank = len(ly)
	}
	broad := make([]int, rank)
	for i := 0; i < rank; i++ {
		a, c := 1, 1
		if j := len(lx) - rank + i; j >= 0 {
			a = lx[j]
		}
		if j := len(ly) - rank + i; j >= 0 {
			c = ly[j]
		}
		if a > c {
			broad[i] = a
		} else {
			broad[i] = c
		}
	}
	// Broadcasting only expands size-1 dims, so it is equivalent axis-wise in the
	// physical domain. Both operands' physical targets must match (elementwise
	// positional pairing); unify on the first input's layout.
	var target []int
	if b.layoutOf(nx, x) == "nhwc" || b.layoutOf(ny, y) == "nhwc" {
		target = physDims(broad)
	} else {
		target = broad
	}
	if !sameDims(dx, target) {
		x = b.broadcastToEnd(x, target)
	}
	if !sameDims(dy, target) {
		y = b.broadcastToEnd(y, target)
	}
	return x, y
}

// broadcastScalarAxis broadcasts a 1D constant (length C) to the target's physical NHWC last axis.
func (b *builder) broadcastScalarAxis(v *graph.Node, ref *graph.Node) *graph.Node {
	if v.Rank() != 1 {
		return v
	}
	dims := ref.Shape().Dimensions
	if dims[len(dims)-1] != int(v.Shape().Dimensions[0]) {
		return v
	}
	phys := append(append([]int{}, dims[:len(dims)-1]...), v.Shape().Dimensions[0])
	return b.broadcastToEnd(v, phys)
}

func sameDims(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// physDims converts a logical NCHW shape array to physical NHWC.
func physDims(nchw []int) []int {
	if len(nchw) != 4 {
		return append([]int{}, nchw...)
	}
	return []int{nchw[0], nchw[2], nchw[3], nchw[1]}
}

func attrStr(n *onnx.Node, name string) string {
	if a := n.Attr(name); a != nil {
		return a.S
	}
	return ""
}

// dwConv implements depthwise convolution (group==C, stride 1) as "horizontal 1D
// convolution x vertical phase accumulation". gomlx compute v0.1.41 has a 1D
// SIMD kernel for depthwise convolution (kernel [K,1,C], input [B,inS,C], gated
// by GOEXPERIMENT=simd), but only for rank 3; 2D depthwise convolution goes
// through the generic grouped path (scalar, an order of magnitude slower; 93%
// of det backbone time is spent here). Here 2D is decomposed into:
//
//	y = sum_a shift_y( convW(x, K[:,a,:]), a )   (horizontal kw taps in one SIMD pass,
//	                                              vertical kh shift-accumulates)
//
// convW performs 1D depthwise convolution on "each row as an independent sample"
// reshaped to (N*H, W, C), triggering the SIMD kernel.
// Since compute v0.1.45, 2D depthwise convolution has NHWC/NCHW SIMD kernels;
// the engine defaults to DwGrouped=true (a single 2D convolution, avoiding kh
// phase intermediate tensors); this function is kept for comparison.
func (b *builder) dwConv(n *onnx.Node, x *graph.Node) (*graph.Node, error) {
	if d := attrInts(n, "dilations"); len(d) == 2 && (d[0] != 1 || d[1] != 1) {
		return nil, errUnsupportedDW
	}
	dims := x.Shape().Dimensions
	bn, h, w, c := dims[0], dims[1], dims[2], dims[3]
	stride := 1
	if s := attrInts(n, "strides"); len(s) == 2 {
		stride = int(s[0])
	}
	if stride != 1 {
		return nil, errUnsupportedDW
	}
	kt := b.m.Graph.Initializer(n.Inputs[1])
	if kt == nil || kt.DataType != onnx.Float || len(kt.Dims) != 4 {
		return nil, fmt.Errorf("dwConv invalid kernel %s", n.Inputs[1])
	}
	if int(kt.Dims[0]) != c || int(kt.Dims[1]) != 1 {
		return nil, fmt.Errorf("dwConv kernel shape %v is not depthwise", kt.Dims)
	}
	kh, kw := int(kt.Dims[2]), int(kt.Dims[3])
	var phB, pwB, phA, pwA int
	if p := attrInts(n, "pads"); len(p) == 4 {
		phB, pwB, phA, pwA = int(p[0]), int(p[1]), int(p[2]), int(p[3])
	}
	outH := (h+phB+phA-kh)/stride + 1
	outW := (w+pwB+pwA-kw)/stride + 1
	if outH <= 0 || outW <= 0 {
		return nil, fmt.Errorf("dwConv invalid output size: %dx%d", outH, outW)
	}
	f := kt.Floats()
	zero := graph.Const(b.g, float32(0))

	// Each row as an independent sample: (N,H,W,C) -> (N*H, W, C)
	xr := graph.Reshape(x, bn*h, w, c)
	var acc *graph.Node
	for pa := 0; pa < kh; pa++ {
		// Horizontal kernel for phase pa: NHWC rank3 (kw,1,C)
		kw1 := make([]float32, kw*c)
		for b := 0; b < kw; b++ {
			for o := 0; o < c; o++ {
				kw1[b*c+o] = f[o*kh*kw+pa*kw+b]
			}
		}
		kNode := graph.ConstTensor(b.g, tensors.FromFlatDataAndDimensions(kw1, kw, 1, c))
		yA := graph.Convolve(xr, kNode).ChannelsAxis(img.ChannelsLast).
			PaddingPerDim([][2]int{{pwB, pwA}}).ChannelGroupCount(c).Done()
		// (N*H, outW, C) -> (N,H,outW,C), shift vertically by pa-phB rows, crop to outH
		yA = graph.Reshape(yA, bn, h, outW, c)
		srcH0 := pa - phB
		hi0, hi1 := max(0, srcH0), min(h, srcH0+outH)
		if hi0 < hi1 {
			yA = graph.Slice(yA,
				graph.AxisRange(0, bn),
				graph.AxisRange(hi0, hi1),
				graph.AxisRangeToEnd(0),
				graph.AxisRangeToEnd(0))
			padH0, padH1 := hi0-srcH0, srcH0+outH-hi1
			if padH0 != 0 || padH1 != 0 {
				yA = graph.Pad(yA, zero,
					compute.PadAxis{},
					compute.PadAxis{Start: padH0, End: padH1},
					compute.PadAxis{},
					compute.PadAxis{})
			}
			if acc == nil {
				acc = yA
			} else {
				acc = graph.Add(acc, yA)
			}
		}
	}
	if acc == nil {
		return nil, fmt.Errorf("dwConv has no valid phase")
	}
	// bias (optional third input)
	if len(n.Inputs) >= 3 && n.Inputs[2] != "" {
		bias, ok := b.vals[n.Inputs[2]]
		if !ok {
			return nil, fmt.Errorf("bias %s undefined", n.Inputs[2])
		}
		acc = graph.Add(acc, b.broadcastScalarAxis(bias, acc))
	}
	return acc, nil
}

var errUnsupportedDW = fmt.Errorf("dwConv only supports stride/dilation 1")
