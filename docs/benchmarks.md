# 对拍基线记录

按 design.md 第十章：每次发布记录各层基线分数。本文件记录 PDF 文本层
对 poppler（pdftotext 26.03.0）的首版基线。

## 2026-12-11 · S0-a 首版基线

- **语料**：pdf.js `test/pdfs` 22 个文本型样本（名单见 `tools/fetch-pdf-corpus.sh`，
  拉取自仓库 master 当日版本）
- **命令**：`go run ./cmd/owlcmp /tmp/pdf-corpus/`
- **指标**：trigram 覆盖率 = 参照（poppler）侧字符三元组在 owl 侧
  归一化文本中出现的比例（O(n) 近似；编辑距离精确对拍为后续批次）
- **结果**：均值 48.0%（22 样本）

| 样本 | owl 字符 | poppler 字符 | 覆盖 |
|---|---|---|---|
| Embedded_font.pdf | 1 | 1 | 100.0% |
| ShowText-ShadingPattern.pdf | 165 | 157 | 98.7% |
| annotation-freetext.pdf | 8 | 25 | 52.2% |
| annotation-link-text-popup.pdf | 23 | 21 | 78.9% |
| annotation-text-widget.pdf | 159 | 793 | 23.8% |
| annotation-text-without-popup.pdf | 30 | 0 | — |
| arial_unicode_ab_cidfont.pdf | 4 | 4 | 0.0% |
| arial_unicode_en_cidfont.pdf | 47 | 45 | 0.0% |
| bug1020226.pdf | 解析错误（深度损坏样本，容错路径） | | |
| bug1947248_text.pdf | 18 | 18 | 100.0% |
| chrome-text-selection-markedContent.pdf | 4513 | 4442 | 95.6% |
| cidfont_cmap_overflow.pdf | 12 | 12 | 100.0% |
| complex_ttf_font.pdf | 662 | 521 | 0.0% |
| font_ascent_descent.pdf | 297 | 104 | 0.0% |
| freetext_no_appearance.pdf | 0 | 13 | 0.0% |
| freetexts.pdf | 0 | 159 | 0.0% |
| gradientfill.pdf | 0 | 0 | — |
| issue1002.pdf | 496 | 499 | 96.6% |
| issue10084_reduced.pdf | 7 | 7 | 100.0% |
| issue10175.pdf | 1197 | 1173 | 7.3% |
| issue10301.pdf | 17 | 19 | 35.3% |
| issue10402.pdf | 5 | 5 | 100.0% |
| issue1045.pdf | 13 | 11 | 66.7% |

## 短板归类（下一批修复目标）

1. **注释层文本**（annotation 系列、freetexts）：FreeText 等注释的
   文本位于 /Annots 注释对象，不在页面内容流——owl 尚未提取注释。
2. **嵌入字体解码**（complex_ttf_font、font_ascent_descent、
   arial_unicode）：嵌入 TTF/ CID 字体无 ToUnicode 或解码错乱，
   需要字体 cmap 解析兜底。
3. **解码错乱**（issue10175 覆盖 7.3% 但字符数接近）：待排查字体
   类型与编码路径。
4. 已修复：xref stream 的 /Predictor 12（PNG Up）解码缺失——本批
   补齐 PNG/TIFF 预测器后，annotation 系列 7 个样本的"缺少文档
   目录"错误清零。

## 2026-12-11 · 基线短板修复后

- **修复**：/Encoding 间接引用解引用与 /Differences 差异编码（glyph 名
  → Rune）、ToUnicode 单字节 bfrange 参与简单字体覆盖、Type0 无
  ToUnicode 的 CID 码点回退、/Annots 注释层文本提取（外观流优先）
  并计入纯文本投影（Markdown 仍排除）。
- **均值：59.3%**（48.0% → 59.3%，+11.3pt）

| 样本 | 修复前 | 修复后 | 变化 |
|---|---|---|---|
| annotation-freetext.pdf | 52.2% | 100.0% | 注释提取生效 |
| annotation-text-widget.pdf | 23.8% | 98.9% | widget 外观流文本 |
| freetexts.pdf | 0.0% | 100.0% | 同上 |
| annotation-link-text-popup.pdf | 78.9% | 78.9% | owl 提取更全（36>21） |
| complex_ttf_font.pdf | 0.0% | 26.2% | CID 回退行为对齐（内容本身不可恢复） |
| issue10175.pdf | 7.3% | 7.3% | 定性当时有误，见下方 CFF 批次的更正 |

## 2026-12-11 · 编辑距离精确相似度基线

- **指标升级**：owlcmp 新增编辑距离相似度列（`1 - dist/max(len)`，
  两行滚动数组 Levenshtein，归一化文本截断 50k 字符）；trigram 列保留。
- **均值**：trigram 覆盖 59.1%，编辑距离相似度 **59.8%**（21 样本）。
- 观察相似度高于覆盖的样本（annotation-freetext 52.0% vs trigram 100%
  反之亦然）：两个指标互补——trigram 捕捉字符序列局部重合，编辑距离
  捕捉整体结构；后续以相似度为主口径、trigram 为辅助。

## 2026-12-11 · CFF 内建编码批次

- **修复**：嵌入 Type1C（CFF）字体且无 /Encoding 声明时，解析 CFF
  内建编码作为基准表（Encoding → charset → glyph 名 → Rune），
  优先级链：/Differences → CFF 内建（无 BaseEncoding 时）→ 内置
  Standard/WinAnsi → ToUnicode 覆盖。自定义 Encoding format 0/1 与
  supplemental、charset format 0/1/2、预定义 ISOAdobe 恒等已支持；
  Expert Encoding 与预定义 Expert/ExpertSubset charset 未实现（欠账）。
- **issue10175.pdf 更正与定性**：上批"坏 CFF 字体不可恢复，owl 输出
  更接近真实文本"有误。实测 poppler 输出的同样是错位文本（此前
  7.3% 是两边各错各的巧合低覆盖）；该样本字体的字形轮廓损坏只影响
  渲染，Encoding/charset 表本身可正常解析，文本层"错位"源于字体
  声明 charset=ISOAdobe 恒等而真实字形序是压缩子集序（字体自身
  违例），规范忠实的解码即当前输出，与 poppler 逐字一致。
- **均值**：trigram 覆盖 **63.2%**（59.1% → 63.2%，+4.1pt），编辑
  距离相似度 **63.3%**（59.8% → 63.3%，+3.5pt）。其余样本逐一核对
  无回归（chrome-text-selection 79.4%、freetexts 96.8% 等与本批前
  worktree 对照完全相同，为更早批次的漂移，非本批引入）。

| 样本 | 修复前 | 修复后 | 变化 |
|---|---|---|---|
| issue10175.pdf | 7.3% / 92.7%* | **93.8%** / **92.7%** | 字符数与 poppler 完全一致（1173 = 1173） |

\* 92.7% 为编辑距离相似度列（该批新增），此前的 7.3% 仅 trigram。

## 2026-12-11 · 线性化 xref 容错批

- **修复与定性更正**：annotation-text-widget 断链根因不是"条目错位"，
  而是 visitOne 的 xref stream 路径从全局 trailer 读 /Prev（trailer
  仅首段写入）——第二段起自环、更早的 xref 段永不遍历。该样本为
  线性化原文件 + 增量更新共三段 xref stream，Pages 对象恰在只有末段
  覆盖的区间。修复 /Prev 读当前段字典；顺带把经典表条目从固定
  20 字节窗口改为 token 化（线性化截断条目 / 19 字节条目不再错位）。
- **均值**：trigram 62.0%、相似度 60.6%（**23 样本**；样本数 21→23，
  旧 21 样本逐行核对无一变化，均值变化纯因口径扩大）。

| 样本 | 修复前 | 修复后 | 变化 |
|---|---|---|---|
| annotation-text-widget.pdf | 错误（缺少页树） | 793/793 字符，98.9%/64.2% | 与 poppler 字符数一致 |
| freetext_no_appearance.pdf | 错误（缺少页树） | 1080/13 字符，0.0%/1.2% | 结构可解析；阿拉伯文内容解码错乱（复杂文种字体编码新欠账，owl 提取远多于 poppler 属提取口径差异，如实记录不追平） |
| crypt_filters.pdf | 74/0，0.0% | 同 | 无变化（poppler 提取 0） |
| empty_protected / encrypted-attachment | 错误 | 错误 | 非链断所致，另有原因待查（欠账） |

## 2026-12-11 · 加密容错批

- **修复**：① R6 流/字符串解密空操作（`newEncryptionR6` 未赋值
  `e.cf` + AESV3 误用 UE 零 IV 形态）——AESV3 改走文件密钥 + 前置
  IV + PKCS#，empty_protected 的 Pages 从加密 ObjStm 解出；②
  startxref 值错位样本（encrypted-attachment，写入方缺陷偏 19 字节）
  —— 修复模式从字节流回捞 trailer（`recoverTrailers`）找回 /Root。
  期间重构 decryptBytes 引入的 R2–R4 Identity 回归被 testdata 测试
  当场拦下并修正（见 AGENTS.md 踩坑记录）。
- **样本事实**：encrypted-attachment 密码为 `000000`（pdf.js issue
  #20139 证实，非空密码）；其主文档 /StmF /Identity 明文。规范行为
  变化：空密码现在正确报 `ErrWrongPassword`（此前误报结构损坏）。
- **均值（无密码口径）**：trigram 59.4%、相似度 62.3%（**24 样本**）。
  变化：empty_protected 转正（0/0，双侧无文本）；encrypted-attachment
  仍为错误行但错误语义已正确（缺密码而非结构损坏），带
  `-password 000000` 时 7/7 字符 100%/100%。旧样本逐行无变化。

## 2026-12-11 · 全量语料基线（容错层，design.md 第十章）

- **语料**：pdf.js `test/pdfs` 全集 1127 个 PDF（master 快照 2026-12-11
  手动下载 zip 提取；无 git 元数据，内容以 `tools/pdfjs-corpus.sha256`
  逐文件 SHA-256 固定）。拉取路径：`FULL=1 tools/fetch-pdf-corpus.sh`。
- **命令**：`go run ./cmd/owlcmp -full /tmp/pdf-corpus-full/test/pdfs/`
  （并发 `-P`，单文件看门狗 `-timeout 30`）。
- **结果**：
  - **不崩溃率 96.9%**（owl 解析失败 35/1127），零 panic——批次期间
    修复两处崩溃（页资源缺失时调用 nil 字体解析器、parseNumber 无
    EOF 守卫），并落地页面级故障隔离（pageGlyphs recover 降级空页）；
  - **双侧有文本子集 405 个：trigram 80.5%，相似度 70.8%**；
  - 仅 owl 有文本 35，仅 poppler 有文本 12，双侧无文本 636
    （pdf.js 语料多数为渲染夹具，无文本层属预期）。
- **失败分类（35 个）**：
  - 密码错误 ×12：样本自身设密（auth-event-ef-open、bug1782186、
    encrypted-attachment 等，密码在 pdf.js 测试清单/issue 可考），
    owlcmp 未配逐文件密码，报错行为正确；
  - 解析超时 ×5（TAMReview、bug1795263、images_1bit_grayscale、
    perf_transparency_groups、poppler-90-0-fuzzed）：性能/挂死 bug
    清单，连带发现 owl.Parse 未接入 ctx（G4 缺口，欠账第 1 项）；
  - 结构断链 ×16（缺少页树 ×6、缺少文档目录 ×8、无页面 ×2，
    含 4 个 poppler fuzzed 深度损坏样本）：结构恢复欠账清单；
  - R5 security handler 未支持 ×1（issue21579）；加密字典不可读 ×1
    （PDFBOX-4352-0）。
- **后续**：35 个失败清单按类排批次消化（超时 5 个优先——挂死最伤
  上游使用者）；文本子集一致率随结构修复批次滚动更新。

## 2026-12-11 · 病态解析根治批（全量基线更新）

- **修复**：内容流词法零推进死循环两处（算子位孤立 `]`、`[` 数组内
  孤立定界符）、操作数缓冲上限（maxOperands=100k）、Form 环剪枝
  （activeForms）、parseObject 嵌套上限、objectInStream 链守卫；
  **G4 落地**——ctx 从 Parse 签名真正穿透：OpenWithContext（visitChain/
  objectByNum 检查点）→ 页循环检查点 → interpret.SetContext（Run/
  Do 检查），PDF 路径取消 ctx 返回错误（新语义，测试锁定）。
- **超时样本定性更正**：5 个超时全是病态 bug 而非总量型工作——修复
  后**全部 <1s 完成**；perf_transparency_groups 实为并发跑分下泄漏
  goroutine 抢 CPU 的连带（单独跑 <5s），非自身 bug。
- **全量基线更新**：失败 35 → **30**（超时 ×5 清零），不崩溃率
  96.9% → **97.3%**；双侧有文本子集 405 → 408，trigram 80.3% /
  相似度 70.8%（持平）；零 panic；curated 24 样本 59.4%/62.3% 无
  回归。剩余失败：密码错误 ×12、结构断链 ×16、R5 ×1、加密字典
  不可读 ×1。

## 2026-12-11 · 失败清单消化批（全量基线更新）

- **修复四项机制**（样本级诊断 + pdf.js issue13783/18986 语义对齐）：
  ① 合并修复改"校验后覆盖"——候选完整试解析通过且（既有条目坏
  或 候选物理序更靠后）才覆盖；② 扫描找 Catalog 兜底，触发条件
  升级为 Root→Pages 不可达；③ **ObjStm 表重载**——Root→Pages 不可
  达时用对象流自身 pair 表重建 type-2 条目（ObjStm 表是权威）；
  ④ R5 security handler（单轮 SHA-256，与 R6 唯一差异）与 /CF
  间接引用就地解析。
- **附带性能修复**：ObjStm pair 表惰性缓存（bug1978317 的 65k 对象
  流 O(index) 重复扫描实测 26s → <1s）。
- **全量基线更新**：失败 30 → **23**（不崩溃率 **98.0%**）；文本子
  集 408 保持 80.3%/70.8%；curated 零回归。
- **7 个样本转正**：operator_list_cycle、poppler-742-0-fuzzed 之外
  的 B 类（issue9418、issue22370）、A 类（bug1980958、issue18986）、
  bug1978317、issue21579（R5，密码 pässwört）、PDFBOX-4352-0 外的
  G 类可解部分。剩余 23 失败：密码错误 ×12（行为正确）、深度损坏
  F 类 ×10（定界符全面损毁/草案滤镜/2^64 gen 等，优雅失败达标）、
  加密字典不可读 ×1（`<<` 被 fuzz 损毁）。

## 2026-12-11 · 复杂文种/嵌入字体编码第一批（全量文本质量更新）

- **修复五项**：ToUnicode CMap 解析三缺口（utf16Decode 代理对合并
  ——issue7426 的 bfrange 数组 dst 星光面字符；1 字节 dst；字形名
  dst）、bfrange 递增型多字节 dst 按宽重编码、**FlateDecode 双路
  回退**（zlib 失败退裸 deflate，ArabicCIDTrueType/issue7101 流无
  0x78 头）、解释器字面串转义解码（\ddd 八进制，issue7101）、嵌入
  CMap 流 OneByteIdentityH（1 字节码宽）+ PDF 文本字符串 FE FF BOM
  UTF-16BE 解码、空 CMap 不参与覆盖守卫（issue19802）。
- **12 个低覆盖样本**：均值 2.2%/17.3% → **46.0%/55.5%**；五个大幅
  转正（issue18032 与 issue7101 **100%**、issue7426 **98.6%**、
  issue16500 **96.8%**、issue13242 **82.2%**）。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 80.3% → 86.3%（+6.0pt）、相似度 70.8% → 76.6%（+5.8pt）**。
  定性更正：12 样本无一例主根因是 RTL 视觉序（RTL 从欠账删除）；
  剩余低覆盖主因 = 预定义 CMap 数据表缺失（issue2128r/issue16538）、
  TTF cmap 兜底缺失（complex_ttf_font）、阿拉伯文词序（ArabicCID
  TrueType 残余）、ObjStm 字体字典（issue18059）——已拆入欠账第 1
  项第二批。

## 2026-12-11 · 文本质量第三批 + 多栏递归

- **修复**：① 重叠字形去重（假粗体/阴影双字体逐字形重绘——poppler
  keepSecond 语义：同字符 + 主轴差 <0.1×字号 + 基线差 <0.2×字号 →
  丢弃后一个）；② 控制码（无 ToUnicode）不产出（.notdef 对齐
  poppler）；③ 注释 AP 外观流字形并入页几何流（BBox→/Rect 变换 +
  Form /Matrix 前乘，统一 GroupLines/OrderColumns）——issue16500
  相似度 73.6% → 更高（顺序对齐）；④ 多栏递归（深度封顶 2，保守
  条件）；⑤ Tr 3 口径定论（poppler/pdf.js 均提取不可见文本，owl
  现行为正确）。另 font_ascent_descent 定案 F 类（两侧均乱码——
  字形名 G1-G54 无 Unicode 意义，内容不可恢复）。
- **12 个低覆盖样本**：64.9%/73.4% → **73.3%/79.1%**。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 87.4%、相似度 78.7%**；curated 62.0%/65.7% 稳定。

