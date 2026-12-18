# 后端 PoC 跑批(compute-cuda)

候选推理后端对 OCR 三模型的标准化探测:构图(算子覆盖)→ 执行 → 对
gobackend 参照的数值对拍 → 延迟,并逐模型探测 `DwGrouped` 两种深度卷积
路径(判定该后端是否需要走分组卷积,即 `build.Options.DwGrouped` 的后端
条件集合)。判定线与 M1 验收同源:数值最大绝对差 ≤ 1e-3。

探测入口是 build tag 门控的测试(`owl_cuda`);compute-cuda 是主模块直接
依赖(`ocr/backend_cuda.go` 在 linux/windows 注册 `"cuda"` 后端,`-tags
nocuda` 可排除),PoC 测试直接用同一依赖。

## 用法

```sh
tools/backend-poc/run.sh cuda-build   # 交叉编译 linux/amd64 二进制,GPU 机器上运行
tools/backend-poc/run.sh cuda-run     # GPU 机器上直接构建运行(需 Go 1.27)
```

模型目录 `OWL_S0B_MODELS`(缺省 `/tmp/owl-ocr-models`,含 det/rec/cls.onnx)。

## compute-cuda

- 纯 Go(`CGO_ENABLED=0`,purego 运行时加载),Apache-2.0,注册名 `"cuda"`。
- 2026-12-17 起 compute-cuda v0.1.10 已为主模块直接依赖(`go.mod`),
  `ocr/backend_cuda.go` 在 linux(amd64/arm64)/windows(amd64) 上空白导入
  即注册,`ocr.WithBackend("cuda")` 直接可用;构建加 `-tags nocuda` 可
  排除(内嵌 PTX 约 22MB,实测 linux/amd64 CLI 二进制 100MB vs 75MB)。
- 运行环境要求:NVIDIA GPU(sm_75/Turing 起有内嵌 PTX)、驱动
  (`libcuda.so.1`/`nvcuda.dll`)、cuBLAS(`libcublas.so.*`,CUDA runtime
  库包提供),cuDNN 可选(仅加速大 2D NHWC 卷积,缺失自动回退)。
- 库目录可用 `GOMLX_CUDA_LIB_DIR` 显式指定;config 例
  `OWL_POC_CUDA_CONFIG="device=0,tf32"`;另支持 `notf32`、`streams=1..8`、
  `nograph`、`nocudnn`。

## 验收清单(结果入 AGENTS.md 台账)

1. 三模型构图:全过 / 哪个算子失败(逐 `DwGrouped` 两路径)。
2. 数值:对 gobackend 参照最大绝对差 ≤ 1e-3。
3. 延迟:det @512×512、rec b1@320、cls b1 的稳态耗时,对同机 gobackend
   参照(Linux 上以 GOEXPERIMENT=simd 构建的 CPU 数字为基准口径)。

## 当前结论(2026-12-18 更新)

- **上游 compute v0.1.45(#114/#115)**:MAC 基准 1D 深度卷积并行、原生 2D
  深度卷积 NHWC/NCHW SIMD 核、NCHW/NCHWc 布局优化、activation arena 等。
  owl 建图器为 NHWC,直接受益为 2D 深度卷积路径(引擎缺省
  `DwGrouped=true`):M4 实测 det 431→358ms、rec 81→76ms、cls 24→19ms、
  公式 encoder 155→151ms,对 1D 展开最大差 ≤1.2e-5;版面模型 421→403ms。
- compute-cuda:2026-12-17 起作为可选后端接入主模块(见上),上游 2026-12-17
  称其 PR #10 已把 Go CUDA 后端置于 onnx:cuda 与 xla:cuda 之前;owl 尚未
  在 NVIDIA 机器上实跑数值/性能验收——`run.sh cuda-build|cuda-run` 与
  `ocr/backend_cuda_test.go` 就绪,待 GPU 机器。
- onnx-gomlx v0.5.45(另一候选,ONNX 直载):**不可用**——det/rec 构图
  失败于 `MaxPool auto_pad=SAME_UPPER`(未实现,panic),cls 失败于 opset 9
  属性式 Slice(只支持 ≥3 输入的新式)。三模型全部不可构图,自研
  解析/建图路线维持。复验程序为 /tmp 临时模块,结论记台账,不入库。
  上游 v0.5.48(2026-12-15)已补 `auto_pad`,opset 9 属性式 Slice 至今未支持。
- go-xla(PJRT/StableHLO,另一候选):2026-12-13 实测 CPU 算子无缺口但
  性能全面慢于 gobackend 且每形状编译 2.3–5.4s,**CPU 不引入**;探测线束
  已于 2026-12-18 删除(tidy 污染源),其 CUDA/ROCm 插件若将来要与
  compute-cuda 同机对拍,从 git 历史恢复本线束的 xla 探测(约 35 行 +
  run.sh 的 `-mod=mod` 临时注入)即可。
