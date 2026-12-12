// 链式小算子基准：识别模型的 1×1 卷积层运算量都很小（每层 70 至 283 MFLOP，空间尺寸小），量的是
// 几十层串行执行时逐算子开销占多少，而不是单个卷积在热循环里的峰值吞吐。
// 对照项是总运算量相同、但集中在一个大 1×1 卷积上的图。形状取自 onnxruntime 逐节点 profiling。
// 用法：go run ./chain [GOMAXPROCS]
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
	// 链：layers 层 1×1 卷积串行，通道按 c1→c2、c2→c1 交替，输入形状 n×h×w×c1
	n, h, w, layers, c1, c2 int
	// 对照：单个 1×1 卷积，输入形状 n×sh×sw×sc
	sh, sw, sc int
}

var cases = []caseDef{
	// 识别 small 的主力层：192↔384 每层 141.6 MFLOP（13 层），4 层 384↔768 每层 283.1 MFLOP
	{"rec 主力层 192↔384 @2x40", 6, 2, 40, 39, 192, 384, 12, 160, 490},
	// 次级层：96↔192 每层 70.8 MFLOP（8 层）
	{"rec 次级层 96↔192 @2x160", 6, 2, 160, 39, 96, 192, 12, 160, 346},
	// 大层对照：每层 849 MFLOP，接近算力受限的一端
	{"大层 96↔384 @12x160", 6, 12, 160, 39, 96, 384, 12, 160, 1200},
}

// time1x1 建 layers 层串行 1×1 卷积的图（channels-last）并计时，返回每次执行的毫秒数。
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
	exec.MustCall1(in) // 预热（含编译）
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
	fmt.Printf("链式 1x1 卷积（channels-last，%s, GOMAXPROCS=%d）\n", backend.Name(), runtime.GOMAXPROCS(0))
	fmt.Printf("%-26s | %8s %9s %9s %9s | %8s %9s %9s | %s\n",
		"形状", "GFLOP", "链 ms", "每层 ms", "GFLOP/s", "对照 GFLOP", "单个 ms", "GFLOP/s", "每层额外开销 ms")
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
