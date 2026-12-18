// Numeric check of convolution graph construction: runs several small
// channels-last convolutions with random data using the same graph code as
// conv and compares element-wise against a naive loop. conv only times and
// ignores results, so a graph mismatching the expected shape semantics would
// distort throughput numbers.
// Usage: go run ./convcheck
package main

import (
	"fmt"
	"math/rand"

	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/compute/shapes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	img "github.com/gomlx/gomlx/core/tensors/images"
	"github.com/gomlx/gomlx/ml/model"
)

type convDef struct {
	name                        string
	n, h, w, ci, co             int
	kh, kw, stride, pad, groups int
}

var cases = []convDef{
	{"standard 3x3 same", 2, 5, 7, 3, 4, 3, 3, 1, 1, 1},
	{"standard 3x3 s2 pad0", 2, 9, 11, 3, 4, 3, 3, 2, 0, 1},
	{"standard 1x1", 2, 5, 7, 3, 4, 1, 1, 1, 0, 1},
	{"depthwise 3x3 same", 2, 5, 7, 4, 4, 3, 3, 1, 1, 4},
	{"depthwise 7x7 same", 1, 9, 9, 6, 6, 7, 7, 1, 3, 6},
}

func fill(t *tensors.Tensor, r *rand.Rand) {
	if err := t.MutableFlatData(func(flat any) {
		f := flat.([]float32)
		for i := range f {
			f[i] = r.Float32()*2 - 1
		}
	}); err != nil {
		panic(err)
	}
}

func flat(t *tensors.Tensor) []float32 {
	var out []float32
	if err := t.ConstFlatData(func(f any) { out = append([]float32(nil), f.([]float32)...) }); err != nil {
		panic(err)
	}
	return out
}

func main() {
	backend, err := gobackend.New("")
	if err != nil {
		panic(err)
	}
	r := rand.New(rand.NewSource(42))
	fmt.Println("gomlx channels-last convolution vs naive loop (random data)")
	for _, d := range cases {
		var kern []float32 // weights generated during graph construction, used by the naive loop
		pad := [][2]int{}
		if d.pad > 0 {
			pad = [][2]int{{d.pad, d.pad}, {d.pad, d.pad}}
		}
		cig := d.ci / d.groups // input channels per group
		exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
			g := x.Graph()
			kt := tensors.FromShape(shapes.Make(dtypes.Float32, d.kh, d.kw, cig, d.co))
			fill(kt, r)
			kern = flat(kt)
			out := graph.Convolve(x, graph.Const(g, kt)).ChannelsAxis(img.ChannelsLast).StridePerAxis(d.stride, d.stride)
			if len(pad) > 0 {
				out = out.PaddingPerDim(pad)
			}
			if d.groups > 1 {
				out = out.ChannelGroupCount(d.groups)
			}
			return out.Done()
		})
		in := tensors.FromShape(shapes.Make(dtypes.Float32, d.n, d.h, d.w, d.ci))
		fill(in, r)
		out := exec.MustCall1(in)
		got := flat(out)
		inF := flat(in)
		oh := (d.h-d.kh+2*d.pad)/d.stride + 1
		ow := (d.w-d.kw+2*d.pad)/d.stride + 1
		want := make([]float32, d.n*oh*ow*d.co)
		cog := d.co / d.groups // output channels per group
		for nn := 0; nn < d.n; nn++ {
			for y := 0; y < oh; y++ {
				for x := 0; x < ow; x++ {
					for co := 0; co < d.co; co++ {
						sum := float32(0)
						for dy := 0; dy < d.kh; dy++ {
							for dx := 0; dx < d.kw; dx++ {
								iy, ix := y*d.stride+dy-d.pad, x*d.stride+dx-d.pad
								if iy < 0 || iy >= d.h || ix < 0 || ix >= d.w {
									continue
								}
								row := (nn*d.h+iy)*d.w + ix
								for ci := 0; ci < cig; ci++ {
									sum += inF[row*d.ci+(co/cog)*cig+ci] * kern[(dy*d.kw+dx)*cig*d.co+ci*d.co+co]
								}
							}
						}
						want[((nn*oh+y)*ow+x)*d.co+co] = sum
					}
				}
			}
		}
		maxDiff, maxAbs := float32(0), float32(0)
		for i := range want {
			if v := want[i]; v < 0 {
				maxAbs = max(maxAbs, -v)
			} else {
				maxAbs = max(maxAbs, v)
			}
			df := want[i] - got[i]
			if df < 0 {
				df = -df
			}
			maxDiff = max(maxDiff, df)
		}
		fmt.Printf("%-18s output %v | elements: want %d got %d | max|diff| %.2e (output magnitude %.1f) | %s\n",
			d.name, out.Shape(), len(want), len(got), maxDiff, maxAbs,
			map[bool]string{true: "pass", false: "mismatch"}[len(want) == len(got) && maxDiff < 1e-3])
		exec.Finalize()
	}
}
