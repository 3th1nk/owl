// owlcmp 对拍命令：以参照文本量化 owl 文本提取的字符级召回（trigram
// 覆盖率：正向 = 参照的 trigram 被 owl 覆盖，反向 = owl 的 trigram 被
// 参照覆盖）与编辑距离相似度。
// 用法：owlcmp [-pdftotext 路径 | -refdir 目录] [-ext 扩展名列表] <语料目录>
// 参照缺省为 poppler 的 pdftotext；-refdir 改读预生成的外部参照文本
// （tools/docling-ref.py 产出：docling-parse / docling 后端）。
// 基线记录见 docs/benchmarks.md。
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/3th1nk/owl"
)

// poppler 的 pdftotext 路径：优先 homebrew 原版，避免预装版行为差异。
const defaultPdftotext = "/opt/homebrew/bin/pdftotext"

type result struct {
	name            string // 相对语料目录的路径（-refdir 模式下参照按此对应）
	owlChars        int
	refChars        int // 参照侧字符数（poppler 或 -refdir 指定的外部参照）
	trigramCoverage float64
	reverseCoverage float64 // owl 的 trigram 被参照覆盖的比例
	similarity      float64 // 编辑距离相似度：1 - dist/max(len)
	err             string
}

func main() {
	pdftotext := flag.String("pdftotext", defaultPdftotext, "pdftotext 可执行文件路径")
	refdir := flag.String("refdir", "", "外部参照文本目录：替代 pdftotext，按语料相对路径读 <文件名去扩展名>.txt（tools/docling-ref.py 产出）")
	exts := flag.String("ext", ".pdf", "参与对拍的扩展名，逗号分隔")
	password := flag.String("password", "", "加密文档的密码（owl 侧）")
	timeoutSec := flag.Int("timeout", 30, "单文件看门狗超时秒数")
	parallel := flag.Int("P", runtime.NumCPU(), "并发 worker 数")
	full := flag.Bool("full", false, "汇总输出（大语料）：总数 / 失败清单 / 文本子集均值 / 最差清单")
	noNotes := flag.Bool("no-notes", false, "owl 侧排除备注层文本（LayerNotes；P1 口径对齐用，docling 文本导出不含备注）")
	dumpDir := flag.String("dump", "", "只导出 owl 文本到目录（不对比），配合 -no-notes 供 tools/p1-align.py 归一化比较")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owlcmp：owl 文本提取与参照文本的对拍\n\n用法：owlcmp [-pdftotext 路径 | -refdir 目录] [-ext 扩展名列表] [-password 密码] [-timeout 秒] [-P 并发] [-full] <语料目录>\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	dir := flag.Arg(0)

	extSet := map[string]bool{}
	for _, e := range strings.Split(*exts, ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			extSet["."+strings.TrimPrefix(e, ".")] = true
		}
	}
	// -dump：只导出 owl 侧文本到目录（<名字>.txt，可带 -no-notes），
	// 供 P1 口径对齐脚本做两侧同规则归一化后比较。
	if *dumpDir != "" {
		if err := dumpOwlTexts(dir, *exts, *password, *timeoutSec, *parallel, *noNotes, *dumpDir); err != nil {
			fmt.Fprintf(os.Stderr, "owlcmp: 导出失败: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// 递归枚举：语料可带子目录（-refdir 的参照路径按相对路径对应）。
	var names []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && extSet[strings.ToLower(filepath.Ext(d.Name()))] {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "owlcmp: 读取语料目录失败: %v\n", err)
		os.Exit(1)
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Fprintf(os.Stderr, "owlcmp: 语料目录中没有匹配 -ext %s 的文件\n", *exts)
		os.Exit(1)
	}

	// 并发对拍：文件间独立，结果按下标回填保持输出顺序确定。
	var results = make([]result, len(names))
	timeout := time.Duration(*timeoutSec) * time.Second
	workers := *parallel
	if workers <= 0 || workers > len(names) {
		workers = len(names)
		if workers > 16 {
			workers = 16
		}
	}
	idx := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				results[i] = compareOne(filepath.Join(dir, filepath.FromSlash(names[i])), names[i], *pdftotext, *refdir, *password, timeout, *noNotes)
			}
		}()
	}
	for i := range names {
		idx <- i
	}
	close(idx)
	wg.Wait()

	if *full {
		printSummary(results)
		return
	}

	// 汇总输出。
	fmt.Printf("%-46s %9s %9s %8s %8s %8s\n", "样本", "owl字符", "ref字符", "覆盖", "反向", "相似")
	var sum, sumRev, sumSim float64
	var n int
	for _, r := range results {
		if r.err != "" {
			fmt.Printf("%-46s 错误: %s\n", r.name, r.err)
			continue
		}
		fmt.Printf("%-46s %9d %9d %7.1f%% %7.1f%% %7.1f%%\n", r.name, r.owlChars, r.refChars, r.trigramCoverage*100, r.reverseCoverage*100, r.similarity*100)
		sum += r.trigramCoverage
		sumRev += r.reverseCoverage
		sumSim += r.similarity
		n++
	}
	if n > 0 {
		fmt.Printf("\n均值：trigram 覆盖 %.1f%%，反向覆盖 %.1f%%，编辑距离相似度 %.1f%%（%d 个样本）\n",
			sum/float64(n)*100, sumRev/float64(n)*100, sumSim/float64(n)*100, n)
	}
}

