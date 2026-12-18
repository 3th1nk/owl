// Layout comparison benchmark: the same convolution is built and timed in
// NCHW (native ONNX layout, used by the generic converter) and NHWC (layout
// required by gomlx's channels-last fast path).
// Usage: go run ./conv [GOMAXPROCS]
package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/compute/shapes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	img "github.com/gomlx/gomlx/core/tensors/images"
	"github.com/gomlx/gomlx/ml/model"
)

type shapeDef struct {
	name                           string
	n, c, m, h, w, kh, kw, sh, grp int
	pad                            bool
}

var cases = []shapeDef{
	{"det 3x3 96->24 @312x440", 1, 96, 24, 312, 440, 3, 3, 1, 1, true},
	{"det 3x3 48->24 s2 @624x880", 1, 48, 24, 624, 880, 3, 3, 2, 1, true},
	{"det 7x7 dw C=96 @312x440", 1, 96, 96, 312, 440, 7, 7, 1, 96, true},
	{"det 1x1 384->768 @39x55", 1, 384, 768, 39, 55, 1, 1, 1, 1, false},
	{"rec 1x1 384->768 N6 @3x160", 6, 384, 768, 3, 160, 1, 1, 1, 1, false},
	{"rec 3x3 96->48 s2 N6 @24x320", 6, 96, 48, 24, 320, 3, 3, 2, 1, true},
	{"det 3x3 dw C=24 @624x880", 1, 24, 24, 624, 880, 3, 3, 1, 24, true},
	{"det 3x3 dw C=96 @312x440", 1, 96, 96, 312, 440, 3, 3, 1, 96, true},
	{"det 7x7 dw C=24 @156x220", 1, 24, 24, 156, 220, 7, 7, 1, 24, true},
	{"det 3x3 96->24 s1 pad0 @312x440", 1, 96, 24, 312, 440, 3, 3, 1, 1, false},
}

func gflop(s shapeDef) float64 {
	oh, ow := (s.h-s.kh)/s.sh+1, (s.w-s.kw)/s.sh+1
	return float64(s.n) * float64(oh*ow) * float64(s.m*s.kh*s.kw*(s.c/s.grp)) * 2 / 1e9
}

func run(backend compute.Backend, s shapeDef, channelsLast bool) float64 {
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		g := x.Graph()
		var k *graph.Node
		pad := [][2]int{}
		if s.pad {
			pad = [][2]int{{s.kh / 2, s.kh / 2}, {s.kw / 2, s.kw / 2}}
		}
		var b *graph.ConvolutionBuilder
		if channelsLast {
			k = graph.Const(g, tensors.FromShape(shapes.Make(dtypes.Float32, s.kh, s.kw, s.c/s.grp, s.m)))
			b = graph.Convolve(x, k).ChannelsAxis(img.ChannelsLast)
		} else {
			k = graph.Const(g, tensors.FromShape(shapes.Make(dtypes.Float32, s.m, s.c/s.grp, s.kh, s.kw)))
			b = graph.Convolve(x, k).AxesConfig(compute.ConvolveAxesConfig{
				InputBatch: 0, InputChannels: 1, InputSpatial: []int{2, 3},
				KernelOutputChannels: 0, KernelInputChannels: 1, KernelSpatial: []int{2, 3},
				OutputBatch: 0, OutputChannels: 1, OutputSpatial: []int{2, 3},
			})
		}
		out := b.StridePerAxis(s.sh, s.sh)
		if len(pad) > 0 {
			out = out.PaddingPerDim(pad)
		}
		if s.grp > 1 {
			out = out.ChannelGroupCount(s.grp)
		}
		return out.Done()
	})
	var in *tensors.Tensor
	if channelsLast {
		in = tensors.FromShape(shapes.Make(dtypes.Float32, s.n, s.h, s.w, s.c))
	} else {
		in = tensors.FromShape(shapes.Make(dtypes.Float32, s.n, s.c, s.h, s.w))
	}
	exec.MustCall1(in) // warmup (includes compilation)
	t0 := time.Now()
	iters := 0
	for time.Since(t0) < 1500*time.Millisecond {
		exec.MustCall1(in)
		iters++
	}
	ms := float64(time.Since(t0).Microseconds()) / 1000 / float64(iters)
	exec.Finalize()
	return ms
}

func main() {
	if len(os.Args) > 1 {
		runtime.GOMAXPROCS(atoi(os.Args[1]))
	}
	backend, err := gobackend.New("")
	if err != nil {
		panic(err)
	}
	fmt.Printf("gomlx convolution layout comparison (%s, GOMAXPROCS=%d)\n", backend.Name(), runtime.GOMAXPROCS(0))
	fmt.Printf("%-30s %8s | %10s %10s | %10s %10s | %s\n", "conv shape", "GFLOP", "NCHW ms", "GFLOP/s", "NHWC ms", "GFLOP/s", "speedup")
	for _, s := range cases {
		a := run(backend, s, false)
		b := run(backend, s, true)
		f := gflop(s)
		fmt.Printf("%-30s %8.2f | %10.2f %10.1f | %10.2f %10.1f | %.1fx\n", s.name, f, a, f/(a/1000), b, f/(b/1000), a/b)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
