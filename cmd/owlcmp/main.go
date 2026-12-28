// owlcmp comparison command: quantifies character-level recall of owl text
// extraction against reference text (trigram coverage: forward = reference
// trigrams covered by owl, reverse = owl trigrams covered by reference) and
// edit-distance similarity.
// Usage: owlcmp [-pdftotext path | -refdir dir] [-ext ext-list] <corpus dir>
// Reference defaults to poppler's pdftotext; -refdir reads pre-generated
// external reference text instead (produced by tools/docling-ref.py:
// docling-parse / docling backends).
// Baseline records are in docs/benchmarks.md.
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

// poppler pdftotext path: prefer the Homebrew original to avoid behavior differences from the preinstalled build.
const defaultPdftotext = "/opt/homebrew/bin/pdftotext"

type result struct {
	name            string // path relative to the corpus dir (-refdir mode maps references by this)
	owlChars        int
	refChars        int // reference character count (poppler or external reference from -refdir)
	trigramCoverage float64
	reverseCoverage float64 // fraction of owl trigrams covered by the reference
	similarity      float64 // edit-distance similarity: 1 - dist/max(len)
	err             string
}

func main() {
	pdftotext := flag.String("pdftotext", defaultPdftotext, "path to the pdftotext executable")
	refdir := flag.String("refdir", "", "external reference text directory: replaces pdftotext, reads <name-without-ext>.txt by corpus relative path (produced by tools/docling-ref.py)")
	exts := flag.String("ext", ".pdf", "extensions to compare, comma separated")
	password := flag.String("password", "", "password for encrypted documents (owl side)")
	timeoutSec := flag.Int("timeout", 30, "per-file watchdog timeout in seconds")
	parallel := flag.Int("P", runtime.NumCPU(), "parallel workers")
	full := flag.Bool("full", false, "summary output (large corpora): totals / failure list / text subset means / worst list")
	noNotes := flag.Bool("no-notes", false, "exclude notes-layer text on the owl side (LayerNotes; for P1 metric alignment, docling text export has no notes)")
	dumpDir := flag.String("dump", "", "export owl text to a directory only (no comparison); combine with -no-notes for tools/p1-align.py normalized comparison")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owlcmp: compare owl text extraction against reference text\n\nUsage: owlcmp [-pdftotext path | -refdir dir] [-ext exts] [-password pwd] [-timeout sec] [-P n] [-full] <corpus dir>\n")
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
	// -dump: only export owl-side text to a directory (<name>.txt, may use
	// -no-notes) for the P1 alignment script to normalize both sides by the
	// same rules before comparing.
	if *dumpDir != "" {
		if err := dumpOwlTexts(dir, *exts, *password, *timeoutSec, *parallel, *noNotes, *dumpDir); err != nil {
			fmt.Fprintf(os.Stderr, "owlcmp: export: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Recursive walk: the corpus may contain subdirectories (-refdir reference paths map by relative path).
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
		fmt.Fprintf(os.Stderr, "owlcmp: read corpus directory: %v\n", err)
		os.Exit(1)
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Fprintf(os.Stderr, "owlcmp: no corpus files matching -ext %s\n", *exts)
		os.Exit(1)
	}

	// Concurrent comparison: files are independent; results are filled by index to keep output order deterministic.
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

	fmt.Printf("%-46s %9s %9s %8s %8s %8s\n", "sample", "owl chars", "ref chars", "coverage", "reverse", "similar")
	var sum, sumRev, sumSim float64
	var n int
	for _, r := range results {
		if r.err != "" {
			fmt.Printf("%-46s error: %s\n", r.name, r.err)
			continue
		}
		fmt.Printf("%-46s %9d %9d %7.1f%% %7.1f%% %7.1f%%\n", r.name, r.owlChars, r.refChars, r.trigramCoverage*100, r.reverseCoverage*100, r.similarity*100)
		sum += r.trigramCoverage
		sumRev += r.reverseCoverage
		sumSim += r.similarity
		n++
	}
	if n > 0 {
		fmt.Printf("\nMean: trigram coverage %.1f%%, reverse coverage %.1f%%, edit-distance similarity %.1f%% (%d samples)\n",
			sum/float64(n)*100, sumRev/float64(n)*100, sumSim/float64(n)*100, n)
	}
}

// printSummary prints the full-corpus summary (-full): layered convention -- owl
// parse-failure list (tolerant-layer no-crash rate), mean agreement on the
// both-sides-have-text (>= 20 chars) subset, single-side/empty counts and
// worst-coverage list.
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

	fmt.Printf("total files %d\n", len(results))
	fmt.Printf("owl parse failures %d (no-crash rate %.1f%%)\n", len(owlErrs),
		float64(len(results)-len(owlErrs))/float64(len(results))*100)
	for _, r := range owlErrs {
		fmt.Printf("  %s: %s\n", r.name, strings.TrimPrefix(r.err, "owl: "))
	}
	fmt.Printf("reference failures %d\n", len(refErrs))
	for _, r := range refErrs {
		fmt.Printf("  %s: %s\n", r.name, strings.TrimPrefix(strings.TrimPrefix(r.err, "poppler: "), "ref: "))
	}

	var sum, sumRev, sumSim float64
	for _, r := range textRows {
		sum += r.trigramCoverage
		sumRev += r.reverseCoverage
		sumSim += r.similarity
	}
	if len(textRows) > 0 {
		fmt.Printf("both-sided text subset %d: trigram coverage %.1f%%, reverse coverage %.1f%%, similarity %.1f%%\n",
			len(textRows), sum/float64(len(textRows))*100, sumRev/float64(len(textRows))*100, sumSim/float64(len(textRows))*100)
	} else {
		fmt.Println("both-sided text subset 0")
	}
	fmt.Printf("owl-only text %d, ref-only text %d, both empty %d\n", owlOnly, refOnly, bothEmpty)

	sort.Slice(textRows, func(i, j int) bool { return textRows[i].trigramCoverage < textRows[j].trigramCoverage })
	fmt.Println("worst coverage 20:")
	for i, r := range textRows {
		if i >= 20 {
			break
		}
		fmt.Printf("  %-46s %9d %9d %7.1f%% %7.1f%% %7.1f%%\n", r.name, r.owlChars, r.refChars, r.trigramCoverage*100, r.reverseCoverage*100, r.similarity*100)
	}
}

// compareOne extracts both sides and computes coverage for one sample. When
// refdir is non-empty, reference text comes from <refdir>/<rel without
// extension>.txt; otherwise it invokes pdftotext.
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
			r.err = "ref: " + err.Error()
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

// extractOwl extracts text with the root package API under a watchdog timeout.
// The PDF path checks ctx (cancellation returns an error and keeps collected
// glyphs); light-format backends do not check it, and after a timeout the parse
// goroutine keeps running until done -- light formats parse in linear time,
// which is acceptable.
func extractOwl(ctx context.Context, path, password string, timeout time.Duration, noNotes bool) (string, error) {
	type outcome struct {
		text string
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		// owl still has unresolved panic sites internally (the corpus batch fixed
		// two: nil parser and parseNumber EOF): fall back to an error row per file
		// so the batch completes.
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

// dumpOwlTexts exports owl text for the corpus to outDir (<relative path>.txt).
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
				return // failed samples produce no output (the alignment script treats them as missing)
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

// owlTextProj is the text projection; noNotes excludes the notes layer (P1
// alignment convention: docling text export excludes PPTX notes).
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
			b.WriteString(tableLinesDeep(n.Table) + "\n\n")
		case owl.LabelPicture:
			if n.Media != nil && n.Media.Desc != "" {
				b.WriteString(n.Media.Desc + "\n\n")
			}
		}
		return true
	})
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// tableLines joins table rows with tabs (same shape as owl.Text table
// projection), recursing into nested tables appended after the owning cell's
// row text (owl.Text flattens nested tables per cell as extra lines).
func tableLinesDeep(td *owl.TableData) string {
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
		for j := range row {
			for _, nt := range row[j].NestedTables {
				if deep := tableLinesDeep(nt); deep != "" {
					rows = append(rows, deep)
				}
			}
		}
	}
	return strings.TrimRight(strings.Join(rows, "\n"), "\n")
}

// extractReference gets reference text: when refdir is non-empty, read a
// pre-generated file (missing = reference failure); otherwise invoke pdftotext
// (ctx timeout kills the process).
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
		// pdftotext may emit partial output for corrupt files: tolerate it if non-empty.
		if ee, ok := err.(*exec.ExitError); ok && len(out) > 0 {
			_ = ee
			return string(out), nil
		}
		return "", err
	}
	return string(out), nil
}

// normalize normalizes text: collapse whitespace (comparison only cares about the character sequence).
func normalize(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// similarity computes edit-distance similarity: 1 - dist/max(len).
// Two-row rolling-array Levenshtein; very long texts are truncated to maxCompareRunes.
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

// levenshtein is the two-row rolling-array edit distance.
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

// coverage computes the fraction of reference (ref) character trigrams covered
// in test text. Falls back to character-set coverage when ref is too short.
func coverage(ref, test string) float64 {
	refR := []rune(ref)
	testR := []rune(test)
	if len(refR) == 0 || len(testR) == 0 {
		return 0
	}
	if len(refR) < 3 {
		// Short reference: per-character set coverage.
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