## 2026-12-11 · 复杂文种第二批：预定义 CMap + RTL（全量文本质量更新）

- **修复**：① **预定义 CMap**——tools/gen-cmaps.py 离线把 Adobe
  cmap-resources（BSD-3）的 4 个 CMap 转成 zlib 压缩内嵌表
  cmaps.bin（GBK-EUC-H/90ms-RKSJ-H code→CID + UniGB/UniJIS-UCS2-H
  反转为 GB1/Japan1 CID→Unicode），运行时 predef.go 二分查找，规范
  9.10.2 两级映射（code→CID→ToUnicode 优先→Ordering 表兜底）；
  backend 读 DescendantFont /CIDSystemInfo/Ordering（text string，
  非 Name）。② **RTL 行反转**——isRTLText 判定（阿拉伯/希伯来区
  过半）→ 整行反转 + U+202B/U+202C 包裹。
- **样本**：issue2128r 0% → **65.0%/69.0%**（"浅谈校长的魅⼒"）、
  issue16538 12.3% → **89.4%/96.2%**（Adobe-Japan1）、
  ArabicCIDTrueType 0% → **71.8%/90.8%**（RTL 反转）。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 407 个，
  **trigram 87.3%、相似度 77.6%**；curated 24 样本
  62.2%/64.4%（注释 UTF-16BE 修复计入）。
- **批次期间插曲**：页级 recover 故障隔离吞下一个调试期 panic
  （临时打印引用了 nil 的 ToUnicode 字段），曾致 bug1146106 输出
  空文本——recover 分支的可观测性教训入 AGENTS.md 踩坑记录。

## 2026-12-11 · 预定义 CMap Ordering 全表（cid2code 数据源）

- **修复**：① Japan1/GB1/CNS1/Korea1 四张 CID→Unicode 从 UniXX-UCS2-H
  反转（不含 supplement 拉丁区，Japan1 CID 1-230 空洞）换为
  cmap-resources 各 collection 的 cid2code.txt 全表（2022 修订）：
  UCS2 列优先、缺格取 UTF16-H 列（8 位连写为 UTF-16 代理对）；多码
  位剔除字形变体区（部首/兼容表意/兼容形式）取首个常规码位——与
  poppler-data 全量对拍残余 0.40%（64392 交集 260 差异，GB1 竖排
  兼容形式、PUA 等处本口径反而更正确）。② 内容流纯空白段（TJ 内
  空格字形独立成段）不再丢弃——词间分隔常态，丢弃致词粘连（poppler
  同保留）。③ Uni 系编码（UniXX-UCS2/UTF16/UTF32）恒等解码，不接
  Ordering 全表（CID=码点，全表会把 Latin 区 CID 解成 Japan1 表值）。
- **样本**：arial_unicode_en_cidfont 0% → **100%/100%**（Ordering=
  Japan1 装 Latin 文本）、mixedfonts 相似度 82.0% → **99.2%**、
  issue8372 50% → **100%**、issue6286 42.6% → **57.4%**（剩余差距
  为行装配分段口径）、issue16538 89.4% → **97.5%**。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 87.4% → 89.8%、相似度 78.7% → 79.8%**。逐样本净提升
  53 个（60 升 7 降；降者定性：希伯来/泰文词间空格 owl 更正确、
  行装配分段口径、1 例噪声）。
- **批次教训**：对 poppler 行为的推断必须先双向语料验证——曾误加
  "ToUnicode miss 不回退 Ordering"（issue5010 证伪，poppler 有
  Ordering 回退）与"bfchar 非升序跳条目"（误杀 5960 条，poppler
  实际全录+后写覆盖），均已回滚。

## 2026-12-11 · TrueType 字体映射批（1 字节码 Type0 + MacRoman）

- **修复**：① **Type0 嵌入 CMap 流码宽判定**——Prince 类生成器用
  1 字节码的 Type0（codespace <00> <XX>、cidrange 恒等线性，
  CMapName 任意），此前仅按 CMapName 后缀认 OneByteIdentityH，
  其余流透传不支持 → 双字节切码全 miss。新增
  EncodingCMapIdentity 读流内容判定（codespace 单宽 + 恒等线性）。
  ② **MacRomanEncoding 表**——simpleRune 新档，0x80-0xFF 全表
  （AGL 数据，NOTICE 第 7 项）。
- **定案（不代码）**：**poppler 对无 ToUnicode 的 CID TrueType 一律
  恒等直通**（Ordering=Identity 无 CID→Unicode 表）——
  ThuluthFeatures 内容流 CID 即 Unicode 值原样输出（0x3b0→ΰ），
  其字体为"GID=Unicode hack"构造，cmap 反查（含 Mac/Symbol 平台
  code 直通）反而偏离 poppler 与正确性，实现后撤销。
- **样本**：bug1019475_1 2.5% → **99.1%/98.6%**（Prince 1 字节码
  + MacRoman 字面串）。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 89.8% → 90.1%、相似度 79.8% → 80.1%**。逐样本净提升
  +4（64 升 7 降，降者为上批已定性项）。
- **批次教训**：变量遮蔽（内层 `ok :=` 覆盖外层判断致分支永不
  生效）+ nil interface 断言（`Resolve()` 返回 nil 时直接
  `.(syntax.Array)` panic）——attachTrueType 首版两处皆中。

## 2026-12-11 · 嵌入 CMap 通用解码批（UTF-8 变长码 + 混合码宽 + FFFD 消除）

- **修复**：① **Uni-Utf8 类变长码**（issue18117 的 Uni-Utf8-H）：
  codespace 覆盖 UTF-8 全编码空间、码流即 UTF-8 字节序列——按
  UTF-8 直接解码（置于 predefUni 之前，Ordering=CNS 的 2 字节
  预定义表对变长码全是错位）。owl 解出全部 CJK 扩展字，poppler
  因损坏 bfchar 丢弃 4 字节序列（owl 更正确）。② **混合码宽嵌入
  CMap**（PerfSansCMap：1 字节 ASCII 段 + 2 字节 0x80xx 段非恒等
  映射）：EncodingCMap 结构按 codespace 最长匹配切分 + cidrange
  映射；回退语义重构 mapCIDsToText——无 Unicode 映射源时 CID 恒
  等直通（对齐 poppler 对 Identity Ordering 的行为）。③ **FFFD
  消除**：MapDouble 对 ToUnicode 未覆盖的 CID 不产出（poppler 同
  跳过；issue5874 的 owl 曾输出 128 个 FFFD 噪声）。
- **样本**：perf_text_cmap_mixed 0.6% → **98.7%/68.6%**、
  issue18117 0.0% → **82.2%/82.1%**、issue5874 0.9% →
  **48.2%/44.8%**（剩余差距为 poppler 的行内 bidi 控制符粒度，
  欠账）、issue2931 0% → 66.7%/90.9%。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 90.1% → 90.7%、相似度 80.1% → 80.6%**。逐样本净
  +11（75 升 7 降，降者为前批已定性项，零新回退）。

## 2026-12-11 · 小批：WinAnsi 0xAD hyphen + 两样本定性

- **修复**：WinAnsiEncoding 0xAD 按规范附录 D 映射 hyphen
  （U+002D），此前误用 CP1252 的 soft hyphen（U+00AD）直通。
  XiaoBiaoSong 相似度 60.3% → 70.3%；全量持平（90.7%/80.6%），
  零新回退。
- **定性（不代码）**：① **XiaoBiaoSong** 两边均为乱码——非嵌入
  TrueType 声明 WinAnsi、内容流实为 GBK 双字节，poppler 同样
  Latin-1 直通（owl 的剩余差距是间距补空格 327 个字符，乱码样本
  追对拍无价值，欠账记录）。② **TAMReview** poppler 独有的 4.9
  万字符是控制/高位字节直通乱码（\x03 ×8057）——poppler 对该
  文档 base14 Custom 未嵌入字体恒等直通，owl 输出才是正确英文
  文本，owl 为正确方、不修（低对拍分源于参照自身乱码）。

## 2026-12-11 · Type 3 字体批（宽度换算 + .notdef + 词界阈值实验）

- **修复**：① Font.AdvanceScale——Type 3 的 /Widths 为 glyph 空间
  单位，推进 = Widths × FontMatrix[0] × 字号（此前按千分位语义差
  FontMatrix 倍率）。② /Differences 显式 /.notdef 不产出（曾输出
  NUL）。③ Type 3 /Widths 0 值条目按缺省宽 500——真实宽度在
  CharProc 的 d0/d1（owl 不执行字形流），0 推进使 X1 不动、行装
  配把 TJ kern 误判为词界。
- **样本**：type3_space_gap 相似度 81.4% → **89.7%**。
- **全量基线更新**：trigram 90.7% → **90.8%**、相似度 80.6% →
  **80.7%**，净 +5（80 升 8 降）。
- **实验与回滚**：french_diacritics（Type3 字母对 + 组间 kern
  3.61pt@10.9 字号 = 0.33×字号）落在词界阈值 0.3×字号内、poppler
  不视作词界——阈值提到 0.36 后该样本 3.6% → 100%，但全量净负
  0.2pt（其余样本丢补空格损失更大），**回滚**，欠账记录（词界
  阈值的上下文相关判定，如按行内字距分布自适应）。

## 2026-12-11 · RTL bidi 重构批 + CID 恒等直通（基线 91.5%/81.2%）

- **修复**：① isRTLText 改按**强方向字符**判定（数字/拉丁为弱方
  向不计入分母）——混合行 עובד:00123 此前数字占多数失判不反转；
  ② bidiLine：视觉序按方向切段（RTL/LTR/中性随邻），段序从右往
  左读，LTR 段包 U+202A/U+202C、行首 RLE 行尾 PDF——对齐 poppler
  的方向 run 嵌入输出；③ CID 恒等回退的低码点直通（poppler 对无
  ToUnicode 的 CID 字体控制字节原样输出，ThuluthFeatures \x03×351
  vs owl 曾输出 420 个 FFFD）。
- **样本**：ArabicCIDTrueType 71.8% → **100%/100%**、issue12705
  11.9% → **57.1%/70.5%**、ThuluthFeatures 31.0% → **47.1%**
  （覆盖 +16pt；相似度 23.0% 为控制字节分布的编辑距离交换，owl
  输出与参照一致）、issue3405r/bug2099432_w/w2 等 0% 样本批量
  转正。
- **全量基线更新**：打开率 98.0% 不变；双侧有文本子集 406 个，
  **trigram 90.8% → 91.5%、相似度 80.7% → 81.2%**。逐样本净
  +25（105 升 9 降；降含 Thuluth 相似度交换与 type3_space_gap
  净改善项）。

## 2026-12-11 · lam-alef 连字定性 + RTL glyph 级重构（基线持平 91.5%/81.2%）

- **用户质询的验证**："Poppler/MuPDF/PDFium/pdf.js 四家 lam-alef
  连字顺序颠倒、PDFBox/Docling 正确"——构造 PDF 实测**poppler 确
  实颠倒**：连字单字形（单 CID，ToUnicode dst=<0644 0623> 逻辑序）
  poppler 输出 0623 0644；双码逻辑序写入同样颠倒。机制：poppler
  对 RTL 行统一做字符级反转，把规范规定为逻辑序的 dst 二次反转
  （ISO 32000 9.10.3）。pdf.js 的 bidi.js 为 UBA 反转实现（机制
  吻合）；MuPDF/PDFium 未实证（机制同类推断）；PDFBox/Docling 的
  dst 直出行为与规范一致。
- **owl 改进**：行反转改 glyph 级（块序反转、glyph 文本保持）+
  方向混合预切（整行单 TJ 串的拆分）+ DecodeEx 的 Logical 标记
  链路（Glyph.Logical）。**连字单字形 dst owl 输出 0644 0623
  规范序（超越 poppler）**。
- **定性（Logical 暂不启用）**：dst 的序无法静态判定——规范形
  态（逻辑序 dst）外，视觉序 dst 的生成器真实存在（Basmala 类
  呈现形连写，poppler 反转后才与参照一致），直出会掉 4 个呈现
  形样本分。DecodeDouble 的 Logical 恒 false 跟随 poppler 口径，
  双模式（dst 序判定）留待后续设计。
- **全量基线**：91.5%/81.2% 持平（ArabicCIDTrueType 100% 保持、
  issue12705 57.1% 保持、lam-alef_lig 构造样本规范序输出）。

## 2026-12-11 · RTL dst 序行为控制（WithRTLDstOrder / -rtl-dst）

- **能力**：`owl.WithRTLDstOrder(RTLDstVisual|RTLDstLogical)` 库选项
  与 `owl -rtl-dst visual|logical` CLI 旗标——单码位 ToUnicode dst
  （lam-alef 连字等）的生成器分歧无法静态判定，行为控制交业务侧：
  缺省 visual 跟随 poppler（对拍口径不变，全量 91.5%/81.2% 实测
  无回退）；logical 跟随 PDFBox/Docling 与 ISO 32000 9.10.3 规范
  （连字 dst 直出，修复颠倒）。链路：options → font.Font.DstLogical
  → DecodeDouble(logicalEnabled) → Glyph.Logical → assemble 反转
  跳过。端到端两模式码点实测验证。
- **工程原则落地**（AGENTS.md 工作约定新增首要条目）：竞品对比为
  首要思路、协议/数据源次之、无法静态判定时行为控制交业务侧。

## 2026-12-11 · Type 1 FontFile 内建编码（TeX 子集收口）

- **修复**：FontFile（裸 PS/PFB）明文段 /Encoding 解析（type1.go）：
  eexec 界取明文段，`256 array` + `dup N /name put` 序列逐条映射；
  StandardEncoding 引用走缺省。此前仅认 FontFile3/Type1C。
  **无需 TeX 布局特例**（此前误判）——子集 /Encoding 本身完整
  （CMMI10 `dup 58 /period put`，period 来源即此，非 TeX 编码表）。
  FromDict 按字体程序头自动探测（`%!PS` → Type 1，否则 CFF）。
- **样本**：issue6231_1（TeX 数学图，dvipdfm 子集）32.5% →
  **98.7%/88.6%**。
- **全量基线更新**：trigram 91.5% → **91.7%**、相似度 81.2% 持平；
  净 +1（106 升 13 降，降者全部为已定性项，零新回退）。

## 2026-12-11 · OOXML curated 档 + SDT 三层穿透

- fetch-ooxml-corpus.sh 两档对齐 fetch-pdf-corpus.sh：缺省 curated
  15 个（每类 5 个代表样本）+ FULL=1 全量。修 trunk 分支 bug
  （首版误写 main，从未实跑全量）。
- **SDT 三层穿透重构**：curated 档现场抓到 Bug54771（tr 直接子级
  sdt 包裹 tc）——readTable 重构为 collectRows/collectCells/
  collectCellContent 递归，tbl/tr/tc 三级任意 sdt 包裹均穿透；
  Bug54771a/b 空输出恢复（'Test'/'Test Subtitle' 等）。
- curated 15 个定性：11 个有文本、3 个优雅失败（图形/SmartArt
  欠账/宏表空 sheets）、1 个部分覆盖。

## 2026-12-11 · 非 PDF 基线首跑（OOXML 成功率 + readability title）

- **语料**：POI test-data 全量 582 个（document 127/slideshow 93/
  spreadsheet 362，拉取脚本 tools/fetch-ooxml-corpus.sh FULL=1）
  + readability test-pages 127 页（拉取脚本
  tools/fetch-readability-pages.sh）。评测脚本
  tools/ooxml-baseline.py 与 tools/readability-baseline.py。
- **OOXML 基线**：解析成功率（含合法空文档）**543/581 = 93.5%**
  （document 99+15+13、slideshow 63+20+10、spreadsheet 312+34+15，
  输出字符量合计 680 万）。38 个失败**全部**为 fuzzer/crash/
  truncated 恶意损坏样本——**正常样本零失败**。
- **readability 基线**：title 对照 **106/124 = 85.5%**（首跑
  17.1% → 修复 HTML 后端不输出 <title> 的缺口后跳升；剩余 18
  miss 为 Dublin Core 等元数据变体页，后续对齐 readability 的
  多源 title 选择逻辑）。正文抽取非空率 124/127（3 页为空文档
  变体）。
- **定性（DoS 防护欠账）**：poc-shared-strings.xlsx——sharedStrings
  单个 1MB 字符串被 1.2 万单元格引用，owl 输出 12.6GB（引用次数
  × 字符串长度的合法放大）。需 XLSX 投影加输出总量守卫（类似
  PDF 病态解析批的 maxOperands），欠账登记。基线统计已剔除该
  样本。
- **工程教训**：基准评测勿用 go run 逐文件调用（每次重新链接
  CLI，12 并发被构建锁串行化，75 分钟未完）；预编译二进制 +
  shell xargs 跑 582 个文件 <1 分钟。ooxml-baseline.py 已改为
  调用 owl-bench 预编译二进制。

## 2026-12-11 · readability title 优先级链 + XLSX 输出守卫（91.7% 持平）

