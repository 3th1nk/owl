# olmOCR-Bench 评测（owl 自跑防回归）

AI2 的 olmOCR-Bench（HF `allenai/olmOCR-bench`）——单页 PDF + 测试用例
的 OCR/文本抽取基准，owl 用作 CI 防回归门。

## 口径

- **语料**：7 类 jsonl + 1403 份单页 PDF（~338MB）。拉取：
  `sh tools/fetch-olmocr-bench.sh`（jsonl 走 hf-mirror，PDF 走
  ModelScope 镜像——本机 CLI 对 huggingface.co 直连不可达；两镜像均为
  官方仓库副本，仓库自带 SHA-256）。校验：`--verify`。
- **评测器**：`cmd/owlbench`——Go 实现的测试判定，语义对齐
  `olmocr/bench/tests.py`（2026-12-15 核对源码）：normalize_text 剥离
  （<br>→空格、粗斜体剥离、空白折叠、NFC、标点 ASCII 化）；present/
  absent 用 partial_ratio 模糊包含（阈值 1−max_diffs/len）；order 用
  before/after 双 near-match（Levenshtein ≤ max_diffs）且序；format 抽
  heading/bold/italic（md + HTML 双形态）后模糊包含；footnote 三形态
  marker（[^m]/<sup>/上标数字）+ 前后文锚定；baseline 非空/空白页上限/
  尾部 ngram 重复（RepeatDetector 移植）/禁用字符集（CJK/Emoji——英文
  语料的幻觉探针）；table 解析 markdown 管道表 + HTML 表格网格做格关
  系模糊判定（目标格/上下左右/表头锚）。
- **刻意偏差**：partial_ratio 原版基于 rapidfuzz（Indel 距离，替换计
  2 分），owlbench 以 Levenshtein 自由起点 DP 等价实现（替换计 1 分）
  ——分数口径以 owl 自身基线为准做回归门，不与官方榜单数字横向比对。
- **math 不实现**：arxiv_math / old_scans_math 两类（共 3385 条）需
  KaTeX 渲染比对，Go 不移植；评分按已实现 5 类平均（headers_footers /
  long_tiny_text / multi_column / old_scans / table_tests，共 3630 条
  测试 / 1095 份 PDF）。CI 工作流同样只跑这 5 类。

## 运行

```bash
sh tools/fetch-olmocr-bench.sh          # 拉语料（断点续传）
GOEXPERIMENT=simd go build -o /tmp/owl ./cmd/owl
GOEXPERIMENT=simd go build -o /tmp/owlbench ./cmd/owlbench
/tmp/owlbench -bench /tmp/olmocr-bench/bench_data -P 4 \
  -sut "/tmp/owl -format md -ocr" -out /tmp/results.json
```

- 断点续跑：抽取结果缓存于 `bench_data/md-cache/<sha8>.md`，重跑跳过；
  SUT 变更时删除该目录。
- `-limit N` 每类限量（CI 冒烟用）；`-category` 选类。

## CI

`.github/workflows/olmocr-bench.yml`：每周一定时 + 手动；语料走
ModelScope 镜像按 jsonl 引用拉取（runner 直连通常可达，不依赖本机）；
SIMD 构建；回归门缺省 0.40（同 workflow_dispatch 的缺省输入；2026-12-16
修正——原为 0.60，与首跑基线 0.421 冲突导致定时触发必红）。

语料清单 `tools/olmocr-bench.sha256`（1410 项 = 1403 份 PDF + 7 份 jsonl，
路径相对**语料根目录**）已入库（2026-12-17），校验命令
`sh tools/fetch-olmocr-bench.sh --verify` 实跑通过；同批修掉拉取脚本的三处
缺陷（PDF 落盘路径双前缀、清单生成漏收 jsonl、校验基准目录错位），并在
仓库根与语料根两处口径下都验证过正常/失败两种用例。

## 基线（2026-12-15 首跑，owl main @ 2026-12-15，SIMD，-format md -ocr）

| 类别 | 通过/总数 | 分数 | 说明 |
|---|---|---|---|
| headers_footers | 122/760 | 0.161 | absent 类：页眉页脚应不出现——owl 家具层抑制覆盖率的直接探针 |
| long_tiny_text | 442/442 | 1.000 | 纯文本层 presence，全过 |
| multi_column | 99/884 | 0.112 | order 类：栏边界阅读序（owl 已知弱项，失败样例即质量信号） |
| old_scans | 307/526 | 0.584 | 扫描件 OCR（present/order/absent 混合） |
| table_tests | 256/1022 | 0.250 | table 类：md 管道表的格关系判定 |
| **总评（5 类平均）** | | **0.421** | math 两类（arxiv_math/old_scans_math，2927+458 条）不计 |

CI 回归门缺省 0.40（略低于基线，防回归不防波动）；基线更新时同步改
workflow 的 gate 输入与此处。

## 已知语义差异（owl 视角）

- multi_column 的 order 测试抓的是**栏边界阅读序**（owl 弱项，与
  OmniDocBench 阅读序 0.2409 的定位一致）——失败样例即质量信号。
- old_scans 为扫描件，owl 走 OCR 路径（SIMD 构建）。
- baseline 的禁用字符集检查对 owl 的 CJK 文档不适用（基准为英文），
  仅英文语料场景生效。