// printSummary 输出全量语料的汇总（-full）：分层口径——owl 解析失败
// 清单（容错层不崩溃率）、双侧均有文本（≥20 字符）子集的一致率均值、
// 单侧/零文本计数与覆盖最差清单。
func printSummary(results []result) {
	const textThreshold = 20
	var owlErrs, refErrs, textRows []result
	owlOnly, refOnly, bothEmpty := 0, 0, 0
	for _, r := range results {
		if r.err != "" {
			if strings.HasPrefix(r.err, "owl:") {
				owlErrs = append(owlErrs, r)
			} else {
				refErrs = append(refErrs, r)
			}
			continue
		}
		hasOwl, hasRef := r.owlChars >= textThreshold, r.refChars >= textThreshold
		switch {
		case hasOwl && hasRef:
			textRows = append(textRows, r)
		case hasOwl:
			owlOnly++
		case hasRef:
			refOnly++
		default:
			bothEmpty++
		}
	}

	fmt.Printf("总文件数 %d\n", len(results))
	fmt.Printf("owl 解析失败 %d（不崩溃率 %.1f%%）\n", len(owlErrs),
		float64(len(results)-len(owlErrs))/float64(len(results))*100)
	for _, r := range owlErrs {
		fmt.Printf("  %s: %s\n", r.name, strings.TrimPrefix(r.err, "owl: "))
	}
	fmt.Printf("参照失败 %d\n", len(refErrs))
	for _, r := range refErrs {
		fmt.Printf("  %s: %s\n", r.name, strings.TrimPrefix(strings.TrimPrefix(r.err, "poppler: "), "参照: "))
	}

	var sum, sumRev, sumSim float64
	for _, r := range textRows {
		sum += r.trigramCoverage
		sumRev += r.reverseCoverage
		sumSim += r.similarity
	}
	if len(textRows) > 0 {
		fmt.Printf("双侧有文本子集 %d：trigram 覆盖 %.1f%%，反向覆盖 %.1f%%，相似度 %.1f%%\n",
			len(textRows), sum/float64(len(textRows))*100, sumRev/float64(len(textRows))*100, sumSim/float64(len(textRows))*100)
	} else {
		fmt.Println("双侧有文本子集 0")
	}
	fmt.Printf("仅 owl 有文本 %d，仅参照有文本 %d，双侧无文本 %d\n", owlOnly, refOnly, bothEmpty)

	sort.Slice(textRows, func(i, j int) bool { return textRows[i].trigramCoverage < textRows[j].trigramCoverage })
	fmt.Println("覆盖最差 20：")
	for i, r := range textRows {
		if i >= 20 {
			break
		}
		fmt.Printf("  %-46s %9d %9d %7.1f%% %7.1f%% %7.1f%%\n", r.name, r.owlChars, r.refChars, r.trigramCoverage*100, r.reverseCoverage*100, r.similarity*100)
	}
}

// compareOne 对单个样本执行两侧提取与覆盖率计算。refdir 非空时参照
// 文本取自 <refdir>/<rel 去扩展名>.txt，否则调 pdftotext。
func compareOne(path, rel, pdftotext, refdir, password string, timeout time.Duration, noNotes bool) result {
	r := result{name: rel}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	owlText, err := extractOwl(ctx, path, password, timeout, noNotes)
	if err != nil {
		r.err = "owl: " + err.Error()
		return r
	}
	refText, err := extractReference(ctx, path, rel, pdftotext, refdir)
	if err != nil {
		r.err = "poppler: " + err.Error()
		if refdir != "" {
			r.err = "参照: " + err.Error()
		}
		return r
	}

	nOwl := normalize(owlText)
	nRef := normalize(refText)
	r.owlChars = len([]rune(nOwl))
	r.refChars = len([]rune(nRef))
	r.trigramCoverage = coverage(nRef, nOwl)
	r.reverseCoverage = coverage(nOwl, nRef)
	r.similarity = similarity(nRef, nOwl)
	return r
}

