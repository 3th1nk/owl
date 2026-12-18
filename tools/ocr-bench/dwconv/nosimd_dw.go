//go:build !goexperiment.simd || !go1.27

package main

// Built without GOEXPERIMENT=simd there is no simd implementation; the program
// still builds and runs only the scalar reference.
const simdAvailable = false

func simdDesc() string { return "(GOEXPERIMENT=simd not enabled)" }

func dwSIMD(in, w, out []float32, h, wdt, c, k int) {}
