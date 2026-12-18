// Execution synchrony check: for the same large 1x1 convolution, compares
// "time each call individually and immediately read an output element" with
// "average over a loop". If a single-call time is clearly larger than the loop
// average, calls overlap and throughput computed from the loop average is
// overstated.
// Usage: go run ./synctest [GOMAXPROCS]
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

func newExec(backend compute.Backend, n, h, w, cin, cout int) *model.Exec {
	return model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		k := graph.Const(x.Graph(), tensors.FromShape(shapes.Make(dtypes.Float32, 1, 1, cin, cout)))
		return graph.Convolve(x, k).ChannelsAxis(img.ChannelsLast).Done()
	})
}

func first(t *tensors.Tensor) float32 {
	var v float32
	if err := t.ConstFlatData(func(f any) { v = f.([]float32)[0] }); err != nil {
		panic(err)
	}
	return v
}

func main() {
	if len(os.Args) > 1 {
		n := 0
		for _, c := range os.Args[1] {
			n = n*10 + int(c-'0')
		}
		runtime.GOMAXPROCS(n)
	}
	backend, err := gobackend.New("")
	if err != nil {
		panic(err)
	}
	fmt.Printf("execution sync check (%s, GOMAXPROCS=%d)\n", backend.Name(), runtime.GOMAXPROCS(0))
	for _, c := range [][4]int{{6, 12, 160, 1200}, {6, 12, 160, 380}, {1, 312, 440, 384}} {
		n, h, w, ch := c[0], c[1], c[2], c[3]
		exec := newExec(backend, n, h, w, ch, ch)
		in := tensors.FromShape(shapes.Make(dtypes.Float32, n, h, w, ch))
		flops := float64(n*h*w*ch*ch*2) / 1e9
		out := exec.MustCall1(in)
		first(out)
		// time each call individually; read the first output element before timing the next
		singles := ""
		best := time.Hour
		for i := 0; i < 5; i++ {
			t0 := time.Now()
			o := exec.MustCall1(in)
			first(o)
			d := time.Since(t0)
			if d < best {
				best = d
			}
			singles += fmt.Sprintf(" %.1f", float64(d.Microseconds())/1000)
		}
		// average over a loop
		t0 := time.Now()
		iters := 0
		for time.Since(t0) < 1500*time.Millisecond {
			exec.MustCall1(in)
			iters++
		}
		avg := float64(time.Since(t0).Microseconds()) / 1000 / float64(iters)
		fmt.Printf("1x1 %d->%d @%dx%d batch %d (%.2f GFLOP): per-call ms[%s ] | best single %.2f ms = %.0f GFLOP/s | loop avg %.2f ms = %.0f GFLOP/s\n",
			ch, ch, h, w, n, flops, singles, float64(best.Microseconds())/1000, flops/(float64(best.Microseconds())/1e6),
			avg, flops/(avg/1000))
		exec.Finalize()
	}
}
