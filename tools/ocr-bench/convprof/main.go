// Kernel identity probe: the SIMD kernel actually invoked by channels-last
// convolution (profile written to the current working directory; run_go.sh runs
// it in a temporary directory).
// (Used to determine whether Apple M4 numbers include SME gains and can be
// extrapolated to NEON-only Linux servers.)
package main

import (
	"fmt"
	"os"
	"runtime/pprof"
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

func run(backend compute.Backend, tag string, n, c, m, h, w, kh, sh, grp int) {
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		k := graph.Const(x.Graph(), tensors.FromShape(shapes.Make(dtypes.Float32, kh, kh, c/grp, m)))
		b := graph.Convolve(x, k).ChannelsAxis(img.ChannelsLast).StridePerAxis(sh, sh)
		if kh > 1 {
			b = b.PaddingPerDim([][2]int{{kh / 2, kh / 2}, {kh / 2, kh / 2}})
		}
		if grp > 1 {
			b = b.ChannelGroupCount(grp)
		}
		return b.Done()
	})
	in := tensors.FromShape(shapes.Make(dtypes.Float32, n, h, w, c))
	exec.MustCall1(in)
	f, _ := os.Create("prof_" + tag + ".cpu")
	pprof.StartCPUProfile(f)
	t0 := time.Now()
	for time.Since(t0) < 1500*time.Millisecond {
		exec.MustCall1(in)
	}
	pprof.StopCPUProfile()
	f.Close()
	exec.Finalize()
	fmt.Println("profile collected", tag)
}

func main() {
	backend, err := gobackend.New("")
	if err != nil {
		panic(err)
	}
	run(backend, "conv3x3", 1, 96, 24, 312, 440, 3, 1, 1) // largest det 3x3 layer
	run(backend, "conv1x1", 1, 384, 768, 39, 55, 1, 1, 1) // 1x1 equivalent GEMM
}
