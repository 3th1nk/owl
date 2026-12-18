// Depthwise convolution prototype benchmark: scalar reference vs portable simd
// implementation (NHWC layout, stride 1, SAME padding).
// Answers "how many GFLOP/s can a hand-written depthwise conv kernel reach on
// production CPUs".
// Usage: go run ./dwconv [GOMAXPROCS]
package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"time"
)

type shape struct {
	name       string
	k, c, h, w int
}

var shapes = []shape{
	{"det 7x7 dw C=96 @312x440", 7, 96, 312, 440},
	{"det 3x3 dw C=96 @312x440", 3, 96, 312, 440},
	{"det 3x3 dw C=24 @624x880", 3, 24, 624, 880},
	{"det 7x7 dw C=192 @156x220", 7, 192, 156, 220},
}

// dwScalar is a per-channel naive implementation used as the correctness
// reference. w layout is [k*k][C].
func dwScalar(in, w, out []float32, h, wdt, c, k int) {
	p := k / 2
	for y := 0; y < h; y++ {
		for x := 0; x < wdt; x++ {
			o := (y*wdt + x) * c
			for dy := -p; dy <= p; dy++ {
				yy := y + dy
				if yy < 0 || yy >= h {
					continue
				}
				for dx := -p; dx <= p; dx++ {
					xx := x + dx
					if xx < 0 || xx >= wdt {
						continue
					}
					base := (yy*wdt + xx) * c
					wb := ((dy+p)*k + (dx + p)) * c
					for ch := 0; ch < c; ch++ {
						out[o+ch] += in[base+ch] * w[wb+ch]
					}
				}
			}
		}
	}
}

func gflop(s shape) float64 {
	return float64(s.h*s.w*s.c*s.k*s.k) * 2 / 1e9
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func main() {
	if len(os.Args) > 1 {
		runtime.GOMAXPROCS(atoi(os.Args[1]))
	}
	fmt.Printf("depthwise convolution prototype (GOMAXPROCS=%d)%s\n", runtime.GOMAXPROCS(0), simdDesc())
	fmt.Printf("%-26s %7s | %12s %9s | %10s %10s | %s\n", "shape", "GFLOP", "scalar ms", "GFLOP/s", "simd ms", "GFLOP/s", "max abs diff")
	for _, s := range shapes {
		in := make([]float32, s.h*s.w*s.c)
		wt := make([]float32, s.k*s.k*s.c)
		r := rand.New(rand.NewPCG(7, 3))
		for i := range in {
			in[i] = r.Float32()*2 - 1
		}
		for i := range wt {
			wt[i] = r.Float32()*2 - 1
		}
		ref := make([]float32, len(in))
		t0 := time.Now()
		dwScalar(in, wt, ref, s.h, s.w, s.c, s.k)
		scalarMs := float64(time.Since(t0).Microseconds()) / 1000

		line := fmt.Sprintf("%-26s %7.3f | %12.1f %9.2f |", s.name, gflop(s), scalarMs, gflop(s)/(scalarMs/1000))
		if simdAvailable {
			got := make([]float32, len(in))
			dwSIMD(in, wt, got, s.h, s.w, s.c, s.k)
			maxDiff := float32(0)
			for i := range ref {
				if d := ref[i] - got[i]; d > maxDiff {
					maxDiff = d
				} else if -d > maxDiff {
					maxDiff = -d
				}
			}
			t1 := time.Now()
			iters := 0
			for time.Since(t1) < 1500*time.Millisecond {
				dwSIMD(in, wt, got, s.h, s.w, s.c, s.k)
				iters++
			}
			simdMs := float64(time.Since(t1).Microseconds()) / 1000 / float64(iters)
			line += fmt.Sprintf(" %10.2f %10.1f | %.2e", simdMs, gflop(s)/(simdMs/1000), maxDiff)
		} else {
			line += " (simd not included in this build)"
		}
		fmt.Println(line)
	}
}
