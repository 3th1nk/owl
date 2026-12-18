// Correctness evidence for large 1x1 convolution: dump random input, weights,
// and gomlx output to disk for element-wise comparison by numpy (see
// bigcheck.py alongside). A timing-only benchmark that ignores results can
// overstate throughput if output is under-computed at large sizes.
// Usage: go run ./bigcheck <output-dir>
package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"

	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/compute/shapes"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	img "github.com/gomlx/gomlx/core/tensors/images"
	"github.com/gomlx/gomlx/ml/model"
)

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

// dump writes data as little-endian float32 bytes for numpy to read.
func dump(dir, name string, data []float32) {
	buf := make([]byte, 4*len(data))
	for i, v := range data {
		bits := math.Float32bits(v)
		buf[4*i], buf[4*i+1], buf[4*i+2], buf[4*i+3] = byte(bits), byte(bits>>8), byte(bits>>16), byte(bits>>24)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf, 0o644); err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("usage: bigcheck <output-dir>")
	}
	dir := os.Args[1]
	r := rand.New(rand.NewSource(7))
	backend, err := gobackend.New("")
	if err != nil {
		panic(err)
	}
	for _, c := range [][4]int{{6, 12, 160, 1200}, {6, 12, 160, 380}} {
		n, h, w, ch := c[0], c[1], c[2], c[3]
		kt := tensors.FromShape(shapes.Make(dtypes.Float32, 1, 1, ch, ch))
		fill(kt, r)
		in := tensors.FromShape(shapes.Make(dtypes.Float32, n, h, w, ch))
		fill(in, r)
		exec := model.MustNewExec(backend, model.NewStore(), func(scope *model.Scope, x *graph.Node) *graph.Node {
			return graph.Convolve(x, graph.Const(x.Graph(), kt)).ChannelsAxis(img.ChannelsLast).Done()
		})
		out := exec.MustCall1(in)
		tag := fmt.Sprintf("n%d_h%d_w%d_c%d", n, h, w, ch)
		dump(dir, "in_"+tag+".f32", flat(in))
		dump(dir, "k_"+tag+".f32", flat(kt))
		dump(dir, "out_"+tag+".f32", flat(out))
		fmt.Println(tag, out.Shape())
		exec.Finalize()
	}
}
