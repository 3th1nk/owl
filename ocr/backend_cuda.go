//go:build ((linux && (amd64 || arm64)) || (windows && amd64)) && !nocuda

package ocr

// cuda 为可选 GPU 推理后端(纯 Go,经 gomlx/compute-cuda,Apache-2.0)。
// 空白导入即向 compute 注册 "cuda" 后端,经 ocr.WithBackend("cuda")
// 或 WithBackend("cuda:device=0,tf32") 选择;环境要求 NVIDIA GPU
// (sm_75/Turing 起)、驱动(libcuda.so.1/nvcuda.dll)、cuBLAS,cudnn 可选
// (缺失自动回退内置核),详见 docs/design.md 8.3;构建可用 -tags nocuda
// 排除本文件(避开内嵌 PTX 体积)。非支持平台不编译本文件,选择 cuda 报
// 未知后端错误。
import _ "github.com/gomlx/compute-cuda"
