// owlbench 命令行工具：olmOCR-Bench 评测运行器（AI2 OCR 基准的 Go
// 实现）。对语料中每份单页 PDF 以 owl 命令行抽取文本（SUT 可配），
// 按测试用例逐条判定，输出逐类与总评分。
//
// 评测语义对齐 allenai/olmocr 的 olmocr/bench/tests.py（2026-12 核对）：
//   - normalize_text：markdown 剥离 + 空白折叠 + NFC + 标点 ASCII 化
//   - present/absent：partial_ratio 模糊包含（阈值 = 1 - max_diffs/len）
//   - order：before/after 双 near-match（Levenshtein ≤ max_diffs）且序
//   - table：markdown + HTML 表格网格的格关系模糊判定
//   - format：heading/bold/italic 标记抽取（原文上做，非规范化文本）
//   - baseline：非空 + 尾部重复 ngram + 字符集白名单
//   - footnote：marker 多形态出现 + 前后文锚定
//   - math：KaTeX 渲染比对，Go 无移植——本运行器跳过并单独记账
//     （arxiv_math / old_scans_math 两类整体为 math，总评分按已实现
//     类别平均，基准登记见 docs/benchmarks.md）
//
// 用法：owlbench [-bench /tmp/olmocr-bench] [-sut "owl -format md"] [-P 4]
//
//	[-category multi_column] [-limit N] [-out results.json]
//
// 断点续跑：每页抽取结果缓存在 <bench>/md-cache/<sha>.md，重跑跳过
// 已缓存页（SUT 变更时删缓存目录）。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

type testcase struct {
	Type             string `json:"type"`
	ID               string `json:"id"`
	PDF              string `json:"pdf"`
	Page             int    `json:"page"`
	Text             string `json:"text"`
	Before           string `json:"before"`
	After            string `json:"after"`
	MaxDiffs         int    `json:"max_diffs"`
	Cell             string `json:"cell"`
	Up               string `json:"up"`
	Down             string `json:"down"`
	Left             string `json:"left"`
	Right            string `json:"right"`
	TopHeading       string `json:"top_heading"`
	LeftHeading      string `json:"left_heading"` // 表头锚（左列首格）
	Format           string `json:"format"`
	Marker           string `json:"marker"`
	BeforeMark       string `json:"appears_before_marker"`
	AfterMark        string `json:"appears_after_marker"`
	CaseSensitiveOff bool   `json:"case_sensitive"` // jsonl 显式 true = 关闭大小写折叠（原版缺省大小写敏感）
	FirstN           *int   `json:"first_n"`
	LastN            *int   `json:"last_n"`
	MaxLength        *int   `json:"max_length"`
	MaxLengthSkip    bool   `json:"max_length_skips_image_alt_tags"`
	MaxRepeats       int    `json:"max_repeats"`
	CheckDisallowed  *bool  `json:"check_disallowed_characters"`
}

type result struct {
	Category string `json:"category"`
	PDF      string `json:"pdf"`
	Type     string `json:"type"`
	Passed   bool   `json:"passed"`
	Reason   string `json:"reason,omitempty"`
}

