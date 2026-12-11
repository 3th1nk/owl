# testdata

回归样本按**格式分子目录**，不混放。根包测试直接以 `testdata/<格式>/...`
相对路径引用；语料类大文件（pdf.js 全集等）不入库，放本地临时目录
（位置由 tools/fetch-corpus.sh 的环境变量决定），完整性以清单固定
（tools/pdfjs-corpus.sha256，基线见 docs/benchmarks.md）。

```
testdata/
├── pdf/        # PDF 回归样本（加密、线性化、损坏等）
├── docx/       # （规划）DOCX 权威样本
├── xlsx/       # （规划）
├── pptx/       # （规划）
├── html/       # （规划）正文抽取夹具
├── markdown/   # （规划）
└── csv/ txt/   # （规划）
```

## 样本入库规则（新增权威样本时执行）

1. **许可核对**：只收许可明确允许再分发的样本（ECMA-376 附录样例、
   CommonMark spec、项目自带 Apache/MIT 夹具等）；来源与许可登记进
   NOTICE，每个样本记 SHA-256（design.md 第十一章资产登记）。
2. **最小化**：优先小而专的样本（一个文件只覆盖一类行为），不入
   超大文件；二进制样本压缩收益低，不额外打包。
3. **命名**：`<来源或场景>-<特征>.<ext>`，如 `pdf-rc4.pdf`、
   `ecma376-styles.docx`；同一来源的系列样本共用来源前缀。
4. **测试锁定**：样本入库时同批加测试断言（至少解析成功 + 关键
   内容），防止样本只占目录不被使用。

## 候选权威来源（待各格式批次落地时逐项核对）

- PDF：pdf.js test/pdfs 精选（Apache-2.0，已在 /tmp 全量语料中）、
  pypdf 生成的加密样本（现有 pdf-rc4/pdf-aes 即此来源）。
- DOCX/XLSX/PPTX：ECMA-376 官方附录样例、OOXML 系列夹具。
- HTML：mozilla/readability 的测试页（Apache-2.0）。
- Markdown：CommonMark spec.json 452 例（MIT）。
