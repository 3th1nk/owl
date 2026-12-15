// 公式前处理链逐阶段对拍（参照由 tools/gen-formula-ref.py 的同源逻辑落盘）：
// stage1 crop_margin / stage2 短边 resize / stage3 thumbnail / final 归一化
// 灰度输入。门控环境变量：
//
//	OWL_FORMULA_PRE_REF  参照目录（/tmp/fml-pre-ref）
package pipeline

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

func readMeta(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		t.Skipf("无参照 meta: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readRGBBin(t *testing.T, dir, name string, wKey, hKey string) *imops.Image {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Skipf("无参照 %s: %v", name, err)
	}
	meta := readMeta(t, dir)
	iv := func(k string) int { return int(meta[k].(float64)) }
	w, h := iv(wKey), iv(hKey)
	if len(raw) != w*h*3 {
		t.Fatalf("%s 尺寸 %d != %dx%d", name, len(raw), w, h)
	}
	return &imops.Image{W: w, H: h, RGB: raw}
}

func TestFormulaPreprocessReference(t *testing.T) {
	root := os.Getenv("OWL_FORMULA_PRE_REF")
	if root == "" {
		t.Skip("未设 OWL_FORMULA_PRE_REF(参照目录),跳过")
	}
	cases, err := filepath.Glob(filepath.Join(root, "case*"))
	if err != nil || len(cases) == 0 {
		t.Skipf("参照目录无 case: %v", err)
	}
	for _, dir := range cases {
		dir := dir
		t.Run(filepath.Base(dir), func(t *testing.T) {
			src := readRGBBin(t, dir, "stage0.bin", "w", "h")
			want1 := readRGBBin(t, dir, "stage1.bin", "crop_w", "crop_h")
			got1 := formulaCropMargin(src)
			diffPix(t, "crop", got1, want1)

			got2 := formulaResizeShort(got1, FormulaInputSize)
			want2 := readRGBBin(t, dir, "stage2.bin", "rs_w", "rs_h")
			diffPix(t, "resize", got2, want2)

			got3 := formulaThumbnail(got2, FormulaInputSize)
			want3 := readRGBBin(t, dir, "stage3.bin", "th_w", "th_h")
			diffPix(t, "thumbnail", got3, want3)

			got := FormulaPreprocess(src)
			if got == nil {
				t.Fatal("FormulaPreprocess 返回空")
			}
			wantRaw, err := os.ReadFile(filepath.Join(dir, "final.bin"))
			if err != nil {
				t.Skipf("无 final: %v", err)
			}
			if len(got)*4 != len(wantRaw) {
				t.Fatalf("final 元素数 %d != 参照 %d", len(got), len(wantRaw)/4)
			}
			maxD := 0.0
			for i, v := range got {
				w := f32le(wantRaw[i*4:])
				if d := math.Abs(float64(v - w)); d > maxD {
					maxD = d
				}
			}
			if maxD > 1e-4 {
				t.Fatalf("final 最大差 %.3e（>1e-4）", maxD)
			}
			t.Logf("final 最大差 %.3e", maxD)
		})
	}
}

func f32le(b []byte) float32 {
	return math.Float32frombits(uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24)
}

// diffPix 逐像素比较两图，超阈报错并打印首个差异位置。
func diffPix(t *testing.T, stage string, got, want *imops.Image) {
	t.Helper()
	if got.W != want.W || got.H != want.H {
		t.Fatalf("%s 尺寸 %dx%d != 参照 %dx%d", stage, got.W, got.H, want.W, want.H)
	}
	n := 0
	for y := 0; y < got.H; y++ {
		for x := 0; x < got.W; x++ {
			gr, gg, gb := got.At(x, y)
			wr, wg, wb := want.At(x, y)
			if gr != wr || gg != wg || gb != wb {
				if n < 5 {
					t.Logf("%s 首差异 (%d,%d): got (%d,%d,%d) want (%d,%d,%d)",
						stage, x, y, gr, gg, gb, wr, wg, wb)
				}
				n++
			}
		}
	}
	if n > 0 {
		t.Fatalf("%s 差异像素 %d/%d", stage, n, got.W*got.H)
	}
}
