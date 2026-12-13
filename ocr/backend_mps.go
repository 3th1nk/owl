//go:build darwin

package ocr

// mps 为可选 GPU 推理后端(Apple MPSGraph/Metal,经 gomlx/go-darwinml,
// Apache-2.0)。空白导入即向 compute 注册 "mps" 后端,经 ocr.WithBackend("mps")
// 选择;与 gobackend CPU 路径完全独立,从根上绕开其 darwin/arm64 的 SME
// 输出不确定缺陷(gomlx/compute#108)。环境要求(macOS 13.3+、Apple
// Silicon、Xcode Command Line Tools)见 docs/design.md 8.3;darwin 无 CGo
// 构建时为 nocgo 桩,选择 mps 时运行时报错;非 darwin 平台不编译本文件,
// 选择 mps 报未知后端错误。
import _ "github.com/gomlx/go-darwinml/compute/mps"
