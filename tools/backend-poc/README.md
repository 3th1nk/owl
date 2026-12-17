# 后端 PoC 跑批(go-xla / compute-cuda)

候选推理后端对 OCR 三模型的标准化探测:构图(算子覆盖)→ 执行 → 对
gobackend 参照的数值对拍 → 延迟,并逐模型探测 `DwGrouped` 两种深度卷积
路径(判定该后端是否需要走分组卷积,即 `build.Options.DwGrouped` 的后端
条件集合)。判定线与 M1 验收同源:数值最大绝对差 ≤ 1e-3。

探测入口是 build tag 门控的测试(`owl_xla`/`owl_cuda`)。go-xla 依赖不进
主 go.mod,由 `run.sh xla` 以 `-mod=mod` 临时引入并恢复;compute-cuda 自
2026-12-17 起已是主依赖(`ocr/backend_cuda.go` 在 linux/windows 注册
`"cuda"` 后端,`-tags nocuda` 可排除),PoC 测试直接用同一依赖。
**要求 go.mod/go.sum 无未提交改动**。

## 用法

```sh
tools/backend-poc/run.sh xla          # 本机(darwin/linux)构建并运行
tools/backend-poc/run.sh cuda-build   # 交叉编译 linux/amd64 二进制,GPU 机器上运行
tools/backend-poc/run.sh cuda-run     # GPU 机器上直接构建运行(需 Go 1.27)
```

模型目录 `OWL_S0B_MODELS`(缺省 `/tmp/owl-ocr-models`,含 det/rec/cls.onnx)。

## go-xla(PJRT/StableHLO)

- `run.sh xla`:首次无插件时经 auto-install 自动下载 CPU PJRT 插件
  (gomlx/pjrt-cpu-binaries,darwin-arm64 约 41MB)。**本机网络对 GitHub
  单大流会在 20–50MB 停滞**,建议手动预装:gh/curl 断点续传下载
  `pjrt_cpu_<platform>.tar.gz` 后解包到缺省库目录
  (macOS `~/Library/Application Support/go-xla/`,Linux `~/.local/lib/go-xla/`),
  再以 `GOMLX_NO_AUTO_INSTALL=1` 运行。
- PJRT 插件按平台取自 gomlx/pjrt-cpu-binaries(CPU)与 pypi 的 Jax 包
  (CUDA/ROCm);CUDA 插件与 compute-cuda 是两条互不依赖的 GPU 路线。
- 与主栈的兼容性:go-xla v0.4.45 require compute v0.1.45,与 owl 钉的
  版本一致,无 MVS 上顶风险(2026-12-17 核对)。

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
4. darwin 上跑 xla 探测曾须 `GOMLX_GO_SIMD_SME=false` 防参照被上游
   #108 污染,compute v0.1.42 修复后不再需要。

## 当前结论(2026-12-17 更新)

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
- **go-xla(xla 后端,PJRT CPU v0.117.2,darwin/arm64):算子无缺口、CPU 无引入价值**——三模型 × `DwGrouped` 两路径共六配置全部构图执行成功(1D 展开与分组卷积都被支持,`DwGrouped` 条件无需为 xla 扩展);数值对 gobackend 参照全部达标(det 9.4e-08、rec 7.9e-05、cls 3e-07)。但 CPU 性能全面慢于 gobackend(同机 M4、SIMD 构建:det 稳态 173–202ms 对 52ms、rec 22–26ms 对 18ms、cls 24–27ms 对 9ms),且编译开销大(det ~3.4s、rec ~5.4s、cls ~2.3s 每形状,对比 gobackend 惰性编译 det ~300ms)——对按尺寸缓存 exec 的多页场景摊销差。CPU 上不引入;价值仅在其 CUDA/ROCm GPU 插件,待与 compute-cuda 同机对拍后再定。