- **HTML 文档标题按 readability.js 优先级链选择**（`1d76bd4`）：
  property 正则全局匹配取首命中（004 空格分隔多值）、name 全串
  锚定、优先级链 jsonld → dc:title → dcterm → og → weibo → meta
  title → twitter → parsely → <title> 带层级分隔符截断。readability
  同源基准 title 命中 **92.7%**（115/124；85.5% → 92.7%，剩余
  9 miss 为 _getArticleTitle 后段细节如 h1 对齐）。
- **XLSX 输出总量守卫**：maxSheetTextChars 64M 字符，超限按行
  裁剪——poc-shared-strings.xlsx DoS（单 1MB 字符串 ×1.2 万引用）
  输出 12.6GB → 66MB。正常样本输出无损（回归全绿）。

## 2026-12-12 · 出口判据核验批：docling / docling-parse 双参照首跑

- **背景**：design.md 第十三章的出口判据此前未按原文验证（P0
  「OmniDocBench 工具链跑通」、P1「与 docling 对应后端在对照集上
  一致」、P2「OmniDocBench 数字版子集对齐 docling-parse」），实际
  口径是 poppler 对拍与解析成功率。本批接入 docling 2.158.0 与
  docling-parse 7.29.1（PyPI 可达）作第二参照；OmniDocBench 的源
  PDF 不在 GitHub 仓库（见 tools/omnidocbench/README.md），仍待取数。
- **工具**：`owlcmp -refdir <参照目录> -ext <扩展名>` 读预生成的
  参照文本，输出新增反向覆盖列（owl 的 trigram 被参照覆盖的
  比例）；`tools/docling-ref.py <pdf|doc>` 生成参照——pdf 模式取
  docling-parse 的阅读序文本行（丢弃不可见渲染模式的行，与
  owl.Text 排除 LayerInvisible 同口径），doc 模式取 docling 轻格式
  后端的纯文本导出（Markdown 表格还原为制表符分隔行）。pdf 模式
  逐文件子进程隔离：docling-parse 在 issue19800.pdf 上原生段错误
  （SIGSEGV），不隔离会拖垮整批。
- **owl vs docling-parse**（pdf.js 全量 1127）：双侧有文本子集 400
  个，trigram 覆盖 **88.3%**、反向覆盖 86.3%、相似度 76.5%（对
  poppler：406 个 91.7%/81.2%）。**打开率 owl 更高**：owl 失败 23
  个（98.0%），docling-parse 失败 32 个（97.2%）——owl 的失败集是
  docling-parse 失败集的真子集，另有 9 个 owl 能开而对方不能
  （Pages-tree-refs、bug1011159、bug1811668_reduced、issue16091、
  issue18986、issue19800、issue4573、issue9418、boundingBox_invalid）。
  docling-parse 的 32 个失败：密码 ×13、结构损坏/加载失败 ×17、
  原生崩溃 ×1、页尺寸缺失 ×1。精选档 24 个：67.5%/66.9%/67.7%。
- **精选档对 poppler 复测**：24 样本实测 **68.1%/70.3%**（反向覆盖
  66.2%），全量 23 失败/406 样本 91.7%/81.2% 逐项复现。台账此前
  沿用的精选档 62.0%/65.7% 是文本质量第三批的旧值；失败分类实测为
  密码错误 ×13、结构类 ×9、加密字典不可读 ×1（bug1250079 现已能
  解析）。
- **owl vs docling 轻格式后端**（P1；POI test-data 582 个 +
  readability 127 页 + Markdown/CSV/TXT 小样本各 1）：

  | 格式 | 双侧有文本 | trigram 覆盖 | 反向覆盖 | 相似度 | docling 自身转换失败 |
  |---|---|---|---|---|---|
  | DOCX | 73/127 | 98.3% | 99.0% | 95.5% | 16 |
  | PPTX | 47/93 | 96.3% | 96.6% | 82.8% | 11 |
  | XLSX/XLSM | 223/362 | 94.0% | 93.0% | 82.8% | 30 |
  | HTML | 125/127 | 87.4% | 98.0% | 75.2% | 0 |
  | Markdown | 1 | 99.8% | 98.9% | 97.9% | 0 |
  | CSV | 1 | 100% | 100% | 100% | 0 |
  | TXT | 1 | 100% | 100% | 100% | 0 |

  同一批 POI 语料上 owl 解析失败 37 个（全部为 zip 已损坏样本；本条
  数字是 XLSX GC 致命错误修复后的值，见下方「修复」），docling 转换
  失败 57 个。DOCX 一行是文本框修复后的数字（修复前
  98.1%/98.9%/95.5%）。
- **定性**（最差清单逐类解剖）：
  - **真实缺口**：① DOCX 编号格式还原——最差三个样本全是编号列表
    （Numbering.docx 52.0%、NumberingWOverrides 63.8%、
    ComplexNumberedLists 78.8%），docling 还原 `1.`/`a.`/`i.`/`1.1.`
    等标签，owl 只输出条目文字；② XLSX 数值格式——docling 按单元
    格格式渲染（`6.2%`、`1-Feb-11`），owl 输出原始值（0.0617）与
    ISO 日期；③ PDF crypt_filters.pdf：两个 Form XObject 内的文本行
    未解出（74/156 字符），docling-parse 可读全。
  - **口径差异（非缺陷）**：列表符号（docling 纯文本加 `- `）、
    合并单元格（docling 逐格重复文本，owl 首格 + 空白格）、PPTX
    备注（owl 计入，docling 不计）与 layout/master 占位文本（docling
    计入，owl 定性不做）、HTML（owl 的 Readability 只取正文，是
    docling 全页转换的子集——反向覆盖 98.0%）。
  - **docling-parse 为错方**：对它零重合的样本里 owl 与 poppler
    一致而它乱码，如 issue8697（owl/poppler："What Operating
    Systems Do"；docling-parse："Ωηατ Οπερατινγ Σψστεµσ ∆ο"）、
    issue14821（"text1 text2…" 对 "瑥硴㌵ 瑥硴㌶…"）、
    perf_text_type3_vector（对 poppler 99.7%）。字体解码正确性仍以
    poppler 为准，docling-parse 用于打开率与内容有无的第二意见。
  - **非缺口**：bug886717（对 docling-parse 24.8%）是目录点线的空白
    表示不同（owl `.......`，poppler/docling `. . . . .`）；
    complex_ttf_font 三家皆乱码。
- **修复**：
  - DOCX 文本框段落独立成块（`8b80338`）——此前文本框各段粘连成
    一段，且只有 `w:drawing` 而无 `mc:Fallback` 的文档文本框文字整体
    丢失。
  - **XLSX 的 GC 致命错误**（`c62625d`）：`Cell` 按值内嵌
    `strings.Builder` 作公式缓冲，`cell` 用完被整体 append 进行切片。
    Builder.Write 用 noescape 技巧写入自指针 `addr=&cell`，逃逸分析
    看不见它，`cell` 留在 goroutine 栈上；副本进堆后带着指向栈的
    指针。GC 收缩栈并释放旧栈后，这些指针指向已回收的内存，下一轮
    GC 标记即 `fatal error: found bad pointer in Go heap`（recover
    兜不住）。改为 ReadSheet 的局部 Builder 后消除。
- **OOXML 成功率更正**：上一节"543/581 = 93.5%，38 个失败全部为
  fuzzer/crash/truncated 恶意损坏样本——正常样本零失败"**不准确**。
  其中有 3 个正常样本因上述 GC 致命错误在 CLI 进程里退出（退出码 2）：
  51710.xlsx、StructuredRefs-lots-with-lookups.xlsx、
  dataValidationTableRange.xlsx（go1.27.5 下 5/5 稳定复现；go1.25.0
  只崩第一个）。漏检原因有两层：对拍工具 owlcmp 是进程内调用没有
  撞上；唯一能撞上的 tools/ooxml-baseline.py 入口传参有误
  （`main(sys.argv[1])` 逐字符遍历路径，首字符 `/` 即从根目录扫
  全盘），从未跑到统计阶段（`2330467` 修复）。修复后实测
  **545/582 = 93.6%**（ok 476 / empty 69 / fail 37），37 个失败全部
  是 zip 已损坏（36 个 fuzzer/crash 命名 + truncated62886.docx、
  deep-data.xlsx）。readability 标题命中复测 115/124 = 92.7%，不变。
- **该崩溃的拦截面**：进程内测试复现不了（压 GC 阈值、GOGC=1、
  关闭内联、禁优化均不触发——它依赖栈增长与 GC 收缩的相对时机），
  `go vet` 的 copylocks 也不报；能拦住的只有经真实 CLI 跑语料的
  `tools/ooxml-baseline.py`。
- **未做**：口径对齐后的"净一致率"未计算（需给 docling 导出加去
  列表符号与合并单元格去重的开关，或 owl 侧提供同口径投影）；HTML
  的正文级保真度仍只有标题命中率与正文非空率（语料的
  expected-metadata.json 不含期望正文）。

## 2026-12-12 · 三缺口收口批：PDF /Crypt、XLSX 数值格式、DOCX 编号

上一节定性出的三个真实缺口本批全部修复（提交 `444613d` / `1b4c40a` /
`3836f5a`）。

### PDF /Crypt 滤镜（444613d）

- `crypt_filters.pdf` 77 → **202 字符**，四处 Form XObject 全部解出；
  docling-parse 为 156——它自己漏了 `/Crypt` 无 `/DecodeParms`（缺省
  Identity）那一路，owl 反超。精选档该样本从 0% 到 **100%/100%**。
- 机制：`/Filter` 含 `/Crypt` 的流不再套用文档缺省 StmF，按
  `/DecodeParms` 对位项的 `/Name` 选 crypt filter（缺省 Identity 即真
  不加密，PDF 2.0 §7.4.10，pdf.js parser.js 同款）；`decodeFilters`
  跳过 `/Crypt` 不再中断滤镜链（其后的 FlateDecode 照常执行）。
- 全量 1127 PDF 前后输出逐字节 diff：仅该样本变化，零其他回归。
- 样本入库 `testdata/pdf/pdf-crypt-filters.pdf`（SHA-256 与语料清单
  一致）并加端到端断言。
- **新欠账**（排查中发现，不在本批范围）：issue19484_1/2.pdf（R=4、
  V=4、`/Length 40` 的短密钥 RC4）owl 报密码错误；pdf.js #19484 证实
  Acrobat 会把短密钥补零到 16 字节（PR #19555），owl 按 `/Length` 派生
  后 /U 校验仍不过（原因未查明）。poppler/qpdf/docling-parse 同样打不
  开，此前台账将其计入"密码错误（行为正确）"不准确，已更正。

### XLSX 数值格式（1b4c40a）

- 新增 `internal/ooxml/xlsx/format.go`：Excel 数字格式码解析与渲染
  （分段、数位占位、恒 3 位千分位分组、% 缩放、千位缩放逗号、货币
  字面量与 `[$…-…]` 标记、科学计数、15 位有效数字的十进制舍入）。
- **渲染范围对齐 docling 保守口径**：仅百分比与货币参与显示变换（不
  渲染会丢语义），普通数字格式（`0.00`、`#,##0`、科学计数）输出原值
  不丢精度——docling 的 Excel 后端有意如此（"leave custom formats as
  str(value)"）；日期时间始终 ISO（换表示法无损）。被缩放/舍入偏离的
  原值留在 `Cell.Raw`（IR 侧 `xlsx.value`）。
- 附带修正：纯时间格式不再带 1900-01-01 前缀（`13:30:00` 而非
  `1900-01-01 13:30:00`）；计时格式 `[h]:mm:ss` 输出总时长（26.5 小时
  是 `26:30:00`，此前输出错误日期）；时刻按秒四舍五入（54071 的
  `23:59:58` → `23:59:59`，与 docling/Excel 一致）。
- POI 语料对拍（318 样本）：均值 84.0%/83.0%/84.2% →
  **84.9%/83.8%/85.1%**，提升 27 个（AverageTaxRates +56.9、
  bug66215/49928 +50、table-sample +18.9、simple-monthly-budget
  +21.2），回归 4 个小样本（bug70146 货币标记细节、123233_charts
  图表小文件）。剩余日期显示式（`1-Feb-11`）维持 ISO 口径不追。
- **Excel 期望值校验**（POI NumberFormatTests / NumberFormatApproxTests
  的"Result (expected)"列，即 Excel 显示结果）：可比对 362 条中 321 条
  一致；余差为 `?` 占位对齐空格的有意去除（owl 不产排版空格）与分数类
  不支持（回退原值）。

### DOCX 编号（3836f5a）

- 新增 `internal/ooxml/docx/numbering.go`：numbering.xml 解析与按
  (numId, ilvl) 计数（start、lvlOverride/startOverride、深层复位、
  `%N` 模板替换），计数格式全集对齐 docling 可见集（含 CJK 计数四式、
  全角、天干/地支/带圈数字）；样式链编号（basedOn + 样式 numPr，
  numId/ilvl 独立就近继承，numId=0 显式清除）；编号标题与正文段落的
  标签并入文本；有序/无序性质变化时另起列表容器（Word 语义）。
- 对拍（POI document 语料 111 样本，同口径 HEAD 前后）：提升 4 个
  **零回归**——Numbering.docx 52.0 → **77.4**（相似度 60.3 → 84.4）、
  ComplexNumberedLists 78.8 → **96.9**（82.3 → 98.0）、
  NumberingWOverrides 63.8 → **69.0**（63.3 → 83.3）、65099 → 100。
  均值 80.7%/82.0%/91.2% → 81.1%/82.0%/91.8%（此口径与上表的
  98.3%/99.0% 子集不同，不可直接对比）。
- **已知口径差异**：docling 对纯十进制模板（lvlText=`%1`）补尾点
  （`1.`），owl 按 Word 字面模板输出 `1`（NumberingWOverrides 的余差
  即此）；docling 纯文本导出给无序列表加 `- ` 前缀，owl 的纯文本投影
  不加（Markdown 投影有）。
- POI 全量基线复跑：545/582 = 93.6% 不变（GC 拦截面通过）；双工具链
  （go1.27.5 / go1.25.0）全量测试绿。

## 2026-12-12 · OmniDocBench 工具链 + 取数批

- **评测器跑通**（P0 出口判据"评测工具链跑通"达成）：评测器 main 为
  标准 pip 包 `omnidocbench-eval` 1.6.0（Python 3.10–3.12；pyproject
  钉 lxml 4.9.1 本机编译失败，放宽为轮子版安装）。两档验证：demo
  18 页端到端出分（demo 预测样例：text Edit 0.336 / table TEDS
  81.4 / reading_order 0.224）；v1.6 全量标注 json 前 100 页 + owl
  空预测（text Edit 1.0 / TEDS 0.0——空预测的必然值，证明全格式
  管线在真实标注上规模化运行）。CDM 公式渲染指标需 TeX，已去掉。
- **数据集到手**：openxlab SDK（凭据由仓库所有者提供）下载
  OpenDataLab 的 `/pdfs.zip` 1.27G（1651 个单页 PDF）；PDF 基名与
  标注 `image_path` 基名 1651/1651 一一对应（zip 内中文名为 GBK
  编码，需按 GBK 解名）；取数脚本 tools/fetch-omnidocbench.sh 实跑
  验证（SDK 的 list 处理器漏 import rich.print，脚本内补齐）。
  ModelScope 镜像有标注 json（42MB，v1.6）与页面图但无 PDF。
- **关键事实更正（数据实测推翻此前推断）**：1651 页全部无文本层
  （抽样 poppler pdftotext 24/24 为空；pdfimages 证实每页是单张
  全覆盖图像，2000×1500 rgb 96dpi）——pdfs.zip 即 images 经
  image_to_pdf 转出的产物，**OmniDocBench 是端到端（含 OCR）基准，
  不存在"数字版子集"**。此前把评测器输入格式（Markdown+json，属实）
  延伸成"数字版 PDF 页无需 OCR 即可评"（未见过数据包的推断）有误，
  台账三处已更正。**对 owl 的可评性 = S0-b（OCR）之后**；owl 现状
  全页空预测。owl 预测命名规则：`<GT image_path 基名>.md`。

## 2026-12-12 · 短密钥 RC4 + 嵌套 Form 资源批

清偿欠账"issue19484 短密钥 RC4"（三缺口批排查中发现）。

- **三处加密缺陷**（叠加导致 issue19484_1/2 校验必败）：① `newEncryption`
  对 R3+ 无视 /Length 强制 128 位 → 改为尊重 /Length（缺失按修订
  缺省，封顶 16 字节）；② Algorithm 5 的 /U 校验（checkUserPassword/
  computeUValue）硬编码 EncryptMetadata=true → 与文件密钥共用真实值
  （R4 且 false 时派生链带 FFFFFFFF 后缀，/U 校验同样要带）；
  ③ V=4 且密钥不足 16 字节补零到 16（Acrobat 未文档化行为，
  pdf.js #19555），只影响对象密钥。此前"补零后 /U 仍不过、原因
  未查明"的定性，根因是实验只改了补零、①② 未动。
- **嵌套 Form 资源修复**：issue19484_1 的文本在 Fm0 三层同名 Form
  链（页→27→26→25）。formResolver 此前只用页面级
  /Resources/XObject，嵌套 Do 的同名回落到页面对象（自己）被环
  剪枝误杀。FormProvider 增加**子级 provider**（Form 自己的
  /Resources/XObject 递归构造），runForm 进入换装、退出恢复；
  activeForms 环剪枝从按资源名改为按**对象身份**（同名不同对象是
  合法嵌套；同对象再入才是环，TestFormCycle 语义不变）。
