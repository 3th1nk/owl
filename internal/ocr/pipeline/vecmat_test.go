package pipeline

// Bit-level consistency between the vecMat sharded and serial paths: if each
// output element's accumulation order differs after multi-core sharding,
// last-bit rounding differences make formula token sequences drift against ort
// cross-check. This test locks in the "bit-identical" constraint.

import (
	"math/rand"
	"testing"
)

func TestVecMatRangeMatchesVecMat(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for _, in := range []int{7, 64, 512} {
		for _, outN := range []int{100, 2048, 50000} {
			w := make([]float32, in*outN)
			for i := range w {
				w[i] = rng.Float32()*2 - 1
			}
			x := make([]float32, in)
			for i := range x {
				x[i] = rng.Float32()*2 - 1
			}
			bias := make([]float32, outN)
			for i := range bias {
				bias[i] = rng.Float32()
			}
			got := make([]float32, outN)
			want := make([]float32, outN)
			vecMat(x, w, bias, want)
			// sharded path: two ranges write back to the same output (out/bias passed in full, ranges use absolute indices)
			half := outN / 2
			vecMatRange(x, w, outN, 0, half, bias, got)
			vecMatRange(x, w, outN, half, outN, bias, got)
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("in=%d outN=%d output %d mismatch: sharded %v vs serial %v", in, outN, i, got[i], want[i])
				}
			}
		}
	}
}