func main() {
	bench := flag.String("bench", "/tmp/olmocr-bench/bench_data", "bench_data directory")
	sut := flag.String("sut", "", "SUT command template ({{pdf}} placeholder; default owl -format md -ocr)")
	par := flag.Int("P", runtime.NumCPU()/2+1, "SUT parallelism")
	category := flag.String("category", "", "run only these categories (comma separated)")
	limit := flag.Int("limit", 0, "max PDFs per category (0 = all)")
	outPath := flag.String("out", "", "result JSON output path")
	flag.Parse()

	cats := strings.Split(*category, ",")
	if *category == "" {
		cats = []string{"headers_footers", "long_tiny_text", "multi_column", "old_scans", "table_tests"}
	}

	// 收集各类别的 (pdf → 测试列表)。
	type pdfJob struct {
		cat   string
		pdf   string
		tests []testcase
	}
	jobs := map[string]*pdfJob{}
	var catOrder []string
	for _, cat := range cats {
		path := filepath.Join(*bench, cat+".jsonl")
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owlbench: skip %s (%v)\n", cat, err)
			continue
		}
		catOrder = append(catOrder, cat)
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var tc testcase
			if err := json.Unmarshal([]byte(line), &tc); err != nil {
				continue
			}
			key := cat + "/" + tc.PDF
			j := jobs[key]
			if j == nil {
				j = &pdfJob{cat: cat, pdf: filepath.Join(*bench, "pdfs", tc.PDF)}
				jobs[key] = j
			}
			j.tests = append(j.tests, tc)
		}
	}

	// 并发跑 SUT（结果缓存 md-cache/<sha>.md）。
	var pdfKeys []string
	for k := range jobs {
		pdfKeys = append(pdfKeys, k)
	}
	sort.Strings(pdfKeys)
	if *limit > 0 {
		perCat := map[string]int{}
		var kept []string
		for _, k := range pdfKeys {
			cat := jobs[k].cat
			if perCat[cat] >= *limit {
				continue
			}
			perCat[cat]++
			kept = append(kept, k)
		}
		pdfKeys = kept
	}

	cacheDir := filepath.Join(*bench, "md-cache")
	os.MkdirAll(cacheDir, 0o755)

	sem := make(chan struct{}, *par)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, k := range pdfKeys {
		j := jobs[k]
		sum := sha256.Sum256([]byte(j.pdf))
		cachePath := filepath.Join(cacheDir, hex.EncodeToString(sum[:8])+".md")
		if _, err := os.ReadFile(cachePath); err == nil {
			continue // 已缓存
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(j *pdfJob, cachePath string) {
			defer func() { <-sem; wg.Done() }()
			cmd := *sut
			if cmd == "" {
				exe, _ := os.Executable()
				cmd = filepath.Dir(exe) + "/owl -format md -ocr"
			}
			var full string
			if strings.Contains(cmd, "{{pdf}}") {
				full = strings.ReplaceAll(cmd, "{{pdf}}", shellQuote(j.pdf))
			} else {
				full = cmd + " " + shellQuote(j.pdf)
			}
			out, err := exec.Command("sh", "-c", full).CombinedOutput()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				fmt.Fprintf(os.Stderr, "owlbench: SUT failure %s: %v\n", j.pdf, err)
			}
			os.WriteFile(cachePath, out, 0o644)
		}(j, cachePath)
	}
	wg.Wait()

	// 逐测试判定。
	var results []result
	for _, k := range pdfKeys {
		j := jobs[k]
		sum := sha256.Sum256([]byte(j.pdf))
		cachePath := filepath.Join(cacheDir, hex.EncodeToString(sum[:8])+".md")
		text, err := os.ReadFile(cachePath)
		if err != nil {
			for _, tc := range j.tests {
				results = append(results, result{j.cat, tc.PDF, tc.Type, false, "SUT produced no output"})
			}
			continue
		}
		md := string(text)
		for _, tc := range j.tests {
			passed, reason := runTest(&tc, md)
			results = append(results, result{j.cat, tc.PDF, tc.Type, passed, reason})
		}
	}

	// 汇总：官方口径 = 各 jsonl 文件得分的平均（每文件内为通过占比）。
	fileScore := map[string]*[2]int{}
	var fileOrder []string
	for _, r := range results {
		s := fileScore[r.Category]
		if s == nil {
			s = &[2]int{}
			fileScore[r.Category] = s
			fileOrder = append(fileOrder, r.Category)
		}
		s[1]++
		if r.Passed {
			s[0]++
		}
	}
	sort.Strings(fileOrder)
	var overall float64
	implemented := 0
	for _, cat := range fileOrder {
		s := fileScore[cat]
		frac := 0.0
		if s[1] > 0 {
			frac = float64(s[0]) / float64(s[1])
		}
		fmt.Printf("%-16s %d/%d = %.3f\n", cat, s[0], s[1], frac)
		overall += frac
		implemented++
	}
	if implemented > 0 {
		overall /= float64(implemented)
	}
	fmt.Printf("OVERALL (%d categories implemented) = %.3f\n", implemented, overall)

	if *outPath != "" {
		outData, _ := json.MarshalIndent(map[string]any{
			"overall":      overall,
			"per_category": fileScore,
			"results":      results,
		}, "", "  ")
		os.WriteFile(*outPath, outData, 0o644)
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