- **效果**：issue19484_1/2 空密码打开（1377/440 字符）——
  poppler/qpdf/docling-parse 至今打不开，owl 超越。全量 1127：
  失败 23 → **21**（不崩溃率 **98.1%**），文本子集 406 → **408**，
  trigram 91.7% → **91.8%**、反向覆盖 81.2% → **90.5%**、相似度
  81.2% → **81.4%**；精选档 68.1%/66.2%/70.3% → **85.0%/80.8%/71.4%**。
- **回归审计**：前后 diff 共 9 文件变化。预期：issue19484_1/2
  （转正）、crypt_filters（此前 /Crypt 批、旧基线混入）。其余 6 个
  未加密文件为嵌套 Form 修复的真实提升，逐一对照 poppler：
  inks 2→23（poppler 24）、issue15629 12→32（35）、issue19800
  13→26（27）、issue19971 5342→5428（5143）、issue5044 14→22
  （22，与 poppler 一致）、perf_transparency_group_stacks 139→1082
  （1302）。
- 样本入库 testdata/pdf/pdf-shortkey-rc4-1/2.pdf（SHA-256 记
  testdata/README.md），backend_pdf_test.go 端到端断言；
  interpret 增 TestNestedSameNameForms（同名链下钻）与
  TestFormSameObjectReentry（同对象再入剪枝）。双工具链测试绿，
  POI 基线 93.6% 不变。

## 2026-12-12 · 十二章强制项 + P1 净一致率批

**设计十二章强制项全部清偿**：

- **Go 原生 fuzz**：三个目标——对象层（FuzzParse）、内容流词法
  （FuzzContent）、CMap 解析（FuzzCMap，对应十二章点名范围；ONNX
  读取待 P4）；`.github/workflows/fuzz.yml` 每日各 300 秒增量模糊，
  崩溃语料随仓库提交。**fuzz 首日即抓到真 panic**：xref 修复扫描的
  peekObjHeader 对 `0.0 0 obj`（Real 形式对象头）直接断言 Int——
  改 toInt 容错，崩溃语料入库为永久回归种子。三目标各 40 秒复跑
  无新崩溃。
- **解压上限**：decodeFilters 接受 Limits（MaxStream，超限截断保留
  前缀），flate/zlib/deflate 走 copyCapped、lzw/runLength 循环内
  封顶；TestDecompressionBomb 锁定（1MB 零膨胀流截断到上限）。
  **顺带发现真缺陷**：decodeFilters 的 switch 从未有 LZWDecode
  分支——lzwDecode 实现与注释自欠账清扫批就在，LZW 流此前按
  "未知滤镜"原样返回；本批接线（earlyChange 缺省 true）。
- **轻格式 context**：Parse 入口立即检查（全部格式），XLSX 每表 /
  DOCX 每块 / PPTX 每页循环边界检查；TestParseContextCancelled
  更新为期望 context.Canceled。

**P1 净一致率**（欠账 1② 清偿；两侧同规则归一化后经 owlcmp 算指标，
实现零漂移）：

| 格式 | 原始口径（C/R/S） | 对齐后（C/R/S） | 子集 |
|---|---|---|---|
| DOCX | 98.3 / 99.0 / 95.5 | **99.4 / 99.2 / 97.9** | 73 |
| PPTX（owl 排除备注） | 96.3 / 96.6 / 82.8 | **98.2 / 98.2 / 89.2** | 47 |
| XLSX | 84.9 / 83.8 / 85.1 | **91.8 / 90.3 / 85.3** | 305 |

对齐规则：去行首列表符号（docling 无序列表加 `- ` 前缀，owl 纯文本
不加）；表格行去空单元格 + 合并连续重复值（docling 合并单元格逐格
重复，owl 左上格持值）。口径说明：对齐样本集与原始不完全一致
（owlcmp -dump 跳过 owl 解析失败样本；空导出在 txt 重解析时计入
owl 解析失败，非真实解析失败）；未对齐残余 = HTML 正文口径、PPTX
占位文本（docling 计入）、列表编号细节。工具：owlcmp `-dump`/
`-no-notes` + tools/p1-align.py。P1 判定依据已齐，待仓库所有者判定。

## 2026-12-13 · Tagged PDF 结构树标题批次首跑

**管线**：LibreOffice 26.8.3 把 Apache POI test-data 的 127 个 docx
转换为 tagged PDF（111 个可转换，全部带结构树；书签仅来自 Heading
样式，21 个有书签），加 Microsoft Edge headless 打印的 H1–H6 富标题
HTML（书签由源 HTML 结构注入作真值）与 typst 0.15.1 编译的 H1–H6
文档（缺省编译即 tagged + 书签双全）。生成脚本
tools/fetch-tagged-corpus.sh；真值 tools/outline_gt.py（书签树）、
预测 tools/headings、指标 tools/outline_eval.py，同 arXiv 书签批次
口径。评测集 21 个文件 / 146 条书签真值（本机 macOS，实测日期
2026-12-13）。

| 口径 | 覆盖率 | 命中条目层级精确一致 | 命中数 |
|---|---|---|---|
| 结构树检出 + 书签校正（**最终策略**） | **69.9%** | **99.0%** | 102/146 |
| 结构树锚定（初版：忠实标签，已废弃） | 69.9% | 77.5% | 102/146 |
| main 基线（启发式 + 书签锚定） | 52.1% | 97.4% | 76/146 |

**策略定夺（2026-12-13，仓库所有者："竞品产物确定是 bug 的按对改写
不照抄"）**：初版策略"锚定生效即跳过书签"忠实转写标签，层级精确一致
率 77.5%，24 处偏差逐条解剖无 owl 缺陷——但其中 bug59058 的 17 条
（LibreOffice 对该 POI docx 的导出**自身矛盾**：书签按 outline 层级
L2–L4，结构树却是 H5×9/H6×8，docx 自定义样式名映射所致）是生成器
bug。LO 的标签层级按样式名数字而非 outline 层级映射，而书签树恰来自
outline 层级（作者在导航窗格所见的意图结构），故书签锚定恢复为照常
运行：同页强匹配的书签深度校正标签层级（Word/Acrobat 类两源一致的
导出为 no-op；无书签的 tagged 文档保持结构树层级）。校正后 bug59058
层级 0%→100%、drawing 94.4%→100%，唯一残差 bug65649 'ОС'（双字符
标题的同名书签消费噪声）。基线的 97.4% 仍是同义反复（预测锚定在书
签上），仅作参照——最终策略在覆盖与层级两轴上均超过它。

**剩余未命中（44 条）定性**：

- **bug65738（3 条全 miss）**：标题在嵌套表格内（POI 测试文档故意
  构造），表格消耗的行不参与标题分类——既定边界。
- **form_footnotes（8 条全 miss）**：签证表单布局，书签把表单字段
  行当标题，真值本身弱。
- **bug65649（31 条）**：俄文合同正文，标题多在表格/表单布局内，
  同上边界。
- 其余若干：GT 注入错误（已修正）、原文拼写错误（"Effeects"）等。

**亮点**：18/21 文件覆盖率 100%（最终策略下 16 个文件层级一致率
100%）；两个 H1–H6 全六档样本（Edge、typst）全部逐条精确恢复——超出启发式
maxLevels=3 档的能力上限。

**零回归**：pdf.js 全量语料 1127 文件 owlcmp 文本逐字节 diff,
1105/1106 文件一致；唯一变化 poppler-90-0-fuzzed.pdf（fuzz 损坏
样本,垃圾文本重组,两侧均乱码）——`isRegularContent` 增排 `>`
分界符（ISO 32000 Table 2,字典内 /Name>> 相邻名字收口）的连带,
汇总指标不变（21 失败 / 91.8% / 90.5% / 81.4%）。策略修正（书签
校正恢复）门控于 markLevels 非 nil：全量语料仅
structure_form_xobject_mcid.pdf 有结构树且无书签（书签锚定空转）,
该文件新旧文本逐位一致（实测）,其余 1126 文件代码路径与改前相同。

**精确率侧说明**：本口径只算召回侧（outline_eval 无精确率指标）。
结构树检出带来标题行总数 main 197 → 255：+27 条对应真值命中，其余
为折行标题续行补齐（drawing 的跨行标题第二行，受益侧）与生成器
标签噪声（LO 把整段正文段落标成 H1/H3，如 drawing 的整段新闻正文、
heading123 的整段 lorem ipsum 被标 H3——heading123 新旧行数相同，
该噪声启发式路径本来就有）。书签校正解决的是**既有标题行的层级**
精度，不削减标签噪声行；精确率量化（对拍参照或人工标注子集）后再
评估是否引入标签质量启发式。

## 2026-12-13 · 结构树列表/表格语义批

**管线**：syntax.StructTree 扩展为三语义产出（Headings/Lists/Tables），
列表上下文 /L//LI//Lbl//LBody（Item 条目身份/ListNumbering 有序性）、
表格 /Table//TR//TH//TD + RowSpan/ColSpan；装配 ApplyStructLists
（同条目折行合并）；backend 结构树表格提取（1×1 布局表降级、全空行
过滤、跨度占位网格、阅读序插入）+ 行认领排除。

| 口径 | 旧（线框/启发式） | 新（结构树） |
|---|---|---|
| LO 语料表格数 | 153 | **203**（含全部无边框表；drawing 0→6） |
| LO 语料列表项 | 63 | **182**（同 /LI 折行条目合并；bug65649 78 个 /LI 全落位） |
| bug65649 表格行 | — | 29332→**2543**（空行脚手架过滤后） |

**与标题口径的联动**：覆盖率 70.5%→61.6%、层级精确一致 99.0%→97.8%。
构成：bug65649 表内标签行被结构表格消费（−10 GT 命中）——标签语义
=表格内容、书签语义=标题的冲突点，**待所有者定夺**；drawing +3 来自
1×1 布局表降级回流（正文重新可被书签升格）。

**全量回归（含方法论更正）**：字节扫描 grep StructTreeRoot 判定
tagged 漏掉了压缩 ObjStm 里的结构树——全量语料 tagged 实为 11 个
（非此前认定的 1 个）。干净 dump diff：1095/1106 逐字节一致，11 个
变化全为 tagged 文件（本批特性）：160F-2019 +5.3pt、chrome-text
+3.0pt、prefilled_f1040 −1.4pt、其余持平（bug2014080 曾因表格投影
先于正文 −51pt，阅读序插入后恢复持平）。汇总指标
**21 失败 / 91.8% / 90.5% / 81.5%**——较基线 81.4% 反升 0.1pt。

**TD 内嵌 H（同日补齐，所有者确认）**：标签树在单元格内嵌 H 元素
（Word 语义"单元格里的标题段落"，真实 Word 系导出常见）时升为标题
节点且该行不进格——标题与表格内容不重复成块。prefilled_f1040（IRS
税表）实测表头行回到正确阅读位、相似度 53.6→55.0（回到本批之前基
线），其余语料逐字节一致；纯 TD 标签行维持表格内容，与 pdf.js/
Acrobat/docling 共识一致。

## 2026-12-13 · 词界空格批（两段式词界模型）

**模型**（对齐 poppler TextOutputDev 的 addChar + TextLine::coalesce，
常数原样移植）：第一段按 0.1×字号切原始词段（负重叠 −0.2×字号同
切）；第二段行级自适应回并——全单字符子词行阈值 = 1.3×行内最小正
间隙（封顶 0.4×字号），含多字符子词行阈值 = 0.03×字号。替换旧的
0.3×字号单一静态阈值。**动机实测**：RelatedWork 边界 gap/size=0.250
（arXiv 2612.16742）旧阈值漏切、french_diacritics 均匀 0.331 旧阈值
误切，单一阈值两不兼顾；pdftotext `-bbox` 词边界直接对照。

**数字**（owlcmp 全量，poppler 26.03 参照）：trigram 91.8→**93.7**、
反向覆盖 90.5→**92.5**、相似度 81.5→**82.4**、文本子集 408→**410**；
110 文件文本变化（73 升 / 9 降 / 28 平）。代表样本：french_diacritics
52.6→**100**、issue18768 词界家族三变体→**100**×3、bug2025674
85.2→100、issue6961 84.6→100、issue19954_reduced 71.4→100。9 降清单
（均 ≤−0.7，除首两项）：vertical-text-selection −6.4（行聚类混排拉丁
与竖排日文段，行装配粒度欠账的产物）、issue18768_word_spaces −3.8
（单字符间隙构造与 pdftotext 取舍出入）、pdfjs_wikipedia −0.7、
issue10175 −0.6（字宽幻影间隙，X1 偏大误触发 0.1 切分）、其余 ≤−0.3。

**标题口径三线全正向**：

| 语料 | 覆盖率 | 命中条目层级精确一致 |
|---|---|---|
| arXiv 150 篇/3065 真值 | 57.5% → **66.6%** | 85.0% → **97.4%** |
| LO tagged 语料/146 真值 | 61.6% → **67.8%** | 97.8% → 98.0% |
| pdf.js GT/144 真值 | 51.4%（持平） | 93.2%（持平） |

arXiv 的跳升来自书签文本匹配被词界修复打通；与 MinerU 的覆盖率差距
1.48 倍→**1.28 倍**（层级维度早已反超：MinerU 层级一致 37.4%）。

**过程记录**：CJK 豁免（vertical-text-selection 的混排行修复）试验
后撤销——0.4×字号封顶天然兜住 issue8424 韩文 jamo 表（56pt 列间隙
保空格）与均匀字距回并，豁免反而破坏它；该文件的 −6.4 是行聚类混排
的行装配粒度问题，非词界模型问题。

## 2026-12-13 · 结构树尾部批（孤儿元素 / ActualText / Alt / 跨页续表）

四项清偿（详见 AGENTS.md 同名批次条目）：ParentTree 数字树枚举兜底
未挂 /K 树的孤儿元素（MuPDF 校验器提示的常见缺陷）；/ActualText 替
换文本进文本层（首字形承载、几何保留）；/Alt 替代文本按正文输出
（`pdf.part=alt`，LO 语料实测 33 节点）；结构树表格行按字形所在页
拆段（跨页续表）。RowSpan 真实语料首次过验证（bug57031 SAS 输出
249 行表格干净提取，bug65649 同含 /RowSpan）。

测试：TestPDFStructTail（孤儿 H1 / ActualText 替换 / Alt 投影）+
TestPDFStructCrossPageTable（三行跨两页拆 1+2 段）全绿。LO 标题口径
无回归（67.8% / 98.0%）。

终版汇总（冗余过滤后）：21 失败 / trigram **93.7** / 反向 **92.0** /
相似度 **81.9**——较词界空格批（93.7/92.5/82.4）的 −0.5（反向/相似
度）全部来自真加法 Alt（pdftotext 不提取 Alt，加法内容与相似度机械
互斥）；trigram 覆盖不受影响。Alt 取舍待所有者定夺（见 AGENTS.md
尾部批条目）。

**Alt 取舍（所有者定夺 ①+④）**：Alt 缺省开 + 装饰性过滤（同文 ≥2
整组弃用，smaskdim 41.2→56.8）；开关 `owl.WithAltText(bool)` /
CLI `-alt`（缺省开，双向实测）。

## 2026-12-13 · 精确率口径（DOCX 源真值，独立第三方）

**真值来源**：POI 源 DOCX 的 outlineLvl/Heading 样式（OOXML 显式标注，
Word 导航窗格所见即作者意图）——独立于 PDF 标签、书签、owl 启发式
三方，且精确建模 RAG 真实链路（Word 是源）。工具
tools/docx_outline_gt.py（zip+XML 直读，不经 owl DOCX 路径避免循环，
无第三方依赖）；outline_eval.py 扩展全零页真值的全文档匹配与精确率/
召回/F1。

**LO 全语料首跑**（111 文件 / 21 份含标题 / 138 条真值，层级 1–7）：

| 口径 | 召回 | 精确率 | F1 | 层级精确一致 |
|---|---|---|---|---|
| 当前（struct + 书签校正） | **69.6%** | **73.9%** | **71.7** | 63.5% |
| main（启发式 + 书签） | 55.1% | 66.7% | 60.3 | 59.2% |

**结论**：标题行 +41 条（197→238 全语料口径）未伤精确率反升 +7.2pt
——加法行大多经独立真值验证为真标题（结构树检出 + 书签校正的合并
收益）。Δ−3×16 条为 LO 标签偏斜文件（bug59058 类，docx outline 层
级 vs 标签样式名层级）。**标签质量启发式的裁决尺就此建立**：精确率
73.9% 的 60 条未匹配 owl 标题即噪声定量池（布局表/装饰段待拆解）。

**布局表深判别（同日）**：单内容列降级（全部行至多 1 个带内容项单元
格 → 降回文本流）。判据纯结构（可在行认领前判定）；drawing 6→4 表
（两列"空格+正文"版面块降级，正文回流）；bug65649 多列多内容零回归
（md 表行 2471=2471）；DOCX 真值精确率 73.9→74.2、全量不变。

