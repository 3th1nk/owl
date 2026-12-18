//go:build goexperiment.simd && go1.27

package main

import (
	"fmt"
	"runtime"
	"simd"
	"sync"
)

// simdAvailable and simdDesc depend on build tags: when compiled with
// GOEXPERIMENT=simd the portable simd implementation is used.
const simdAvailable = true

func simdDesc() string {
	if simd.Emulated() {
		return "(simd is pure Go emulation, not hardware)"
	}
	return fmt.Sprintf("(hardware simd, %d-bit vectors)", simd.VectorBitSize())
}

// dwSIMD is a portable simd implementation of NHWC depthwise convolution.
// Boundary zero padding (ONNX convolution semantics): input is copied into a
// zero-padded buffer so the inner loop is branchless; each vector lane does
// multiply-add. C must be a multiple of the vector width.
func dwSIMD(in, w, out []float32, h, wdt, c, k int) {
	p := k / 2
	lanes := simd.Float32s{}.Len()
	if c%lanes != 0 {
		panic("C is not a multiple of the vector width")
	}
	nv := c / lanes
	wp := wdt + 2*p
	inP := make([]float32, (h+2*p)*wp*c) // test prototype: allocated each call; a production implementation reuses buffers. make zero-fills
	for y := 0; y < h; y++ {
		copy(inP[((y+p)*wp+p)*c:((y+p)*wp+p)*c+wdt*c], in[y*wdt*c:(y+1)*wdt*c])
	}

	workers := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for t := 0; t < workers; t++ {
		wg.Add(1)
		go func(t int) {
			defer wg.Done()
			acc := make([]simd.Float32s, nv)
			for y := t; y < h; y += workers {
				for x := 0; x < wdt; x++ {
					for v := range acc {
						acc[v] = simd.Float32s{}
					}
					for dy := 0; dy < k; dy++ {
						row := ((y+dy)*wp + x) * c
						for dx := 0; dx < k; dx++ {
							wb := (dy*k + dx) * c
							ib := row + dx*c
							for v := 0; v < nv; v++ {
								wv := simd.LoadFloat32s(w[wb+v*lanes : wb+v*lanes+lanes : wb+v*lanes+lanes])
								iv := simd.LoadFloat32s(inP[ib+v*lanes : ib+v*lanes+lanes : ib+v*lanes+lanes])
								acc[v] = iv.MulAdd(wv, acc[v])
							}
						}
					}
					ob := (y*wdt + x) * c
					for v := 0; v < nv; v++ {
						acc[v].Store(out[ob+v*lanes : ob+v*lanes+lanes : ob+v*lanes+lanes])
					}
				}
			}
		}(t)
	}
	wg.Wait()
}
