//go:build goexperiment.simd && go1.27

package main

import (
	"fmt"
	"runtime"
	"simd"
	"sync"
)

// simdAvailable 与 simdDesc 由构建标签决定：带 GOEXPERIMENT=simd 编译时为可移植 simd 实现。
const simdAvailable = true

func simdDesc() string {
	if simd.Emulated() {
		return "（simd 为纯 Go 模拟，非硬件）"
	}
	return fmt.Sprintf("（硬件 simd，%d 位向量）", simd.VectorBitSize())
}

// dwSIMD 为 NHWC 深度卷积的可移植 simd 实现。边界补零（ONNX 卷积语义）：输入拷进
// 带零填充的缓冲区，内层循环无分支；每个向量通道做 乘加。C 须为向量宽度的整数倍。
func dwSIMD(in, w, out []float32, h, wdt, c, k int) {
	p := k / 2
	lanes := simd.Float32s{}.Len()
	if c%lanes != 0 {
		panic("C 不是向量宽度的整数倍")
	}
	nv := c / lanes
	wp := wdt + 2*p
	inP := make([]float32, (h+2*p)*wp*c) // 测试原型：每次分配；正式实现复用缓冲区。make 已置零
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