## 2026-12-13 · 结构树打磨批（字宽根因定性 + 布局表深判别 + Alt 几何）

五项指令落地情况：① 字宽幻影间隙——根因定性（/Widths 码位错位 +
自定义编码码位 + Subr 引导的 Type 2 宽度前导；初版 CFF 宽度提取在
callsubr 形态产出垃圾已回退），独立字宽度量批（Base-14 度量表 +
TrueType hmtx + Flags→Base14 替换 + CFF Type 2 子集，见 AGENTS.md
字宽欠账重定义）；② 布局表深判别——单内容列降级（drawing 6→4 表
正文回流，bug65649 零回归 2471=2471，DOCX 真值精确率 73.9→74.2）；
③ ActualText 跨行语义——定义并锁定（首字形承载）；④ Alt 几何——
解释器图像 Do 放置回调（CTM 单元方→包围盒）+ OBJR /Obj 关联 + 阅读
序插入（无几何页尾兜底），TestPDFStructAltGeometry 锁定；⑤ 混排行
词界——行装配粒度欠账的具体案例，独立批（回归风险高）。

**混排行词界（同日部分落地）**：CJK-CJK 边界切分阈值放宽至 0.4×字号
（与 poppler maxWideCharSpacing 上限同源）——≤0.4em 的 CJK 字距拉开
是排版行为而非分词。vertical-text-selection −6.4 收回至持平（52.6），
issue8424 韩文 jamo 表列间隙 3.75×size 仍切分保空格，tracemonkey 家
系与 issue10640 等不受影响；issue16538 −0.7 / bug1529502 −0.4 小幅
残余（sz-mixing 行的阈值下探）。拉丁与竖排 CJK 的行聚类混排（行装配
粒度）仍为欠账。

## 2026-12-14 · 表格 TEDS 量化（GT 定位裁剪，SLANet 单变量）

OmniDocBench v1.6 全量表格标注（665 表 / 458 页）的单变量量化：不做
版面定位，GT 表格 poly 裁剪页图像（pdfimages 提取的内嵌整页图）后走
owl 全管线（OCR 行 + SLANet 结构识别），与 GT 表格 html 算 TEDS
（评测器同源 table_metric，结构口径与全文口径双出）。
工具链：tools/omnidocbench/table_eval_prepare.py（清单）→ cmd/owl-table
（裁剪→OCR→RecognizeTable→HTML）→ table_eval_teds.py（TEDS）。

**结果（2026-12-14，compute v0.1.42 口径，665 表全评出、0 失败）**：

- TEDS 全文均值 **0.7845** / 中位 0.8814；结构口径（structure-only）均值
  **0.8705** / 中位 **1.0000**（过半表格结构完全正确）。分布：≥0.9 占
  46.6%、0.5–0.9 占 39.8%、<0.5 占 13.5%。
- 对照基线：M4 评测的 table TEDS 0.0（OCR 行平铺、无表格识别）——本批
  为 SLANet 引擎接入后的首个量化分数。
- 按数据源：教材 0.987、试卷 0.921、研报(eastmoney) 0.904、
  jiaocaineedrop 0.890、PPT 0.878、docstructbench 0.862、book 0.839、
  scihub 0.727、newspaper 0.608、notes 0.576——规则打印表格（教材/研报/
  学术文献）强，非常规版面（报纸多栏、手写笔记）弱，与视觉结构识别 +
  OCR 文本的管线预期一致。
- 已知口径差：37 个 GT 用 `<thead>/<th>`，owl 输出全 `<td>`（引擎无
  thead 语义），TEDS 的 rename 对 tag 差计代价，约 5.6% 样本受压。
- 结构 0.87 与全文 0.78 的差距主要为 OCR 文本内容差异（低分样本集中在
  报纸与笔记类困难版面）。
- 工程备注：后台跑批任务有 2 小时硬上限（SIGKILL），长跑批须逐条落盘
  断点续跑（`cmd/owl-table -jsonl`）；`anno_id` 是页内编号跨页不唯一，
  配对与断点键一律用 (pdf 基名, anno_id) 复合键。

## olmOCR-Bench（2026-12-15 首跑，owl main，SIMD，-format md -ocr）

AI2 的 olmOCR-Bench（HF `allenai/olmOCR-bench`，ModelScope 镜像拉取）：
7 类 jsonl + 1403 份单页 PDF。owl 用作 CI 防回归门（每类通过占比，
总评 = 已实现类别均分）。评测器 `cmd/owlbench`（Go），判定语义对齐
`olmocr/bench/tests.py`；partial_ratio 以 Levenshtein 自由起点 DP 等价
实现（原版 rapidfuzz 基于 Indel 距离，替换计 2 分——分数口径以 owl
自身基线做回归门，不与官方榜单横向比对）。

| 类别 | 通过/总数 | 分数 |
|---|---|---|
| headers_footers（absent+baseline） | 122/760 | 0.161 |
| long_tiny_text（present） | 442/442 | 1.000 |
| multi_column（order） | 99/884 | 0.112 |
| old_scans（present/order/absent） | 307/526 | 0.584 |
| table_tests（table+baseline） | 256/1022 | 0.250 |
| **总评（5 类平均，math 两类不计）** | | **0.421** |

- math 两类（arxiv_math 2927 + old_scans_math 458 条）需 KaTeX 渲染
  比对，Go 不实现，不计分（口径见 docs/olmocr-bench.md）。
- multi_column 0.112 与 headers_footers 0.161 是已知弱项的直接量化
  （栏边界阅读序、页眉页脚抑制），与 OmniDocBench 阅读序 0.2409 的
  定位一致；基线随迭代更新。
- 工具与口径详见 docs/olmocr-bench.md；CI：
  `.github/workflows/olmocr-bench.yml`（每周一定时 + 手动，回归门 0.40）。

## 2026-12-15 · 攒批端到端验证（13 批合并，OmniDocBench 全量 + owlcmp 双口径）

2026-12-15 攒批（导出五批、嵌套表、公式 OMML/MathML、olmOCR CI、无线框
表格、CCITT、Media、caption、页码选择、deskew、媒体托管）的分层验证第
③④层收口。SUT 为 12-15 07:59 构建二进制（含版面模型+CCITT 等凌晨批；
白天批逐批论证对 md 预测零影响：media/caption 只加元数据不动正文流、
页码/deskew 缺省关、嵌套表仅 DOCX 读侧、导出为写方向、无线框表仅数字
版路径——语料 1651 页全图像型走 OCR）。

**OmniDocBench v1.6 全量 1651 页端到端**（空载评测）：

| 指标 | L1 基线（12-14） | 攒批（本批） | 变化 |
|---|---|---|---|
| text_block Edit_dist | 0.1179 | **0.1184** | 噪声级持平 |
| reading_order Edit_dist | 0.2409 | **0.2411** | 噪声级持平 |
| display_formula Edit_dist | 0.7939 | 0.7939 | 持平 |
| table Edit_dist | 0.6010 | **0.5985** | −0.25pt |
| table TEDS | 0.6890 | **0.6950** | +0.60pt |
| table TEDS 结构 | 0.7776 | **0.7851** | +0.75pt |

- 逐表 diff（vs L1）：9 升 0 降——旋转修复收益全部保持（最大
  pone.0166577 0.086→0.798）；双向试识别批在其中 3 表选了次优方向
  （相对旋转修复批 0.6960 少 0.1pt，相对 L1 仍全净升）——判据优化
  观察项（首次实证"严格 IoU≥0.5 匹配行数"判据在阶梯状下三角矩阵
  表可误选），不构成回归。
- **评测脆弱页实证**：newspaper_2a6b4fa0…_8（gt=13 块 vs owl 预测
  203 块的病态不对齐）的 quick_match 在 300s 阈值边缘随 worker 调度
  摇摆（73s↔300s+），超时落 chunked Hungarian fallback 即崩（单页
  Edit 0.02→0.66，摊全量 ±0.0005）。空载也无法完全消除（13 workers
  > 核数的调度竞争）；负负载（并发构建/测试）时同系列 8 页齐崩
  （±0.003）。**评测登记口径：数字解读按 ±0.005 级波动看待**；根治
  =newspaper 分块过碎（owl 已知弱项）降低 pred 块数。
- owlcmp 语料双口径：钉版语料（fetch 脚本 mozilla/pdf.js@361b4734）
  基线维持 93.8/92.2/82.0；本批另测 master zip 语料（2026-12-15 手动
  下载解压，1127 文件有漂移）92.8/90.9/79.7——会话前二进制（d6f2313）
  同语料复跑输出仅 28/50 抽样文件 ≤120 字节差异，证实为语料源差异
  非代码回归。正式回归基线仍以钉版口径为准。

## 2026-12-16 · content_list / HTML 进官方评测口径（导出面全量端到端）

owl.ContentList / owl.HTML 两导出格式的官方口径验证：1651 页全量预测
（85f8d00 二进制 = 攒批评测后仅加 Form 内图像修复，对 md 预测路径零
影响；SIMD；`-ocr` + 版面模型，与 md 口径同管线）→ 转每页 md →
omnidocbench-eval 空载评测。评测器只吃每页 md（上游 main ae0617a
核实：end2end_dataset._resolve_prediction_path 仅 .md/.mmd，无
JSON/HTML 预测路径，MinerU 上榜同为 md 形态），转换器按各格式语义
忠实转写（tools/omnidocbench/cl_to_md.py 按 MinerU content_list v1
渲染规则；html_to_md.py 对 owl 有限标签集机械转写，表格 `<table>`
原样保留）；两转换器产出与 owl 自身 md 导出逐行 diff 仅空行差异
（内容零损失，转换器质量凭据）。

| 指标 | md 口径（12-15 攒批） | content_list | HTML |
|---|---|---|---|
| text_block Edit_dist | 0.1184 | 0.1146 | **0.1142** |
| display_formula Edit_dist | 0.7939 | 0.7920 | 0.7920 |
| reading_order Edit_dist | 0.2411 | 0.2380 | **0.2378** |
| table TEDS | 0.6950 | 0.7329 | 0.7329 |
| table Edit_dist | 0.5985 | 0.1743 | 0.1743 |

- **两导出格式全轴优于 md 口径**：表 TEDS/Edit 与 content_list 完全
  一致（同为 HTML 直通表），text/读序差异为投影细节（块边界/标题
  形态）。
- **发现：md 口径的表格数字被自身管道表渲染压低**——owl md 导出全部
  表格走管道表（export_markdown.go `tableMarkdown`，无 HTML 路径），
  无表头表被强加 `| --- |` 合成表头、含 `|`/换行格失真，评测器
  md2html 转换放大损失。逐表归因（665 表）：cl 口径 212 升 29 降，
  逐表均值 0.689→0.733；最大涨幅全为 md 管道表失真表（0.10→0.99
  级，jiaocai/scihub 类）。29 降集中在 newspaper 垃圾表（两口径俱
  烂）与多表页配对置换（Economist 076 表 [4] 0.976→0.664 定性：5 表
  页配对换位 + cl 版反而多保表头行" Basis points…"，非投影缺陷）。
- **改进候选（所有者定夺）**：md 导出表格改 HTML-in-md（MinerU/官方
  上榜口径同款）→ md 口径表数字即达 cl 水位（TEDS +3.8pt / 表 Edit
  −42pt）；代价 = md 产物表格从管道表变 HTML 块（Markdown 惯例取向
  vs 官方口径取向，下游消费方不同则取舍不同）。
- 评测产物：result/pred-cl-md_quick_match_* 与 result/pred-html-md_*
  （新鲜度按台账铁律核验：summary/明细 mtime 与运行窗口吻合、text
  明细 ~29.5MB 与样本数同量级；table TEDS 665 样本零超时零异常）。

**后续落地（2026-12-16，da096ca）**：所有者定夺缺省切换——md 导出表格
改 tableHTML（与 content_list/HTML 导出同渲染器），md 口径自此达 cl
水位（未来 -format md 全量跑的表 TEDS/Edit 即 0.7329/0.1743 水平）；
上文 md 列的 0.6950/0.5985 为旧管道表口径存档。切换暴露并修复 HTML
读侧 rowspan 短行缺陷（行无跨度占位格 → tableHTML 占用表跳格丢真实
内容；改网格展开零值占位，与 DOCX 读侧 vMerge 口径一致）。

## 2026-12-16 · 公式识别质量量化（定点样本，单变量：仅开关公式模型）

### 口径事实（先于数字）

- **本地评测器无 TeX → CDM 不可算**：`run_summary` 里
  `display_formula_CDM` 为 `null`（官方总分用的公式项 CDM 需 LaTeX
  渲染比对）。本机可得的公式指标只有 **display_formula 的 LaTeX 串
  Edit_dist**，它对**风格差异敏感**（评测器 `normalized_formula` 只剥
  `\left`/`\right`/花括号/空格/`\mathrm` 等，不做命令等价归一）。
- **此前 AGENTS.md 记的"公式 0.7920"是未启用公式模型时的机械值**：
  12-16 官方口径的预测脚本（`gen_one_cl.sh` 等）只带
  `-ocr -layout-model-dir`，**没有 `-formula-model-dir`** → 预测侧无
  任何公式输出，0.7920 是"空公式 vs 真值 LaTeX"的 Edit 距离。公式
  引擎的质量数字此前是空的，本节补。

### 样本与方法

- 样本 **28 页**（OmniDocBench v1.6）：12 页含 GT 行内公式
  （`equation_inline` span ≤10 个，控制单页成本——按公式数升序取最便宜的
  12 页）+ 16 页含 GT 独立公式（`equation_isolated` 数降序取前 16）。
  样本刻意偏公式页，绝对值高于全量基线，**只用于同二进制 A/B 对比**。
- 方法：同一二进制（SIMD 构建），**仅开关 `-formula-model-dir`**，
  其余参数相同（`-ocr -layout-model-dir`）；md 口径（表格走
  HTML-in-md，与 cl 口径同形）；评测空载跑。
- 子集真值：`~/owl-work/odb_subset_gt.json`（从全量标注按样本页过滤），
  评测配置 `~/owl-work/config-formula-{on,off}.yaml`。

### 成本实测（量化前必知）

| 项 | 实测 |
|---|---|
| 公式模型加载（parse 591MB + encoder 编译） | < 1.3s（bench 内），非瓶颈 |
| 单公式识别 | encoder 0.15s + decoder 16ms × token 数 ≈ 0.6~2.5s |
| 数学页（167 个行内公式） | **7 分钟/页** |
| 版面模型在数学页的行内公式误检 | 一页 29 个，分数 0.50~0.96（高分无法用阈值过滤） |

⇒ **全量 1651 页带公式模型不可行**（按 0.6~2.5s/公式估 30~80 小时，
且 CI/日常跑批无法承受）。公式能力当前定位为**按需启用**（业务方对
数学文档质量敏感时开 `-formula-model-dir`），对外基线数字仍以
"不启用公式模型"的口径为准。


### 数字（28 页样本，同一二进制，仅开关 `-formula-model-dir`；空载评测；含守卫 v2）

| 指标 | 不启用公式模型 | 启用公式模型 | 变化 |
|---|---|---|---|
| **display_formula Edit_dist** | 0.7778 | **0.2513** | **−0.53（−68%）** |
| **text_block Edit_dist** | 0.1683 | **0.1152** | **−0.053（−32%）** |
| **reading_order Edit_dist** | 0.3806 | **0.2982** | **−0.082（−22%）** |
| table TEDS / 结构 TEDS | 0.9672 / 1.0000 | 0.9672 / 1.0000 | 持平 |

- 逐页（text_block Edit_dist）：**改善 18 页 / 退化 6 页 / 持平 4 页**。
- **退化页两类成因（逐页 diff 归因）**：
  1. **内容搬家**（口径性，非缺陷）：公式被识别为独立公式块后不再进正文
     流——若真值把该处记为文本（text_block），文本指标就掉（实测
     "k = 50.1 L mol⁻¹ h⁻¹" → `$$k = 50.1 L mol^{-1} h^{-1}$$`，LaTeX 更
     正确但真值按文本记），公式指标同步受益。
  2. **小区域幻觉**（真缺陷）：公式模型对过小/被截断的裁剪图会产出与画面无关
     的 LaTeX（实测 "∠MBN=∠a" → `= 1 1 \div \square`），替换掉本可用的
     OCR 文本反而更差 → 本批加**相容性守卫**（详见下）。

### 相容性守卫的两轮迭代（守卫判据的实测教训）

| 版本 | 判据 | 公式 Edit | text Edit | 读序 | 结论 |
|---|---|---|---|---|---|
| 无守卫 | 直接采信模型输出 | **0.2513** | 0.1152 | **0.2982** | 幻觉进正文 |
| 守卫 v1 | OCR 字母数字字符在 LaTeX 内容字符中的重合度 ≥0.6，否则否决 | 0.2854 | **0.1132** | 0.3058 | **误杀正确公式** |
| **守卫 v2（定案）** | 参照可信度门槛（OCR 字母数字字符 ≥4）且与 LaTeX 内容字符**零交集**才否决 | **0.2513** | **0.1152** | **0.2982** | 与无守卫**指标完全一致**（无代价）且拦下真幻觉 → 定案 |

