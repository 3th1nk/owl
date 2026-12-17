#!/bin/sh
# 后端 PoC 跑批编排(go-xla / compute-cuda)。
#
# 两个探测都是 tools/backend-poc/poclib 内 build tag 门控的测试。go-xla
# 依赖不进主 go.mod——xla 分支以 -mod=mod 临时引入,构建完成后用 git 恢复
# go.mod/go.sum;compute-cuda 自 2026-12-17 起已为主模块直接依赖
# (ocr/backend_cuda.go 注册 "cuda" 后端,-tags nocuda 可排除)。因此仍要求
# go.mod/go.sum 无未提交改动。
#
# 用法:
#   tools/backend-poc/run.sh xla          # 本机构建并运行 xla 探测
#                                         # (首次无插件时会 auto-install 下载
#                                         #  CPU PJRT 插件;网络不稳见 README)
#   tools/backend-poc/run.sh cuda-build   # 交叉编译 linux/amd64 测试二进制,
#                                         # 拷到 NVIDIA GPU 机器上运行
#   tools/backend-poc/run.sh cuda-run     # 在 GPU 机器上直接构建并运行(需 Go 1.27)
#
# 环境变量:
#   OWL_S0B_MODELS        模型目录(det/rec/cls.onnx;缺省 /tmp/owl-ocr-models)
#   OWL_POC_XLA_CONFIG    xla 后端 config 串(如 "cpu,shared_buffers";缺省空)
#   OWL_POC_CUDA_CONFIG   cuda 后端 config 串(如 "device=0,tf32";缺省空)

set -e
cd "$(dirname "$0")/../.."
export GOSUMDB=off GOFLAGS=-mod=mod
MODELS="${OWL_S0B_MODELS:-/tmp/owl-ocr-models}"

guard() {
	git diff --quiet -- go.mod go.sum || {
		echo "go.mod/go.sum 有未提交改动,先提交或暂存再跑 PoC"
		exit 1
	}
}

case "$1" in
xla)
	guard
	GOEXPERIMENT=simd go test -tags owl_xla -c -o /tmp/poc-xla.test ./tools/backend-poc/poclib
	git checkout -- go.mod go.sum
	# 离线机器防 auto-install 触发下载(SME 变量自 compute v0.1.42 修复 #108 后不再需要,
	# 若用旧版本 compute 跑参照需自行加 GOMLX_GO_SIMD_SME=false)。
	GOMLX_NO_AUTO_INSTALL="${GOMLX_NO_AUTO_INSTALL:-0}" \
		OWL_S0B_MODELS="$MODELS" /tmp/poc-xla.test -test.run TestBackendPOCXLA -test.v
	;;
cuda-build)
	guard
	GOEXPERIMENT=simd GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	git checkout -- go.mod go.sum
	echo "产物 /tmp/owl-cuda-poc.test(linux/amd64,CGO_ENABLED=0)。拷到 GPU 机器后:"
	echo "  OWL_S0B_MODELS=<模型目录> ./owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v"
	;;
cuda-run)
	guard
	GOEXPERIMENT=simd CGO_ENABLED=0 \
		go test -tags owl_cuda -c -o /tmp/owl-cuda-poc.test ./tools/backend-poc/poclib
	git checkout -- go.mod go.sum
	OWL_S0B_MODELS="$MODELS" /tmp/owl-cuda-poc.test -test.run TestBackendPOCCUDA -test.v
	;;
*)
	echo "用法: run.sh xla | cuda-build | cuda-run"
	exit 2
	;;
esac
