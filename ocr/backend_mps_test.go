package ocr_test

// mps 可选 GPU 后端测试:与 go 后端(gobackend CPU)的识别结果一致性,以及
// mps 路径的执行确定性(无 SME 缺陷,连续 10 轮输出一致)。非 darwin 平台
// 或后端不可用时跳过。须 GOEXPERIMENT=simd 构建(性能核)。

import (
	"math"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func newMPSEngine(t *testing.T) *ocr.Engine {
	t.Helper()
	eng, err := ocr.New(ocr.WithBackend("mps"))
	if err != nil {
		t.Skipf("mps 后端不可用: %v", err)
	}
	t.Cleanup(func() { eng.Close() })
	return eng
}

func TestMPSBackendMatchesCPU(t *testing.T) {
	mEng := newMPSEngine(t)
	cpuEng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New(go): %v", err)
	}
	defer cpuEng.Close()

	w, h := 320, 120
	rgb := syntheticPage(w, h)
	cpuLines, err := cpuEng.RecognizePage(w, h, rgb)
	if err != nil {
		t.Fatalf("go 识别: %v", err)
	}
	if len(cpuLines) == 0 {
		t.Fatal("合成页未检出文本行,测试无效")
	}
	mLines, err := mEng.RecognizePage(w, h, rgb)
	if err != nil {
		t.Fatalf("mps 识别: %v", err)
	}
	if len(mLines) != len(cpuLines) {
		t.Fatalf("行数不一致: mps %d vs go %d", len(mLines), len(cpuLines))
	}
	maxD := 0.0
	for i := range mLines {
		if mLines[i].Text != cpuLines[i].Text {
			t.Errorf("行 %d 文本不一致: mps %q vs go %q", i, mLines[i].Text, cpuLines[i].Text)
		}
		for c := 0; c < 4; c++ {
			for k := 0; k < 2; k++ {
				d := math.Abs(mLines[i].Poly[c][k] - cpuLines[i].Poly[c][k])
				if d > maxD {
					maxD = d
				}
				if d > 0.05 {
					t.Errorf("行 %d 顶点 %d.%d 坐标差超限: %v vs %v", i, c, k, mLines[i].Poly[c][k], cpuLines[i].Poly[c][k])
				}
			}
		}
	}
	t.Logf("mps vs go: %d 行,文本逐行一致,多边形坐标最大差 %g px", len(mLines), maxD)
}

func TestMPSDeterminismRounds(t *testing.T) {
	eng := newMPSEngine(t)
	w, h := 320, 120
	rgb := syntheticPage(w, h)
	var sig0 string
	for round := 1; round <= 10; round++ {
		lines, err := eng.RecognizePage(w, h, rgb)
		if err != nil {
			t.Fatalf("轮 %d: %v", round, err)
		}
		sig := signature(lines)
		if round == 1 {
			if len(lines) == 0 {
				t.Fatal("合成页未检出文本行,测试无效")
			}
			sig0 = sig
			continue
		}
		if sig != sig0 {
			t.Fatalf("轮 %d 输出与轮 1 不一致(mps 执行非确定):\n--- 轮 1 ---\n%s--- 轮 %d ---\n%s", round, sig0, round, sig)
		}
	}
}