- **守卫 v1 的问题（逐例核对真值发现）**：拿"区域 OCR 文本"当参照，但公式区域
  小/裁剪偏时 **OCR 往往认不出内容**——真值含 `J_{k+1}-J_k=h(X_{k+1})-h(X_k)+…`
  与 `\dot{\widetilde{\mathcal{E}}}_z^{m,q}` 的两页，区域 OCR 只认出
  "((Xx" 与 "εm,9"（字符数不足参照门槛），**模型识别是对的**，按重合度否决
  反而把正确结果丢掉 → 公式指标退化 +0.034。教训：参照不可靠时不得据此否决。
- **守卫 v2 的判据**：① 区域 OCR 文本的字母数字字符 <4 → 参照不可靠，**放行**；
  ② 参照可信但与 LaTeX 内容字符（剔除命令名）**零交集** → 判为幻觉，**否决**、
  保留原 OCR 文本。实测被否决的例（"∠MBN=∠a" → `= 1 1 \div \square` 等）
  逐例核对**均为真幻觉**（该页真值里根本没有公式，是版面模型把符号误检成公式）。
- **守卫 v2 与无守卫口径的指标逐位相同**（0.2513 / 0.1152 / 0.2982），但产物
  差 13 页（守卫在两版下都生效，v2 否决的是 v1 之外的更保守的一组）——即
  **守卫在指标上零代价、内容上净收益**（拦下"∠MBN=∠a" → `= 1 1 \div \square`
  这类与画面无关的 LaTeX）。
- **口径提醒**：本地公式指标是 LaTeX 串 Edit_dist，对"缺失"的惩罚（1.0）大于
  对"部分正确幻觉"的惩罚（<1.0 的字符信用）——**这是指标伪影，不是质量差**；
  官方口径的公式项 CDM 对两者同为 0（幻觉渲染错、缺失无匹配），故守卫在官方
  口径下不损失公式分、只赚文本分。
- **样本口径提醒**：本样本刻意偏公式页（28 页 = 12 页含行内公式 + 16 页含
  独立公式），绝对值高于全量基线（text 0.1146），**只用于同二进制 A/B
  对比**，不对外发布。


- **EPUB 导出的外部交叉校验**：CLI 产出的 EPUB（`testdata/docx/poi-55733.docx`
  → `-format epub`）经 **Python `xml.dom.minidom`（独立于 owl 实现的解析器）**
  复核：container.xml / content.opf / nav.xhtml / content.xhtml 四件**均为良构
  XML**。
- **EPUB 导出经 epubcheck 5.2.1 校验（2026-12-17，JDK 21 Corretto）**：
  覆盖 testdata 三个 docx + 带图片的 PDF 导出产物（OEBPS/images/img-0.png），
  全部 **0 错误 0 警告**。**当场抓出并修掉一个真缺陷**：mimetype 条目带了
  ZIP extra field——`archive/zip` 仅在条目 `Modified` 非零时写扩展时间戳
  （0x5455），而 OCF 规范禁止 mimetype 带 extra field（epubcheck **PKG-005**）；
  修为 mimetype 条目用零时间戳（其余条目仍用固定 epoch，保持导出字节确定性）。
  另注：**LibreOffice 的 headless 模式无 EPUB 导入滤镜**——对 epubcheck 判定
  完全合法的手工 EPUB 同样报 "source file could not be loaded"，故 EPUB 的外部
  验证以 epubcheck 为准，LibreOffice 不构成 EPUB 判据。
- **LibreOffice 26.8.3 打开验证（2026-12-17）**：owl 的 DOCX 导出 → LO 打开并
  转 PDF 成功（表格样例 1 页；33 页富文档样例转出 33 页 PDF、内容齐备）；
  owl 的 PDF 导出 → LO（Draw PDF 导入）打开并重渲染成功（1 页 → 38KB PDF）。

### 回归面（同语料 A/B，改前 vs 改后）

- **数字版 PDF 文本路径零回归**：以改前提交（`bcef007`）的 `cmd/owlcmp`
  在 worktree 中构建，与改后二进制对同一语料（`/tmp/pdf-corpus`，1127 个
  PDF）逐文件导出文本比对：**1106 个文件逐字节一致，零差异**（改动均在
  OCR/扫描页路径与公式引擎，不触数字版路径）。
- **owlcmp 汇总（改后，本机语料）**：双侧有文本子集 410 → trigram 覆盖
  **93.6%** / 反向覆盖 **92.1%** / 相似度 **81.4%**。与台账基线
  （93.8/92.2/82.0）的差异来自**语料源不同**（本机 `/tmp/pdf-corpus` 为
  手动解压的 pdf.js-master 快照，基线为钉版 `mozilla/pdf.js@361b4734`
  拉取版；此前一轮已实测同源差异为 92.8/90.9/79.7），**不可直接对比**——
  故本批以上述同语料 A/B 为回归依据。


## 2026-12-17 · 报纸/笔记困难版面表格批（wire-less 表几何兜底 + 方向归正口径对齐）

### 起因与口径

三候选（P3 页面渲染器 / 多语言 OCR / 报纸笔记表格）由仓库所有者定夺择本项。
处方按台账约定**先归因后定方**——不预设"加版面先验"，先把 665 表的失分拆开。

### 归因（665 表 GT 裁剪单变量口径，复现基线：全文 TEDS 0.7945 / 结构 0.8767）

逐表四类主因：**形状错 212（32%，最大失分源）** > 文本错 55（8%）>
格归属错 43（6%）> 跨度/表头口径 41（6%），完全正确 314（47%）。
分组：note 0.5807（形状错 26/37=70%）、newspaper 0.6112（43/69=62%）、
academic 0.7458、research_report 0.8401、book 0.8759、exam_paper 0.8906。
**口径更正**：本文件 2026-12-14 节记"结构 0.87 与全文 0.78 的差距主要为 OCR
文本内容差异"——按逐表归因，文本错只占 8%，失分主因是**形状（行列数）错**。

端到端 vs 单变量双口径分解（用 12-14 L1 备份与 12-15 攒批的 per-table TEDS
按 data_source 拆分）：newspaper 端到端 0.4952 / note 0.5371 **两批一字未变**
（旋转批对报纸零收益），academic 0.6751→0.7055（旋转批的功劳）；报纸端到端 ≈
单变量（0.495 vs 0.611）→ **结构瓶颈而非检测瓶颈**；反观 exam_paper 端到端
0.6264 vs 单变量 0.8906（差 0.264）→ 试卷类是**检测/区域**问题，不在本批射程。

### 真因（两条假设被数据否掉）

- "高表压缩致结构不可辨"**不成立**：形状错表与正确表的输入缩放比中位几乎相同
  （0.404 vs 0.424），按缩放比分桶的失败率非单调（27%/42%/31%/17%/26%/38%）。
- "无线框表"**成立**：报纸致命形态是**无线框表**（点线/空白分列）——SLANet 是
  有线框结构模型，此类表**只给得列、切不出行**，整表塌成 1~2 行；同时**检测器
  把 wire-less 表的一行拆成左右多个框**（Chicago Tribune 汇率表 GT 16×2，检测
  出 31 个框 = 1 表头 + 15×2），行信息散在几何里。
- 两条修法实验**否决**：合成竖线（按墨迹走廊补格线）→ 1×1，比原来更差；
  分块识别（K=3 按 OCR 行边界切带）→ 行数部分恢复（12/14 行）但合并不稳、
  列数仍错。

### 实现

- `ocr/table_geo.go` **几何兜底**：SLANet 结果退化（行数 ≤2）时用 OCR 框几何
  重建网格——行=框按 y 重叠聚类（重叠 ≥40% 较小高度），列=行内相邻框间隙中点
  按行投票（容差=中位框宽 15%，需半数多框行支持），格文本=该行该列的框文本。
- **数值列守卫**：几何网格会把"多行单元格"（GT 记为 1~2 行、格内 `<br/>`，
  教材词汇表/双栏正文块/信件体常见）误拆成行——判据=网格内至少一列以数值
  为主（数字字符占比 ≥0.15）。无守卫时实测 6 张退化（−0.54~−0.93/表），数值
  占比 0.00~0.04 全被拦下；另有格文本长度（≤300 字符）与列数（≤100）守卫。
- **方向归正下沉共用**：`ocr.Engine.RecognizeTableCrop`（区域图 + 区域内行 →
  裁剪 + 方向归正 + 识别），生产路径 `RecognizeTableRegion` 与评测工具
  `cmd/owl-table` 同款——此前单变量口径**缺方向归正**，旋转表（scihub 学术表在
  页里侧躺 90°、GT 按转正标注）被系统性低估（旋转批 12-15 只进了生产路径）。
- 单测 `ocr/table_geo_test.go`：合成框覆盖无线框 5×2 网格 + 四类守卫 +
  行聚类。

### 数字（665 表单变量 A/B，同机器，仅开关本批；TEDS 全文）

逐表**升 15 / 降 2 / 平 643**。分组（全文 TEDS 旧→新）：

| data_source | n | 旧 | 新 | 差 |
|---|---|---|---|---|
| newspaper | 69 | 0.6112 | **0.6744** | **+6.32pt** |
| academic_literature | 119 | 0.7647 | **0.7825** | **+1.78pt** |
| book | 87 | 0.8759 | 0.8780 | +0.21pt |
| colorful_textbook | 38 | 0.8506 | 0.8364 | −1.42pt |
| research_report | 200 | 0.8401 | 0.8397 | −0.04pt |
| note / magazine / PPT2PDF / exam_paper | 147 | — | — | 持平 |

同子集整体 **+0.9pt**（0.8084→0.8177；665 表全覆盖的旧基线 0.7945——差值来自
本轮未复算的 5 张低分表）。增值最大的表：

| 表 | 旧形状→新形状 | TEDS |
|---|---|---|
| newspaper Chicago Tribune 汇率表 | 1×2 → 16×2 | 0.023 → **0.920** |
| academic page-cb30bac7 | 125×3 → 8×8 | 0.097 → 0.932 |
| newspaper Boston Globe ×4 | 1×1 → 6~8×5 | 0.012~0.027 → 0.500~0.814 |
| academic page-2deb83b3 | 1×3 → 13×9 | 0.010 → 0.710 |
| academic scihub_j.1528-1167 | 1×2 → 13×12 | 0.012 → 0.560 |

退化 2 张（残余）：color_textbook 词汇表 0.561→0.021（数字列占比 0.60）、
page-b9d507e7 0.425→0.348（0.69）——序号列数字占比也高，**说明"数值列"判据
不完美**：几何上多行单元格表与真表同形，只能靠内容类型近似；赢表数字占比区间
0.39~1.00 与这两张重叠，故守卫无法再收紧。

### 顺带修的真 bug 与工程备注

- `cmd/owl-table` **断点续跑失效**：只按 doneIDs 折算进度计数却**不真跳过**
  已完成项，续跑会把已完成项重算一遍并**提前收尾**（进度计数 < 实际产出 →
  主协程先写盘退出，剩余 worker 被杀）。实测一次续跑丢 278/665 表且 jsonl 出现
  279 个重复键 → 改为按 (PDF 基名|anno_id) 复合键真过滤 + 进度计数改为过滤后
  长度（续跑已验证：重跑 278 条精确命中）。
- 跑批线程配比：工具 worker 数=核数/2，再叠加 `-threads`（计算后端并行度）
  会**超订**（5×8=40 线程挤 10 核 → 实测慢 3 倍以上）；本批用 `-threads 2`。

### 未做

- **点线引导表**（Boston Globe 42×3，点线把整行连成一个框、无行内间隙）：几何
  兜底无列信息，需**字符级 x 位置**才能分列。
- **notes 类**（37 表 0.5807）零变化：失效形态是"格内多行"约定冲突与手写体
  识别，非结构形状错。
- **端到端口径**（对外可比）未重跑：全量 1651 页属攒批窗口（层④），本批按
  层③ 单变量量化收口。

## 2026-12-17 · 多语言 OCR 批（外部识别模型 + RTL 归一）

### 背景

内嵌 rec 字典（`ocr/weights/dict.txt`，18708 字符）逐码位统计：汉字 15565 /
假名 180 / 拉丁扩展A 128 / ASCII 94 / 希腊 76 / 越南带调 2；**谚文、西里尔、
阿拉伯、泰文、天城文各 0**——此类文档走 OCR 路径不可用（实测内嵌档对韩文
样本输出为空）。

### 资产（外部档，不内嵌）

RapidAI ModelScope 仓库 `RapidAI/RapidOCR` 的 `onnx/PP-OCRv5/rec/` 下 13 个
多语种 rec ONNX（PP-OCRv5 mobile 档，每个 8~13MB）。下载改名 `rec.onnx` 放
目录，用 `ocr.WithRecModelDir(dir)`（CLI `-ocr-rec-model-dir`）加载。模型自带
字符表（ONNX `character` 元数据，Paddle 导出惯例；行数 + blank + space = 输出
类数），无需另配 dict.txt。实测资产：

| 语种 | 模型文件（源） | 大小 | SHA-256 前 16 位（完整 13 个文件见 docs/models.md） |
|---|---|---|---|
| 韩 | `korean_PP-OCRv5_rec_mobile.onnx` | 13488748 | `cd6e2ea50f6943ca` |
| 西里尔 | `cyrillic_PP-OCRv5_rec_mobile.onnx` | 8074092 | `90f761b4bfcce0c8` |
| 阿拉伯 | `arabic_PP-OCRv5_rec_mobile.onnx` | 8023828 | `c1192e632d0baa91` |
| 泰 | `th_PP-OCRv5_rec_mobile.onnx` | 7915294 | `de541dd83161c241` |
| 拉丁扩展 | `latin_PP-OCRv5_rec_mobile.onnx` | 7904513 | `b20bd37c168a570f` |

（URL：`https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv5/rec/<文件名>`）

### 机制

- **部分覆盖**：只换识别模型；det / cls 语言无关沿用内嵌权重。`recDir()`
  优先 `RecModelDir` 再 `ModelDir`；字典取模型 `character` 元数据，无元数据
  时回退 `dict.txt`（RecModelDir 目录内 → ModelDir → 内嵌）。
- **类数校验**：rec 输出类数 ≠ 字符表长度直接报错（模型与字典不配套拦截）。
- **RTL 归一**（`ocr/rtl.go`）：识别模型对 RTL 脚本（阿拉伯/希伯来等）按
  **视觉序**输出（整行倒的）；`rtlNormalize` 按行判定 RTL 字符过半即整行
  反转回逻辑序，非 RTL 行原样返回。PDF 文本路径早有同类处理（装配层
  `isRTLText`/`bidiLine`），图像/扫描件路径此前缺。
- **建图器兼容性**：PP-OCRv5 mobile rec 在本仓库建图器一次编译通过
  （输入 [2,3,48,320] → 输出 [2,40,11947]，与内嵌 v6 同结构：同 REC_H=48、
  动态宽）。无需改模型加载管线。

### 实测（4 语种合成样本，Edge headless 渲染保证复杂文本整形）

| 语种 | 期望 | 识别结果 |
|---|---|---|
| 韩文 | 안녕하세요 세계 / 오늘은 날씨가 좋습니다 | 逐字精确 |
| 西里尔 | Привет мир / Это тестовая строка | 逐字精确 |
| 阿拉伯 | مرحبا بالعالم / هذه تجربة للقراءة | **RTL 归一后**逐字精确（归一前两行均倒序） |
| 泰文 | สวัสดีชาวโลก / นี่คือการทดสอบ | 逐字精确（图像四周留白 ≥12px） |

### 观察项

- **贴边文本 det 框切字**：泰文样本裁紧到字形边界后识别成乱码，加 12px 白
  边即精确（留白窗口下韩文反而失准、裁紧后精确）——det 对文字贴边的图像
  裁剪框不稳，属 det 既有边界行为，与多语言无关，不属本批。
- **latin 档小样本验证（2026-12-17 补测）**：PP-OCRv5 latin rec 的 `character`
  表 502 行（408 非 ASCII），越南语带调组合字仅含 `Ạ`，`ế/ộ/ữ/ậ` 等不在表内；
  Edge headless 合成三行样本（印尼语 / 越南语 / 土耳其语，36px）实测**印尼语、
  土耳其语逐字精确**，**越南语丢/换声调**（`thế giới`→`thé giói`、`một`→`mt`、
  `tiếng Việt`→`tiéng Vit`）；短行加大字号复测仍同——字典覆盖所限，非管线缺陷。
- **内嵌档字典 vs ONNX character 元数据**：内嵌 PP-OCRv6 rec 的 `character`
  元数据（18708 行）与 `dict.txt` 行数一致；缺省路径维持读 dict.txt 不变
  （逐位回归保证：非 RTL 行 rtlNormalize 原样返回，缺省模型加载路径未改）。

## 2026-12-17 · PDF 导出二期（reflow 排版 + TrueType 子集嵌入）

### 机制

- **模式分派**：正文/表格节点带 `Prov.BBox` → 一期行框版面保真（表格
  按 bbox 绘真格线，字号 5–9pt 适配高度）；无几何（DOCX/HTML/MD/EPUB
  等）→ reflow：A4/首页尺寸、56pt 页边距、11pt 正文 1.45 行距、标题
  20/17/15/13/12/11pt 加粗、列表悬挂缩进 18pt/层、Courier 代码块、
  公式居中、图片等比缩放、表格真格线（colspan/rowspan/表头底纹/格内
  换行/自动分页）、避头尾折行。
