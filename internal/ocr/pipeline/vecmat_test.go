package pipeline

// vecMat 分片路径与串行路径的位级一致性：多核分片后每个输出元素的累加
// 顺序若与串行不同，末位舍入差异会让公式 token 序列与 ort 对拍漂移。
// 本测试锁死"逐位相同"这一约束。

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
			// 分片路径：两段区间写回同一输出（out/bias 传全量，区间用绝对下标）
			half := outN / 2
			vecMatRange(x, w, outN, 0, half, bias, got)
			vecMatRange(x, w, outN, half, outN, bias, got)
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("in=%d outN=%d 输出 %d 不一致: 分片 %v vs 串行 %v", in, outN, i, got[i], want[i])
				}
			}
		}
	}
}
