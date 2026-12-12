//go:build !goexperiment.simd || !go1.27

package main

// 未带 GOEXPERIMENT=simd 编译时没有 simd 实现，程序仍可构建并只跑标量参照。
const simdAvailable = false

func simdDesc() string { return "（未启用 GOEXPERIMENT=simd）" }

func dwSIMD(in, w, out []float32, h, wdt, c, k int) {}