- **CJK 字体子集**：TrueType 稠密子集（用到的字形 + 复合组件递归 +
  .notdef；重建 glyf/loca/hmtx/hhea/maxp/head/cmap f4+f12/post 3.0；
  CIDToGIDMap + Flate）。非 glyf 字体回退整字体。

### 实测（外部验证，2026-12-17）

- 中文 Markdown（标题/列表/嵌套/代码/表格/公式/图片 说明）CLI
  `-format pdf -pdf-font "Arial Unicode.ttf"` → 116,405 B（原 23,278,008 B，
  约为 1/200）；`qpdf --check` 无语法或流错误；`pdftotext` 中文文本完整；
  `pdftoppm` 渲染中文与表格格线正常；LibreOffice 26.8.3（Draw PDF 导入）
  打开并重导出成功（35,436 B，文本完整）。
- 同一管道导出 ODT/RTF 中文样本（各 ~75–83KB）+ `span-table.pdf`（几何
  路径表格格线）`qpdf --check` 全部无语法或流错误。
- `go test ./... -count=1` 全绿；新增 reflow/子集/宽度量测单测（CJK
  子集往返体积 <1MB、cmap/advance/字形边界/复合组件、确定性）。

### 顺带修复

- `runWidth` 每段末尾对累计值二次缩放 → 混排/CJK x 推进错位；
- `pdfCJK.advance` 以 ppem=0 调 `sfnt.GlyphAdvance` 恒返回 0 →
  CJK 宽度恒 0；
- CLI `-pdf-font` 仅进 `Parse` 选项未传给 `owl.PDF` → 含 CJK 导出必错；
- `pdfToUnicode` 流尾 `endstream` 与 `endobj` 粘连（qpdf warning）。

### 未做

- 表格分页不重复表头；嵌套表在 PDF 表格格内平铺为行文本；
  reflow 无显式开关（按是否有版面几何自动选择）。

## 2026-12-17 · DOC 浮动图片 SPA 矩形→Prov.BBox + 小批量验证评测

### FSPA/SPA→Prov.BBox（输入侧深度余项 ⑤ 小项）

- **SPA 项解析**（`internal/doc/images.go`，PlcfSpaMom 26 字节）：
  `lid 4 + Rca 16（left/top/right/bottom，twips）+ 位标志 2 + cTxbx 4`
  （[MS-DOC] 2.8.27 PlcfSpa / 2.9.227 Spa）；位标志按 LSB 编号
  `bx=(flags>>1)&3`、`by=(flags>>3)&3`；空/负矩形不产出 BBox。
- **原点解析**：bx/by=1（页边）直接取 rca；bx=0/2（页边距/栏首）加节左
  边距，by=0/2（页上边距/段落顶）加节上边距——DOC 无排版引擎，栏首与
  段落顶按节边距近似；节边距来自 PlcfSed（FIB 第 6 对，CP+12 字节 SED）
  → SEPX（WordDocument 流 `fcSepx`，`cb`+grpprl）的 `sprmSDxaLeft`
  （0xB021）/ `sprmSDyaTop`（0x9023，负值取绝对值），按锚点 CP 选节；
  twips→pt 除以 20。
- **投影**：浮动 picture 节点挂 `Prov.BBox`（内联图片与无量纲形状无
  BBox）；content_list 输出 `bbox`。
- **实测**（testdata/doc/sample-doc-image-float.doc，LO 26.8.3 渲染 PDF
  对照）：SPA rca=(4502,283,5701,1002) twips、bx/by=栏首/段落顶（节边距
  左 1134 / 上 567 twips）→ owl BBox=(281.8,42.5,341.75,78.45) pt；
  LO PDF 实绘图像 bbox x=281.9（x 对齐），y 顶=82.1（段落顶锚定需要
  全文排版，owl 按节上边距近似，偏差为已知限制）。
- **测试**：TestSampleDOCImages（浮动 BBox / 内联无 BBox）+
  TestSpaBoxOrigins（原点三态与空矩形）；`go vet ./...`、
  `go test ./... -count=1` 全绿。

### 小批量验证与评测（按优先级；全量 1651 页端到端未跑）

- **层①**：`gofmt -l .` 空；`go vet ./...` 通过；`go test ./... -count=1`
  全绿（含 ocr）。
- **多语言 latin 档小样本**（P2 遗留）：PP-OCRv5 latin rec 的 character
  表 502 行（408 非 ASCII，越南语带调字仅含 `Ạ`）——印尼语、土耳其语
  逐字精确，越南语丢/换声调（`thế giới`→`thé giói`、`một`→`mt`），
  字典覆盖所限（详见上方多语言 OCR 节）。
- **665 表 GT 裁剪单变量 TEDS（层③，全量 665，当前 HEAD 重编
  `GOEXPERIMENT=simd`）**：全文 TEDS **0.8056**（中位 **0.8886**；
  ≥0.9 47.5% / 0.5–0.9 41.2% / <0.5 11.3%）/ 结构 TEDS **0.8897**
  （中位 **1.0000**；≥0.9 66.9%）——比 2026-12-15 br 基线
  （0.7945 / 0.8767）全文 +1.11pt、结构 +1.30pt（报纸/笔记几何兜底与
  方向归正收益）；预测与报纸/笔记批产物 `table-pred-geo.jsonl` 逐条
  HTML 0 差异（确定性复核；预测中断后由 JSONL 断点续跑补齐）。
- **18 页分层 OmniDocBench 子集端到端 A/B**（newspaper 2 / note 2 /
  exam_paper 2 / research_report 2 / academic_literature 2 / book 2 /
  PPT2PDF 2 / colorful_textbook 2 / magazine 1 / historical_document 1；
  旧 = 2026-12-15 `pred/`，新 = 当前 HEAD 同版面模型 + OCR、无公式
  模型；`omnidocbench-eval quick_match`）：

  | 指标 | 旧 pred（12-15） | 当前 HEAD |
  |---|---|---|
  | text_block Edit_dist | 0.2402 | **0.1743** |
  | table TEDS | 0.7058 | **0.7400**（+3.42pt） |
  | table TEDS 结构 | 0.8016 | **0.8404**（+3.88pt） |
  | reading_order Edit_dist | 0.6012 | **0.4552** |

  逐页表 TEDS 17 个有表页：**8 升 / 5 降 / 4 平**（升：book
  0.549→0.856、scihub 0.889→0.996、colorful 1417 0.535→0.668、
  Chicago Tribune 0.759→0.834 等；降：Boston Globe 0.296→0.245、
  Economist 0.856→0.794、colorful 383 0.818→0.794、notes_33
  0.649→0.645、PPT 0.325→0.325）。小样本非官方基线，只作回归信号。
- **PDF 全量对拍（1127，poppler 26.03.0）**：不崩溃率 **98.1%**
  （21 失败，与基线同集）；双侧有文本子集 410 样本 trigram **93.6%** /
  反向 **92.1%** / 相似度 **81.4%**——与 12-13 钉版基线
  （93.8/92.2/82.0）的差异来自语料快照不同（本机 `/tmp/pdf-corpus` 为
  手动解压的 pdf.js-master 快照，见上文 2026-12-16 节的同源说明），
  本批不触 PDF 路径，复跑确认保持一致。
- **非 PDF 全量基线复核（2026-12-17 当前 HEAD，语料按脚本重新拉取并过
  manifest 校验）**：OOXML 全量 582 文件解析成功率 **545/582 = 93.6%**
  （37 失败全为损坏 zip；与 12-12 基线一致）；readability 127 页标题
  命中 **115/124 = 92.7%**（no_title 3、miss 9，与 12-12 基线一致；
  miss 清单未变）。

## 2026-12-18 · 全量端到端验证刷新（Linux 实测，content_list 口径）

2026-12-15/16 的官方口径基线（`pred-cl` / `pred-html`）之后，PDF/OCR
路径的累积改动 = 报纸/笔记表格批（wire-less 几何兜底 + 数值列守卫 +
方向归正；层③ 665 表 A/B +0.9pt）与 gomlx 升级（2D 深度卷积；数值
容差 ≤1.2e-5）。按攒批约定在 Linux 机器（Xeon Silver 4110，8 核 16
线程，AVX2/AVX-512，29GB，Kylin V10）用当前 HEAD `009127a` 交叉编译
`linux/amd64` + `GOEXPERIMENT=simd` 的 `owl-cli` 重跑 1651 页
content_list 预测（`-ocr -layout-model-dir`，无公式模型；4 worker，
每页 900s 保护超时；1651/1651 有效 JSON、0 失败/0 空文件），再把预测
（26MB JSON）传回 Mac 经 `tools/omnidocbench/cl_to_md.py` 转 md、
omnidocbench-eval 空载评测。

**速度（O2 口径 Linux 实测；也是待资源的 Linux 全量速度基准）**：
1651 页 / **4h38m**（约 **5.9 页/分钟**；M4 本机约 2h，Silver 4110
约 2.3 倍慢；4 worker 时 16 逻辑核满载，user/wall ≈ 10.5x）；文件
规模 1.3GB zip → 1651 PDF（12GB）。跨平台校验：4 个样本页（含
Boston Globe / Chicago Tribune 密排表页）Mac 当前 HEAD vs Linux 预测，
**文本内容完全一致**，仅个别 bbox 浮点尾差（≤0.6px）——不影响
text/表/读序指标。

| 指标 | 12-16 cl 基线 | 12-18 Linux 刷新 | 变化 |
|---|---|---|---|
| text_block Edit_dist | 0.1146 | **0.1144** | −0.018pt |
| display_formula Edit_dist | 0.7920 | 0.7920 | =（未启公式模型） |
| reading_order Edit_dist | 0.2380 | **0.2283** | −0.97pt |
| table TEDS | 0.7329 | **0.7341** | +0.12pt |
| table TEDS (structure only) | 0.8260 | **0.8282** | +0.22pt |
| table Edit_dist | 0.1743 | **0.1738** | −0.05pt |

- **归因（逐表 diff vs 12-16 备份）**：665 表 8 升 / 8 降 / 649 平
  （净 +0.12pt）。主要升：Chicago Tribune 019 [11] −0.114→0.938、
  book_zh_GB14536.11998_extracted 145 [0] 0.250→0.910、BostonGlobe
  025 [13] 0.159→0.672 / [6] 0.094→0.421；主要降：color_textbook 5B
  011 [0] 0.955→0.175（已知几何兜底数值守卫拦不住的退化，与 12-17
  单变量 colorful_textbook −1.42pt 同源）、BostonGlobe 025
  [25]/[21]/[22]（跨表/配对交互，负 TEDS 来自评测器 Edit_dist 口径）、
  jiaocai 2755 [0] 0.682→0.636。
- **读序**：68 页升 / 7 页降（1638 页有值）；最大改善为 scihub /
  eastmoney 表格页（−0.67/−0.60/−0.50）——报纸表批的表格/行读序对齐
  收益。**text**：5 页升 / 14 页降，最大改善 newspaper_2a6b4fa..._8
  0.661→0.016（评测器 quick_match_timeout 从 5 页降到 4 页，该页不再
  超时；其余 4 页超时不变）；分散的 text 退化幅度小，总量仍略优，属
  gomlx 数值路径/跨平台浮点与评测调度的噪声级。
- 口径：md 导出经 da096ca 改 HTML-in-md 后与 cl 同水位。产物：
  `~/owl-work/pred-linux-cl*`、`config-cl-linux.yaml`、
  `result/pred-linux-cl-md_quick_match_*`。

### HTML 口径刷新（同日，同二进制同机器）

当前 HEAD 的 HTML 全量预测在 Linux 同机补跑（00:31→05:11 UTC，
1651/1651 有效、0 失败、4h39m，与 cl 耗时一致）→ 回传 Mac 经
`tools/omnidocbench/html_to_md.py` 转 md → omnidocbench-eval 空载：

| 指标 | 12-16 HTML 旧 | 12-18 cl 刷新 | 12-18 HTML 刷新 |
|---|---|---|---|
| text_block Edit_dist | 0.1142 | 0.1144 | **0.1146** |
| display_formula Edit_dist | 0.7920 | 0.7920 | 0.7920 |
| reading_order Edit_dist | 0.2378 | 0.2283 | **0.2284** |
| table TEDS | 0.7329 | 0.7341 | **0.7341** |
| table TEDS (structure only) | 0.8260 | 0.8282 | **0.8282** |
| table Edit_dist | 0.1743 | 0.1738 | **0.1738** |

- **HTML 与 cl 同水位确认**：表 TEDS/结构/表 Edit 三项与 cl **逐位
  一致**，读序差 0.0001；text 高 0.0002，归因=评测器 quick_match
  超时页差（HTML 5 页 vs cl 4 页，多出的 newspaper_2a6b4fa..._8 正是
  cl 口径下不再超时、text −0.645 大幅改善的那页——已知"调度敏感
  脆弱页"机制，±0.005 波动口径内）。
- 全轴优于 12-16 HTML 旧基线（读序 −0.94pt、表 TEDS +0.12pt、表
  Edit −0.05pt），与 cl 刷新同源（报纸表批 + gomlx 升级）。
- 产物：`~/owl-work/pred-linux-html*`、`config-html-linux.yaml`、
  `result/pred-linux-html-md_quick_match_*`。至此 2026-12-15/16 后
  PDF/OCR 路径攒批的对外口径验证债全部清偿（cl + HTML 两口径均已
  在当前 HEAD Linux 刷新）。

## 2026-12-18 · P3 页面渲染器起步批（pdf.js 语料首页渲染成功率）

P3 起步批交付 `internal/pdf/raster` OCR 级光栅化（路径填充/描边/裁剪/
基本透明、图像与内联图像、Form XObject、注释 `/AP` 外观流、嵌入
TrueType/OpenType/CFF/Type 1/Type 3 轮廓与 base14 替代字形）、
JBIG2/JPX 图像解码接入（gobig2、go-jpeg2000、d-fuji/jpeg2000，
Apache-2.0），以及 OCR 路径接入（`AnalyzePage` 判定单张整页图保留
原生像素快路径；多图/图文混排/旋转裁切页整页渲染后 OCR，缺省 200 DPI，
`owl.WithRenderDPI` / CLI `-render-dpi` 可配）。

**语料冒烟**（`OWL_CORPUS_SMOKE=1 go test ./internal/pdf/raster/
-run TestRenderCorpusSmoke -v -count=1`，`/tmp/pdf-corpus` 为 pdf.js
`test/pdfs` 快照；每份 PDF 只渲染首页、72 DPI）：

| 项 | 数值 |
|---|---|
| 语料 PDF 文件 | 1127 |
| 可打开并取得页面 | 1106（打开失败 18 + 无页 3 = 与旧基线 21 失败同口径） |
| RenderPage 调用成功（0 panic/error） | **1106 / 1106（100%）** |
| 非空白首页 | 999 |
| 空白首页 | 107 |
| 冒烟总用时（Mac arm64） | ~55s |

- **补全批（同日）**：渐变着色 ShadingType 1/2/3 + FunctionType 0–4
  （含 PostScript 计算器）、平铺图案 PatternType 1 与渐变图案
  PatternType 2、16 种混合模式、ExtGState `/SMask`（Alpha/Luminosity
  软蒙版折入裁剪蒙版）、无 `/AP` 注释默认外观（Markup 四类 +
  Square/Circle/Line/Ink/Polygon/PolyLine/FreeText/Widget）、文本裁剪
  模式字形并集修复、Type0 嵌入式与预定义 CMap、Type1/Type2 seac；
  空白首页 129→107，`sh` 告警 5115→25、混合模式与平铺图案告警清零、
  图像解码失败 130→9。
- **空白首页构成**（`OWL_BLANK_OUT` 明细）：94 页无可报告降级项（多为
  空白/注释图标/非嵌入 CJK 字体样本/隐藏文本样本）；4 页图像解码失败
  （含 5 分量 JPX、异常 JPEG 等）；2 页仅网格渐变（ShadingType 4–7）
  等。对 107 页用 Ghostscript（36 DPI）抽查：52 页有 >20 个非白像素
  （网格渐变 4–7 2 页、被 32M 像素上限拦截的超大 JPX、异常 JPEG、
  非嵌入 CJK 字体/无嵌入字库、CID CFF 解析边界、个别 Type3/注释图标），
  其余为真空白或仅栅格边缘噪声。
- **与 Ghostscript 目检对照**（72 DPI，像素级/肉眼）：
  `160F-2019.pdf`（表单+注释外观流，含字段值与复选框状态）、
  `bug859204.pdf`（Type 1 嵌入字体）、`ArabicCIDTrueType.pdf`（CID
  TrueType 缺 cmap 兜底）、`bug1146106.pdf`（JPX 图片页）、
  `bitmap-composite-and-xnor.pdf`（JBIG2）等渲染内容与参考一致；
  `bug1919513.pdf` 等 cmap 缺失/唯有 MacRoman/Symbol cmap 的简单
  TrueType 子集字体经原始码兜底后修复。
