// owlcmp 对拍命令：以 poppler 的 pdftotext 输出为参照，量化 owl
// 文本提取的字符级召回（trigram 覆盖率，O(n) 近似相似度）。
// 用法：owlcmp [-pdftotext 路径] <语料目录>
// 基线记录见 docs/benchmarks.md；编辑距离精确对拍为后续批次。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/3th1nk/owl"
)

// poppler 的 pdftotext 路径：优先 homebrew 原版，避免预装版行为差异。
const defaultPdftotext = "/opt/homebrew/bin/pdftotext"

type result struct {
	name            string
	owlChars        int
	popplerChars    int
	trigramCoverage float64
	similarity      float64 // 编辑距离相似度：1 - dist/max(len)
	err             string
}

func main() {
	pdftotext := flag.String("pdftotext", defaultPdftotext, "pdftotext 可执行文件路径")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owlcmp：owl 与 poppler 的文本提取对拍\n\n用法：owlcmp [-pdftotext 路径] <语料目录>\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	dir := flag.Arg(0)

	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "owlcmp: 读取语料目录失败: %v\n", err)
		os.Exit(1)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Fprintln(os.Stderr, "owlcmp: 语料目录中没有 PDF")
		os.Exit(1)
	}

	var results []result
	for _, name := range names {
		results = append(results, compareOne(filepath.Join(dir, name), name, *pdftotext))
	}

	// 汇总输出。
	fmt.Printf("%-46s %9s %9s %8s %8s\n", "样本", "owl字符", "pp字符", "覆盖", "相似")
	var sum, sumSim float64
	var n int
	for _, r := range results {
		if r.err != "" {
			fmt.Printf("%-46s 错误: %s\n", r.name, r.err)
			continue
		}
		fmt.Printf("%-46s %9d %9d %7.1f%% %7.1f%%\n", r.name, r.owlChars, r.popplerChars, r.trigramCoverage*100, r.similarity*100)
		sum += r.trigramCoverage
		sumSim += r.similarity
		n++
	}
	if n > 0 {
		fmt.Printf("\n均值：trigram 覆盖 %.1f%%，编辑距离相似度 %.1f%%（%d 个样本）\n",
			sum/float64(n)*100, sumSim/float64(n)*100, n)
	}
}

// compareOne 对单个样本执行两侧提取与覆盖率计算。
func compareOne(path, name, pdftotext string) result {
	r := result{name: name}

	owlText, err := extractOwl(path)
	if err != nil {
		r.err = "owl: " + err.Error()
		return r
	}
	ppText, err := extractPoppler(path, pdftotext)
	if err != nil {
		r.err = "poppler: " + err.Error()
		return r
	}

	nOwl := normalize(owlText)
	nPp := normalize(ppText)
	r.owlChars = len([]rune(nOwl))
	r.popplerChars = len([]rune(nPp))
	r.trigramCoverage = coverage(nPp, nOwl)
	r.similarity = similarity(nPp, nOwl)
	return r
}

// extractOwl 用根包 API 提取文本。
func extractOwl(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	doc, err := owl.Parse(context.Background(), owl.NewSource(filepath.Base(path), f))
	if err != nil {
		return "", err
	}
	return owl.Text(doc), nil
}

// extractPoppler 调 pdftotext 提取参照文本。
func extractPoppler(path, pdftotext string) (string, error) {
	out, err := exec.Command(pdftotext, "-enc", "UTF-8", path, "-").Output()
	if err != nil {
		// pdftotext 对损坏文件也可能带部分输出：有输出则容忍。
		if ee, ok := err.(*exec.ExitError); ok && len(out) > 0 {
			_ = ee
			return string(out), nil
		}
		return "", err
	}
	return string(out), nil
}

// normalize 归一化文本：压缩空白（比较只关心字符序列）。
func normalize(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// similarity 计算编辑距离相似度：1 - dist/max(len)。
// 两行滚动数组 Levenshtein；超长文本截断到 maxCompareRunes。
func similarity(ref, test string) float64 {
	const maxCompareRunes = 50_000
	refR := []rune(ref)
	testR := []rune(test)
	if len(refR) > maxCompareRunes {
		refR = refR[:maxCompareRunes]
	}
	if len(testR) > maxCompareRunes {
		testR = testR[:maxCompareRunes]
	}
	if len(refR) == 0 && len(testR) == 0 {
		return 1
	}
	if len(refR) == 0 || len(testR) == 0 {
		return 0
	}
	maxLen := len(refR)
	if len(testR) > maxLen {
		maxLen = len(testR)
	}
	dist := levenshtein(refR, testR)
	return 1 - float64(dist)/float64(maxLen)
}

// levenshtein 两行滚动数组的编辑距离。
func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = minInt(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func minInt(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// coverage 计算参照文本（ref）的字符三元组在 test 文本中的覆盖比例。
// ref 过短时退化为字符集合覆盖。
func coverage(ref, test string) float64 {
	refR := []rune(ref)
	testR := []rune(test)
	if len(refR) == 0 || len(testR) == 0 {
		return 0
	}
	if len(refR) < 3 {
		// 短参照：逐字符集合覆盖。
		set := map[rune]bool{}
		for _, r := range testR {
			set[r] = true
		}
		hit := 0
		for _, r := range refR {
			if set[r] {
				hit++
			}
		}
		return float64(hit) / float64(len(refR))
	}
	testTri := map[string]bool{}
	for i := 0; i+3 <= len(testR); i++ {
		testTri[string(testR[i:i+3])] = true
	}
	total, hit := 0, 0
	for i := 0; i+3 <= len(refR); i++ {
		total++
		if testTri[string(refR[i:i+3])] {
			hit++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hit) / float64(total)
}
