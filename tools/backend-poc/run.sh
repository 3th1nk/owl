#!/bin/sh
# compute-cuda 后端 PoC 跑批编排。
#
# 探测是 tools/backend-poc/poclib 内 build tag 门控的测试(owl_cuda);
# compute-cuda 已是主模块直接依赖(ocr/backend_cuda.go 注册 "cuda" 后端,
# -tags nocuda 可排除),直接构建即可。
#
# 用法:
#   tools/backend-poc/run.sh cuda-build   # 交叉编译 linux/amd64 测试二进制,
#                                         # 拷到 NVIDIA GPU 机器上运行
#   tools/backend-poc/run.sh cuda-run     # 在 GPU 机器上直接构建并运行(需 Go 1.27)
#
# 环境变量:
#   OWL_S0B_MODELS        模型目录(det/rec/cls.onnx;缺省 /tmp/owl-ocr-models)
#   OWL_POC_CUDA_CONFIG   cuda 后端 config 串(如 "device=0,tf32";缺省空)

set -e
cd "$(dirname "$0")/../.."
MODELS="${OWL_S0B_MODELS:-/tmp/owl-ocr-models}"

case "$1" in
cuda-build)
	GOEXPERIMENT=simd GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	echo "产物 /tmp/owl-cuda-poc.test(linux/amd64,CGO_ENABLED=0)。拷到 GPU 机器后:"
	echo "  OWL_S0B_MODELS=<模型目录> ./owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v"
	;;
cuda-run)
	GOEXPERIMENT=simd CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	OWL_S0B_MODELS="$MODELS" /tmp/owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v
	;;
*)
	echo "用法: run.sh cuda-build | cuda-run"
	exit 2
	;;
esac