- **OmniDocBench 快路径核对**：1651 页逐页 `AnalyzePage` 统计**全部**
  为单张整页图像（Images=1、ImageArea≥0.9、无文本/路径/注释）→ OCR
  仍走原生像素快路径，不引入整页渲染差异，既有 1651 页端到端基线
  （2026-12-18 content_list 刷新）不受影响。
- **降级边界（记录为警告，不失败）**：网格渐变 ShadingType 4–7、
  非嵌入 CJK 字体（无内置 CJK 替代字形）、被 32M 像素上限拦截的超大
  JPX、5 分量 JPX、异常 JPEG、CFF CID 解析边界、个别 Type3 测试、
  ICC 色彩管理精确转换（近似 sRGB）、透明组 isolated/knockout 语义
  （SMask 已折入裁剪蒙版，普通非隔离组合成）。
- **测试**：`gofmt -l .` 空、`go vet ./...` 通过、`go test ./... -count=1`
  全绿（含新增 raster 单测与 OCR 混排/多图/旋转映射单测）。

## 2026-12-18 · P3 渲染余项批（网格渐变/透明组/图像与字体容错）

承接同日「P3 页面渲染器起步批 + 补全批」的余项，本轮清偿：

**① 网格渐变 ShadingType 4–7**（新增 `internal/pdf/raster/mesh.go`）：
自由/格点 Gouraud 三角网（Type 4/5，flag 0/1/2 共享边）与 Coons/
张量积 Bezier 面片（Type 6/7，flag 0–3 共享边界，Type 6 内部 4 控制
点按 Coons 公式合成），面片按 TRIANGLE_DENSITY=20 细分为 3–20 段
格点双三角形（pdf.js 同参数）；支持 /Function（单输入域映射）与
/Decode 逐分量缩放；渲染按 2×2 子采样重心插值、像素带缓冲累积后
一次混合（透明组/图案填充共用）。单测覆盖 Type 4 共享边、Type 5
格点、Type 6/7 面片四角颜色、带 Function 的网格。顺带修正渐变图案
（PatternType 2）的 Matrix 基准：位于父内容流默认用户空间、不受内
容流 `cm` 影响（ISO 32000 8.7.3，GS 一致；此前被 `cm` 缩放）。

**② 透明组语义**（`group.go` + 画布改造）：页面画布改为透明底 +
绘制完成压平白底输出——非隔离组的混合模式按规范对真实背景合成
（此前白底不透明画布上 Difference/非隔离组系统性偏差）；Form
/Group /Transparency 走独立图层：隔离/敲除/灰度组或组对象带非平凡
alpha/混合模式时离屏渲染，非隔离组复制父画布当前内容为组内初始背
景、结束时按组 alpha/混合模式替换合成；敲除组（/K true）以组初始
背景为混合背景逐元素覆盖（后画敲除先画）；灰度组转灰度后合成。
GS 对照（pdf.js 透明组语料 17 文件首页 72 DPI）：transparency_group
MAE 11.3→2.9、knockout_smask 10.8→0.17、knockout_groups_test
7.7→5.5、perf_transparency_group_stacks 17.9→2.0、
perf_transparency_groups 6.1→1.0。

**③ 图像与滤镜容错**（`internal/pdf/raster/image.go`、
`internal/pdf/syntax/filter.go`）：
- **RunLengthDecode 字面量长度语义修复**：长度字节表示「后随
  字节数 −1」（RFC 2051/PDF 规范），此前按字面量 n 字节解码导致
  每个字面量包丢 1 字节——perf_codecs_legacy_filters 六图与 qpdf
  解码输出逐字节不一致，修复后 MD5 全部一致、整页与 GS 逐像素一致
  （MAE 0.0）。这是一处真 bug：所有含字面量包的 RunLength 流均受
  影响（文本路径 /Contents 未用该滤镜不受影响）。
- **TIFF Predictor 2（Predictor 2）分量步进修复**：差分累加按同色
  分量通道（步长 Colors）而非行内前一字节，且 /DecodeParms 按滤镜
  链位置 idx 取参（此前恒取首项，多滤镜链中第二滤镜的 Predictor
  落空）；PNG Predictor 同样改为逐滤镜生效。
- **流 Length=0 容错**：`/Length 0`（multiple-filters-length-zero
  等生成器输出）回退扫描 endstream。
- **JPX /SMaskInData**：1 直通 alpha、2 按 /Matte 反预乘（此前
  alpha 被丢弃、Matte 未处理，jpx_smaskindata 整页 MAE 41→0.84、
  frac>32 归零）；SMaskInData 时 `image.RGBA` 的 alpha 不再被
  toStraightRGBA 强制 255。
- **JPX DeviceN/Separation**：/ColorSpace 为 DeviceN/Separation 数
  组时改用 JPX 库浮点分量接口（支持任意分量数）解码并按 tint
  transform（FunctionType 4）逐像素变换到交替色彩空间——2/5 分量
  JPX 此前整体解码失败（jpx_numcomps/jpx_subsampling 的 DeviceN
  单元 MAE 87→0.1–0.2）。
- **超大 JPX 降分辨率解码**：超 32M 像素上限时按 ReduceResolution
  逐级减半到上限内（issue19517 12608×16806 从整页拒绝到正常渲染）。
- **截断 JPEG 容错**：缺 EOI（ffd9）时补上重试（issue12841_reduced
  全页 MAE 42→2.8）。

**④ 字体容错**（`internal/pdf/raster/font.go`、`type1.go`、`cff.go`）：
- CIDFontType0（FontFile3 CIDFontType0C）误嵌 OpenType/TrueType 时
  按 SFNT/TT 兜底解析（issue6782 OTTO 头、issue9949 TrueType 头，
  与 GS 对比 MAE 0.2/0.38）。
- CIDFontType0 的 FontFile 为裸 Type 1 时按内置 Encoding 数组做
  CID→字形名映射（新增 `parseType1Encoding` 解析 `dup N /name put`；
  issue11740_reduced 与 GS 渲染对齐）或误嵌 CFF 时按 CFF 解析
  （issue5751）。
- 简单字体嵌入 CFF 数据损坏时不再放弃绘制、回退 base14 替代字体
  （bug866395）。

**⑤ 页面资源合并**：页面自带残缺 /Resources（如仅有空 /XObject）
时不再遮蔽祖先 Pages 的 /Resources——页面字典优先、祖先链回退
（pdf.js issue5954 同款修复；issue5954 从字体缺失空白到正常出字）。

**⑥ Luminosity 软蒙版 /BC 缺省 backdrop**：按 11.6.5.2 取组色彩空
间初始值（/G 组 /CS DeviceCMYK 全零 = 白色；RGB/Gray = 黑），此前
一律按黑处理导致 CMYK 组软蒙版整体不可见（issue14200 修复后与 GS
暗像素 985 vs 994、MAE 3.3）。

**语料冒烟（pdf.js 1127 文件首页 72 DPI）**：RenderPage 成功
1106/1106 不变；空白首页 **107→94**；告警 `sh` 跳过 **25→1**
（唯一剩余 = issue22630 的 BitsPerCoordinate=0 病态声明）、图案渐
变解析失败 **7→0**、图像解码失败 **9→4**、CID 嵌入 CFF 解析失败
**2→0**、CID 嵌入 Type1 未支持 **2→0**、字体缺失 12→11、混合模式
告警保持 0。对剩余 94 页空白做 Ghostscript（36 DPI）对照：GS 有内
容而 owl 空白 **52→15 页**，剩余全部为已知边界类——非嵌入 CJK/CID
字体无内置替代字形（issue11555/issue12705/issue5801/issue2128r/
noembed-identity-2/perf_text_cjk_nonembedded 等）、非嵌入
ZapfDingbats 字形（issue15716）、截断内容流的查看器修复行为
（issue6069 流截断于字符串中间且无 Tj；issue3521 GS 自身报 Page
drawing error）、子集 TrueType 的空格码映射到含轮廓字形
（issue8234）。

透明组/网格渐变语料 GS 对照余项：jpx_numcomps/jpx_subsampling 中
无 ColorSpace 的原生多分量 JPX 与 SMaskInData=1 的 3 分量组合仍存
在色块差异（第三方 JPX 库对无 altCS 多分量码流按 NRGBA 输出的语义
差异）；knockout_groups_test 残余 5.5 MAE 来自敲除组内混合模式与
背景交互的细粒度差。

**测试**：新增网格渐变 4 组、透明组隔离/敲除/组 alpha 3 组、渐变
图案 CTM 无关性 1 组单测；`internal/pdf/syntax` RunLength/
Predictor 断言更新。`gofmt -l .` 空、`go vet ./...` 通过、
`go test ./... -count=1` 全绿；linux/amd64、windows/amd64 交叉编译
通过。OmniDocBench 1651 页 AnalyzePage 仍全部命中单张整页图快速路
径（Analyze 模式不触画布，基线不受影响）。

## 2026-12-18 · P3 渲染长尾收口批（非嵌入字体替代字形与容错）

承接同日「P3 渲染余项批」登记的余项：GS 对照 15 页「GS 有内容而 owl
空白」的可修项全部清偿。

**① 非嵌入 Type0/CID 字体替代字形**（`internal/pdf/raster/font.go` +
新增 `cjkfont.go`）：内嵌 Droid Sans Fallback（Apache-2.0，GS/MuPDF
的 CIDFSubst 回退同款字体，3.9MB，NOTICE 第 21 项）作替代字形来源；
CID→Unicode 复用文本路径同源语义——`font.Font` 按 /Encoding 名与
DescendantFont /CIDSystemInfo/Ordering 接线预定义 CMap（font 包新增
`AttachPredef` 公开调用与 `CIDToRune` 公开方法：ToUnicode 优先 →
Ordering 表 → 无映射源恒等直通，与 Decode 同口径），CID 惰性缓存为
rune 后经 Droid cmap→glyf 绘制；宽度沿用 PDF 声明（/W//DW）。受益
样本：issue11555（90ms-RKSJ-V+Japan1）、issue5801、issue2128r、
noembed-identity-2（Identity 恒等直通）、perf_text_cjk_nonembedded。

**② 非嵌入 Symbol/ZapfDingbats**（issue15716）：Go 基础字体无
dingbat 字形、此前替代直接放弃绘制；改用 Droid（dingbats 区覆盖
174/192，花色/勾叉/星形/项目符号全命中）。/Differences 的 Dingbats
专属字形名（aNN，AGL 不含且**名后缀与码位无算术关系**——a109 在
0xAB）由 gen-symbol.py 顺带生成 `dingbatsNames` 名表（重生成既有表
逐位不变，miss=0），font 包 `DingbatsNameRune` 仅限 ZapfDingbats
字体上下文调用（aNN 也是 Type 3 等字体的码位命名约定，全局映射会
张冠李戴）。

**③ 子集 TrueType 的 GID0 显式命中**（issue8234）：字体 cmap 只含
Symbol(3,0) 平台且把空格码 0x20 映射到 0xF020→GID0（构造者把 ä 的
复合字形藏在 .notdef 位）；此前 `glyphForPDFCode` 与 cmap add 闭包
把 GID0 当"查不到"丢弃。改法：add 闭包对 MacRoman/Symbol 表保留
GID0 条目（Unicode 表语义不变），`glyphForPDFCode` 返回显式命中
标志（码 ≤0 一律 miss，防 cmap 0→GID0 收尾段的噪声），glyphPath
显式命中时绘制 GID0 轮廓——与 pdf.js/GS 一致。ttFont/sfntFont 两
路径同步。

**④ 流 /Length 截断恢复**（`internal/pdf/syntax/doc.go`，issue6069）：
/Length 非零且不越界但声明位置不是 endstream（issue6069 的 /Length
43 截断于字符串中间且文件无 startxref）时，按 endstream 扫描恢复——
qpdf/GS 修复行为一致。正常文件每流仅多一次 O(1) 端点校验；xref
stream 读取路径（readRawStreamAt）不改（二进制条目截断表现为打开
失败而非空白，回归面不同）。issue6069 文本层 0→56 字符（此前整行
丢失），**同族样本 issue6108（ASCIIHexDecode + small Length）顺带
修复且与 poppler 100% 一致**。

**⑤ Type3 字形流颜色锁**（`internal/pdf/raster/interp.go`，issue12705）：
样本字形流以 `1 1 1 rg` 白色覆盖页面黑色致字形不可见；poppler/GS
一致忽略 Type3 字形流内的颜色算子（字形用调用时填充/描边色绘制，
poppler 实测画黑）。glyphPath 执行 CharProc 期间（t3Glyph 深度计数）
跳过 g/G/rg/RG/k/K/cs/CS/sc/scn/SC/SCN。

**语料冒烟（pdf.js 1127 文件首页 72 DPI）**：RenderPage 成功
1106/1106 不变（0 panic/error）；空白首页 **94→61**；告警无新增
类别（字体缺失 11、sh 1、图像解码 4、CID CFF 0 等与上批持平）。
**对剩余 61 页空白做 Ghostscript（36 DPI）对照：GS 有内容而 owl
空白 15→0 页**——61 页 GS 亦无内容（真空白/损坏/刻意样本）。目标
样本 owl vs GS 像素量级：issue8234 6396 vs 5975、issue12705 979 vs
1224（poppler 1029）、issue15716 18948 vs 15276、issue11555 538 vs
1224（字体风格差），目检字形/位置/平铺均一致（issue8234 的 ä 与 GS
逐像素同形）。

**文本路径全量对拍（owlcmp 1127，新旧二进制 worktree 同批对照）**：
不崩溃率 98.1%（21 失败）不变；干净 dump diff **1104/1106 逐字节
一致**，仅 issue6069（0→56 字符）与 issue6108（0→69 字符，同族
small Length 修复，与 poppler 100%）两处真收益；双侧有文本子集
410→412（两修复样本进入子集），trigram 93.8→93.6/反向 92.2→92.1/
相似度 82.0→81.5 的微降纯属分母扩大（短文本样本稀释），非退化。
透明组语料 GS MAE 复测（6 文件 36 DPI）新旧二进制逐位一致——本批
不触画布/混合路径，防回归通过。

**测试**：raster 新增 fallback_test.go 六组（非嵌入 predef 链/合成
Identity-H 中文/GID0/流恢复/dingbats 图案/Type3 颜色锁，样本入库
testdata/pdf/pdfjs-issue\*，SHA 记 testdata/README.md）；syntax 新增
TestStreamLengthRecovery（/Length 偏小恢复）。`gofmt -l .` 空、
`go vet ./...` 通过、`go test ./... -count=1` 全绿。OmniDocBench
1651 页 AnalyzePage 快路径不受影响（Analyze 不触画布）。

**余项**（登记入 AGENTS.md 欠账）：ICC 色彩管理精确转换与无 altCS
多分量 JPX / SMaskInData=1 的 3 分量组合色块差（第三方 JPX 库语义）
**按需再做**（2026-12-18 所有者明确：OCR 主路径影响小、纯保真收益）、
全页逐页语料渲染与 hayro 视觉回归对拍、公共渲染 API（所有者决策项）。

## 2026-12-18 · P3 公共渲染 API 批（全页验证 + owl.RenderPNG）

**全页逐页渲染验证**（`OWL_CORPUS_FULLPAGE=1` 门控测试，pdf.js 语料
1127 文件全部页面 72 DPI）：可打开 1106 文件共 **1985 页渲染成功
0 失败**（用时 1m23s）；空白页 108（首页口径 61 + 非首页新增，均为
fuzzed/autoprint/actions 类真空白或注释样本）；告警分布与首页口径
同类别无新增。P3 出口判据支撑从"首页"升级为**全页**。

**公共渲染 API `owl.RenderPage`**（`export_render.go`，所有者定夺
公开、走根包包装层路线不暴露对象层类型；初版 `RenderPNG` 绑定
PNG 编码，经 API 评审改为返回图像对象、编码由业务层选择）：

```go
type RenderPageResult struct {
    Image  *image.RGBA // 不透明白底位图（左上原点）
    PageW  float64     // 页面显示宽高（pt，经 /CropBox 与 /Rotate）
    PageH  float64
    Rotate int
}

func RenderPage(ctx context.Context, data []byte, page int,
    opts ...Option) (*RenderPageResult, error)
```

- 入参为完整 PDF 字节（与 `Parse` 同构），页码 1 起始、越界报错；
  选项复用 `WithRenderDPI`（缺省 200）与 `WithPassword`；返回位图
  与 pt 物理尺寸元数据，编码格式由业务层选择（渲染与编码分离）。
- **独立重新解析**：不挂在 `owl.Document` 上——Parse 产出的 IR 不
  持有对象层（syntax.Document 持有原始文件字节），若由 Document
  承载渲染会延长全部 Parse 用户的内存生命周期；渲染是低频独立
  操作，重新解析的成本（大 PDF 数秒）可接受。
- 定位声明：OCR 级保真（内容完整可读），色彩管理为近似
  （ICCBased 按分量数映射设备空间），README 降级边界同步更新。
- 回归测试 `export_render_test.go` 五组（基本渲染/页码越界/空输入/
  空密码加密样本/DPI 选项），`gofmt -l .` 空、`go vet ./...` 通过、
  `go test ./... -count=1` 全绿。
