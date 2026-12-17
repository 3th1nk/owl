// Package poclib 为候选推理后端(go-xla、compute-cuda 等)的 PoC 共用跑批:
// 对 OCR 三模型做"构图 → 执行 → 对 gobackend 参照数值 → 延迟"四项探测。
// det/rec/cls 各自再探 DwGrouped 两种深度卷积路径——2D 通用分组卷积
// (compute v0.1.45 起为引擎缺省)与 1D 展开对照路径在该后端的兼容性/耗时。
//
// 参照后端固定 gobackend:同一二进制自包含,不依赖 onnxruntime。darwin 上
// 曾须设 GOMLX_GO_SIMD_SME=false 防参照受 gomlx/compute#108 污染,上游
// v0.1.42 修复后不再需要(旧版本跑参照仍建议设)。判定线:数值最大绝对差
// ≤ 1e-3(与 M1 验收同源)。
//
// 探测入口为本包内 build tag 门控的测试(owl_xla / owl_cuda),不进缺省
// 构建;go-xla 依赖由 tools/backend-poc/run.sh 临时引入并恢复,compute-cuda
// 为主模块直接依赖(ocr/backend_cuda.go 注册)。用法见
// tools/backend-poc/README.md。
package poclib

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// modelSpec 三模型的名义输入形状(逻辑 NCHW,32 倍数,动态维取名义值)。
var modelSpecs = []struct {
	Name string
	Dims []int
}{
	{"det", []int{1, 3, 512, 512}},
	{"rec", []int{1, 3, 48, 320}},
	{"cls", []int{1, 3, 80, 160}},
}

// Logger 探测输出走调用方注入(t.Logf / fmt.Printf)。
type Logger interface {
	Printf(format string, args ...any)
}

// ModelsDir 规范化模型目录:显式传入 > OWL_S0B_MODELS > /tmp/owl-ocr-models。
func ModelsDir(dir string) string {
	if dir != "" {
		return dir
	}
	if v := os.Getenv("OWL_S0B_MODELS"); v != "" {
		return v
	}
	return "/tmp/owl-ocr-models"
}

// Run 在 target 后端上对三模型逐项探测,logger 输出明细。
func Run(logger Logger, target compute.Backend, dir string) {
	ref, err := gobackend.New("")
	if err != nil {
		logger.Printf("参照后端构造失败: %v", err)
		return
	}
	defer ref.Finalize()
	logger.Printf("目标后端: %s", target)
	logger.Printf("参照后端: %s", ref)

	rng := rand.New(rand.NewPCG(1, 2))
	for _, m := range modelSpecs {
		data, err := os.ReadFile(filepath.Join(dir, m.Name+".onnx"))
		if err != nil {
			logger.Printf("%s: 读模型失败: %v", m.Name, err)
			continue
		}
		mm, err := onnx.Parse(data)
		if err != nil {
			logger.Printf("%s: ONNX 解析失败: %v", m.Name, err)
			continue
		}
		n := 1
		for _, d := range m.Dims {
			n *= d
		}
		inData := make([]float32, n)
		for i := range inData {
			inData[i] = rng.Float32()
		}
		// Compile 约定输入为 NHWC 物理布局(逻辑 NCHW 的 H,W,C 换位);
		// 探测只比较参照与目标在同一输入下的输出,数据顺序语义无关。
		phys := []int{m.Dims[0], m.Dims[2], m.Dims[3], m.Dims[1]}
		// 张量一经在某后端上 materialize 即绑定该实例,参照与目标不可共用
		// 同一输入张量——每个后端各自 fresh 一份(同数据)。
		newInput := func() *tensors.Tensor {
			return tensors.FromFlatDataAndDimensions(append([]float32(nil), inData...), phys...)
		}

		// 单模型失败(执行 panic 等)只记录不中断整批。
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Printf("%s: 执行 panic: %v", m.Name, firstLine(fmt.Sprint(r)))
				}
			}()

			in := newInput()
			refC, err := build.Compile(ref, mm, build.Options{BatchSize: 1, InputNCHW: m.Dims})
			if err != nil {
				logger.Printf("%s: 参照构图失败(不应发生): %v", m.Name, err)
				return
			}
			defer refC.Finalize()
			refOut := runOnce(refC, in)
			_, refSteady := timing(refC, in, 3)

			for _, dw := range []bool{false, true} {
				label := fmt.Sprintf("%s DwGrouped=%v", m.Name, dw)
				c, err := build.Compile(target, mm, build.Options{BatchSize: 1, InputNCHW: m.Dims, DwGrouped: dw})
				if err != nil {
					logger.Printf("%s: 构图失败: %v", label, firstLine(err.Error()))
					continue
				}
				ti := newInput() // 目标后端专用输入(与参照张量互不绑定)
				out, first := timing(c, ti, 1)
				_, steady := timing(c, ti, 3)
				diff := maxDiff(out, refOut)
				verdict := "达标(≤1e-3)"
				if diff > 1e-3 {
					verdict = "超差"
				}
				logger.Printf("%s: 数值最大绝对差 %.3g(%s) | 首跑(含编译) %v | 稳态 %v | 参照稳态 %v",
					label, diff, verdict, first.Round(time.Millisecond), steady.Round(time.Millisecond), refSteady.Round(time.Millisecond))
				c.Finalize()
			}
		}()
	}
}

func runOnce(c *build.Compiled, in *tensors.Tensor) []float32 {
	out := c.MustRun(in)
	var f []float32
	if err := out.ConstFlatData(func(v any) { f = v.([]float32) }); err != nil {
		panic(err)
	}
	return append([]float32(nil), f...)
}

// timing 跑 runs 次,返回最后一次的输出与该次耗时(首跑含惰性编译)。
func timing(c *build.Compiled, in *tensors.Tensor, runs int) ([]float32, time.Duration) {
	var out []float32
	var d time.Duration
	for i := 0; i < runs; i++ {
		t1 := time.Now()
		out = runOnce(c, in)
		d = time.Since(t1)
	}
	return out, d
}

func maxDiff(a, b []float32) float64 {
	if len(a) != len(b) {
		return math.Inf(1)
	}
	m := 0.0
	for i := range a {
		if d := math.Abs(float64(a[i]) - float64(b[i])); d > m {
			m = d
		}
	}
	return m
}

// firstLine 取错误首行(构图报错常带多行堆栈式上下文)。
func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}