// extractOwl 用根包 API 提取文本，带看门狗超时。PDF 路径检查 ctx（取消
// 即返回错误并保留已收集字形）；轻格式后端不检查，超时后解析 goroutine
// 继续运行至结束——轻格式解析为线性时间，可接受。
func extractOwl(ctx context.Context, path, password string, timeout time.Duration, noNotes bool) (string, error) {
	type outcome struct {
		text string
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		// owl 内部仍有未排查净的 panic 点（语料批已修 nil 解析器与
		// parseNumber EOF 两处）：单文件兜底转错误行，保证批次跑完。
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{"", fmt.Errorf("internal panic: %v", r)}
			}
		}()
		f, err := os.Open(path)
		if err != nil {
			ch <- outcome{"", err}
			return
		}
		defer f.Close()
		doc, err := owl.Parse(ctx, owl.NewSource(filepath.Base(path), f), owl.WithPassword(password))
		if err != nil {
			ch <- outcome{"", err}
			return
		}
		ch <- outcome{owlTextProj(doc, noNotes), nil}
	}()
	select {
	case o := <-ch:
		return o.text, o.err
	case <-ctx.Done():
		return "", fmt.Errorf("parse timeout (%v; goroutine keeps running if the backend ignores ctx)", timeout)
	}
}

// dumpOwlTexts 导出语料的 owl 文本到 outDir（<相对路径>.txt）。
func dumpOwlTexts(dir, exts, password string, timeoutSec, parallel int, noNotes bool, outDir string) error {
	extSet := map[string]bool{}
	for _, e := range strings.Split(exts, ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			extSet["."+strings.TrimPrefix(e, ".")] = true
		}
	}
	var names []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && extSet[strings.ToLower(filepath.Ext(d.Name()))] {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no corpus files matching %s", exts)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	errCh := make(chan error, len(names))
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
			defer cancel()
			text, err := extractOwl(ctx, filepath.Join(dir, filepath.FromSlash(name)), password, time.Duration(timeoutSec)*time.Second, noNotes)
			if err != nil {
				return // 失败样本不产出（对齐脚本按缺失处理）
			}
			out := filepath.Join(outDir, filepath.FromSlash(name)+".txt")
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				errCh <- err
				return
			}
			if err := os.WriteFile(out, []byte(text), 0o644); err != nil {
				errCh <- err
			}
		}(name)
	}
	wg.Wait()
	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

// owlTextProj 文本投影；noNotes 时排除备注层（P1 口径对齐：docling
// 的文本导出不包含 PPTX 备注）。
func owlTextProj(doc *owl.Document, noNotes bool) string {
	if !noNotes {
		return owl.Text(doc)
	}
	var b strings.Builder
	owl.Walk(doc, func(n *owl.Node) bool {
		if n.Layer == owl.LayerNotes {
			return false
		}
		switch n.Type {
		case owl.LabelTitle, owl.LabelSectionHeader, owl.LabelText, owl.LabelCode, owl.LabelFormula, owl.LabelUnknown, owl.LabelListItem:
			if n.Text != "" {
				b.WriteString(n.Text + "\n\n")
			}
		case owl.LabelTable:
			b.WriteString(tableLines(n.Table) + "\n\n")
		case owl.LabelPicture:
			if n.Media != nil && n.Media.Desc != "" {
				b.WriteString(n.Media.Desc + "\n\n")
			}
		}
		return true
	})
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// tableLines 表格按行制表符拼接（与 owl.Text 的表格投影同形）。
func tableLines(td *owl.TableData) string {
	if td == nil {
		return ""
	}
	var rows []string
	for _, row := range td.Cells {
		cells := make([]string, len(row))
		for j, c := range row {
			cells[j] = strings.ReplaceAll(c.Text, "\n", " ")
		}
		rows = append(rows, strings.Join(cells, "\t"))
	}
	return strings.TrimRight(strings.Join(rows, "\n"), "\n")
}

// extractReference 取参照文本：refdir 非空时读预生成文件（缺失即参照
// 失败），否则调 pdftotext（ctx 超时杀进程）。
func extractReference(ctx context.Context, path, rel, pdftotext, refdir string) (string, error) {
	if refdir != "" {
		refPath := filepath.Join(refdir, strings.TrimSuffix(rel, filepath.Ext(rel))+".txt")
		data, err := os.ReadFile(refPath)
		if err != nil {
			return "", fmt.Errorf("missing reference text: %w", err)
		}
		return string(data), nil
	}
	out, err := exec.CommandContext(ctx, pdftotext, "-enc", "UTF-8", path, "-").Output()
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
