// Chained small-operator benchmark: the recognition model's 1x1 conv layers
// have tiny compute (70 to 283 MFLOP each, small spatial size), so this measures
// how much per-operator overhead dominates when dozens of layers run serially,
// not the peak throughput of a single conv in a hot loop. The control is a graph
// with the same total compute concentrated in one large 1x1 conv. Shapes come
// from onnxruntime per-node profiling.
// Usage: go run ./chain [GOMAXPROCS]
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

type caseDef struct {
	name string
	// chain: layers serial 1x1 convolutions, channels alternate c1->c2, c2->c1; input shape n x h x w x c1
	n, h, w, layers, c1, c2 int
	// control: single 1x1 convolution, input shape n x sh x sw x sc
	sh, sw, sc int
}

var cases = []caseDef{
	// recognition small main layers: 192<->384 at 141.6 MFLOP per layer (13 layers), 4 layers of 384<->768 at 283.1 MFLOP each
	{"rec main layers 192<->384 @2x40", 6, 2, 40, 39, 192, 384, 12, 160, 490},
	// secondary layers: 96<->192 at 70.8 MFLOP per layer (8 layers)
	{"rec secondary layers 96<->192 @2x160", 6, 2, 160, 39, 96, 192, 12, 160, 346},
	// large-layer control: 849 MFLOP per layer, near the compute-bound end
	{"large layer 96<->384 @12x160", 6, 12, 160, 39, 96, 384, 12, 160, 1200},
}

// time1x1 builds a graph of layers serial 1x1 convolutions (channels-last) and
// times it, returning milliseconds per execution.
func time1x1(backend compute.Backend, n, h, w, layers, cin, cout int) float64 {
	exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
		g := x.Graph()
		for i := 0; i < layers; i++ {
			k := graph.Const(g, tensors.FromShape(shapes.Make(dtypes.Float32, 1, 1, cin, cout)))
			x = graph.Convolve(x, k).ChannelsAxis(img.ChannelsLast).Done()
			cin, cout = cout, cin
		}
		return x
	})
	in := tensors.FromShape(shapes.Make(dtypes.Float32, n, h, w, cin))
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
	fmt.Printf("chained 1x1 convolutions (channels-last, %s, GOMAXPROCS=%d)\n", backend.Name(), runtime.GOMAXPROCS(0))
	fmt.Printf("%-26s | %8s %9s %9s %9s | %8s %9s %9s | %s\n",
		"shape", "GFLOP", "chain ms", "per-layer ms", "GFLOP/s", "control GFLOP", "single ms", "GFLOP/s", "extra overhead per layer ms")
	for _, d := range cases {
		chain := time1x1(backend, d.n, d.h, d.w, d.layers, d.c1, d.c2)
		single := time1x1(backend, d.n, d.sh, d.sw, 1, d.sc, d.sc)
		fc := float64(d.n*d.h*d.w*d.layers*d.c1*d.c2*2) / 1e9
		fs := float64(d.n*d.sh*d.sw*d.sc*d.sc*2) / 1e9
		fmt.Printf("%-26s | %8.2f %9.2f %9.3f %9.1f | %8.2f %9.2f %9.1f | %.3f\n", d.name,
			fc, chain, chain/float64(d.layers), fc/(chain/1000),
			fs, single, fs/(single/1000), (chain-fc/(fs/single))/float64(d.layers))
	}
}
