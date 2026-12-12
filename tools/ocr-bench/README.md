# OCR 引擎可行性基准（S0-b 入场探测）

对标 PaddleOCR 官方 PP-OCRv6（检测 / 识别 / 方向分类三个模型）的纯 Go 推理可行性实测工具。
本目录只做度量，不含任何解析逻辑；测得的数字与结论记在 `AGENTS.md`「调研环境备注」。

## 前提

- **本目录是独立的 Go 模块**（`go 1.27`，依赖 gomlx）。主模块是 `go 1.24` 且尚未依赖
  gomlx，所以主模块的 `./...` 不包含这里；主模块升到 Go 1.27 并引入 gomlx 后可并入。
  CI 的 `gofmt -l .` 仍会扫到这里的 Go 文件，改完要格式化；`go vet ./...` 需在本目录内另跑。
- **SIMD 靠构建标志开启**：gomlx 的 SIMD 核以 `GOEXPERIMENT=simd` 门控，不设会被静默
  编译掉，没有任何告警，慢一到两个数量级。下文 Go 侧数字除注明外，都是
  `GOEXPERIMENT=simd` 加 channels-last 布局的结果。
- Python 脚本需要 `onnxruntime` 与 `numpy`。
- 模型取自 ModelScope `RapidAI/RapidOCR` 的 `onnx/` 目录，保持原文件名：
  `bash fetch_models.sh <目录>`。

## Go 侧

| 程序 | 量什么 | 台账对应 |
|---|---|---|
| `conv` | 同一组卷积形状在 NCHW 与 channels-last 两种布局下的速度 | 卷积核实测 |
| `convprof` | channels-last 卷积实际调用的 SIMD 核名 | 卷积核实测（M4 走 SME 核的说明） |
| `dwconv` | 自写深度卷积核原型：标量参照对可移植 `simd` 实现，含数值比对 | 自写深度卷积核原型 |
| `chain` | 39 层串行 1×1 卷积的逐算子开销，对照同运算量的单个大卷积 | Go 侧对照 ③ |
| `convcheck` | 卷积建图方式对朴素循环的数值校验 | Go 侧对照 ① |
| `synctest` | 执行是否同步返回：单次计时对循环均值 | Go 侧对照 ① |
| `bigcheck` | 大尺寸 1×1 卷积落盘，交 `bigcheck.py` 用 numpy 比对 | Go 侧对照 ① |

一键跑（A 至 I 各段，Apple M4 上实测约 3 分钟；二进制与 profile 写临时目录，不落在仓库里）：

```sh
bash run_go.sh
```

单个程序：`GOEXPERIMENT=simd go run ./chain [GOMAXPROCS]`。`bigcheck` 不在一键脚本里
（需要 Python），单独跑：

```sh
d=$(mktemp -d)
GOEXPERIMENT=simd go run ./bigcheck "$d" && python3 bigcheck.py "$d"
rm -rf "$d"
```

## onnxruntime 侧（同机参照）

| 脚本 | 量什么 | 台账对应 |
|---|---|---|
| `ort_bench.py <模型目录>` | 整模型的全核与单线程延迟 | onnxruntime 同口径基线 |
| `ort_profile.py <模型文件> <输入形状> [线程数]` | 按算子类别的耗时分解与有效算力 | onnxruntime 逐算子耗时分解 |
| `lower_ir.py <源目录> <目标目录> <IR 版本>` | 生成只降 IR 版本的模型副本，供旧版运行时加载 | 同上（版本约束一段） |
| `lower_ir_check.py <原目录> <副本目录>` | 验证副本通过检查器且输出逐位一致 | 同上 |

例：`python3 ort_profile.py <模型目录>/PP-OCRv6_det_small.onnx 1,3,1248,1760`。

## 在测试机上建环境

四个脚本的目录参数都必填，文件全部落在该目录内，不改系统环境，删除目录即清理。
脚本需先拷到目标机器（例如整个 `tools/ocr-bench` 目录）。

| 脚本 | 准备什么 |
|---|---|
| `setup_go.sh <目录>` | 隔离的 Go 工具链（linux-amd64），生成 `<目录>/env.sh`；跑 Go 侧基准前先 `source` 它 |
| `fetch_models.sh <目录>` | 从 ModelScope 下载 5 个模型 |
| `ort_env.sh <目录> [Python 版本]` | 用系统 Python 装 onnxruntime 1.16.3（不经 pip）并下载模型、生成降 IR 版本的副本；适合 glibc 2.17 这类装不了新版的旧机器，系统 Python 为 3.7 时装 1.14.1 |
| `ort_env_new.sh <目录>` | 用 Miniforge 装独立 Python 与当前版 onnxruntime，并下载模型；要求 glibc ≥ 2.28 |

两个 `ort_env` 脚本准备好后只打印运行命令，不直接跑基准（整模型基线在慢机器上要十分钟）。
