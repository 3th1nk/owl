// perf-bench measures owl's parse-side performance and resource usage on a
// dedicated Linux machine (milestone B baseline). Each iteration runs owl in
// a fresh child process, so peak RSS is a per-run high-water mark and
// allocation counters are uncontaminated; the parent aggregates medians and
// checks that the content digest is identical across iterations (determinism
// guard against accidental dead-code elimination of the parse).
//
// Synthetic corpus (gen) is deterministic; scanned-page scenarios point at
// existing corpus directories via a plan file.
//
// Usage:
//
//	perf-bench gen -out DIR [-pdf 8,100,1000] [-xlsx 10000,100000] [-docx-mb 10,100] [-zip 200,1000]
//	perf-bench run -plan plan.json -o results.json [-timeout 15m]
//	perf-bench child -plan-file FILE   (internal; one JSON line on stdout)
//
// Time-to-first-result is not measured: JSONL export exists but parsing
// still reads the whole input today, so there is no incremental path to
// observe yet (ROADMAP B revisits this after incremental processing).
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

// ---------------------------------------------------------------- plan types

type planFile struct {
	Root      string     `json:"root"`
	Scenarios []scenario `json:"scenarios"`
}

type scenario struct {
	Name          string   `json:"name"`
	Files         []string `json:"files"`                     // input paths, relative to Root
	Recursion     int      `json:"recursion,omitempty"`       // WithRecursion depth
	OCR           bool     `json:"ocr,omitempty"`             // WithOCR (embedded small models)
	CancelAfterMs int      `json:"cancel_after_ms,omitempty"` // cancel the parse after N ms
	Workers       int      `json:"workers,omitempty"`         // concurrent children per iteration
	Iters         int      `json:"iters"`
}

type childResult struct {
	Scenario        string  `json:"scenario"`
	WallMs          float64 `json:"wall_ms"`
	CPUMs           float64 `json:"cpu_ms"`
	PeakRSSKB       int64   `json:"peak_rss_kb"`
	AllocBytes      int64   `json:"alloc_bytes"`
	NumGC           uint32  `json:"num_gc"`
	EngineInitMs    float64 `json:"engine_init_ms,omitempty"`
	CancelLatencyMs float64 `json:"cancel_latency_ms,omitempty"`
	CancelError     string  `json:"cancel_error,omitempty"`
	Error           string  `json:"error,omitempty"`
	Nodes           int     `json:"nodes"`
	TextBytes       int64   `json:"text_bytes"`
	Tables          int     `json:"tables"`
	Media           int     `json:"media"`
}

type aggregate struct {
	Name            string   `json:"name"`
	Iters           int      `json:"iters"`
	Workers         int      `json:"workers,omitempty"`
	WallMs          summary  `json:"wall_ms"`
	CPUMs           summary  `json:"cpu_ms"`
	PeakRSSKB       rss      `json:"peak_rss_kb"`
	AllocMB         summary  `json:"alloc_mb"`
	NumGC           gcSum    `json:"num_gc"`
	EngineInitMs    float64  `json:"engine_init_ms,omitempty"`
	CancelLatencyMs float64  `json:"cancel_latency_ms,omitempty"`
	Digest          digest   `json:"digest"`
	DigestStable    bool     `json:"digest_stable"`
	Errors          []string `json:"errors,omitempty"`
	BatchWallMs     float64  `json:"batch_wall_ms,omitempty"`
}

type summary struct {
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

type rss struct {
	MedianKB int64 `json:"median_kb"`
	MinKB    int64 `json:"min_kb"`
	MaxKB    int64 `json:"max_kb"`
}

type gcSum struct {
	Median uint32 `json:"median"`
	Max    uint32 `json:"max"`
}

type digest struct {
	Nodes     int   `json:"nodes"`
	TextBytes int64 `json:"text_bytes"`
	Tables    int   `json:"tables"`
	Media     int   `json:"media"`
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	switch args[0] {
	case "gen":
		runGen(args[1:])
	case "run":
		runRun(args[1:])
	case "child":
		runChild(args[1:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: perf-bench gen|run|child [flags] (see file header)")
}

// ----------------------------------------------------------------- run mode

func runRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	planPath := fs.String("plan", "", "plan JSON file")
	out := fs.String("o", "", "results JSON output (default stdout)")
	timeout := fs.Duration("timeout", 15*time.Minute, "per-child timeout")
	fs.Parse(args)

	raw, err := os.ReadFile(*planPath)
	if err != nil {
		fatal("read plan: %v", err)
	}
	var plan planFile
	if err := json.Unmarshal(raw, &plan); err != nil {
		fatal("plan: %v", err)
	}
	var results []aggregate
	for _, sc := range plan.Scenarios {
		iters := sc.Iters
		if iters <= 0 {
			iters = 1
		}
		fmt.Fprintf(os.Stderr, "perf-bench: %s (%d iters, %d workers)\n", sc.Name, iters, sc.Workers)
		agg, err := runScenario(&plan, &sc, iters, *timeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "perf-bench: %s: %v\n", sc.Name, err)
			results = append(results, aggregate{Name: sc.Name, Errors: []string{err.Error()}})
			continue
		}
		results = append(results, *agg)
		fmt.Fprintf(os.Stderr, "perf-bench: %s: wall median %.0f ms, rss median %.1f MB\n",
			sc.Name, agg.WallMs.Median, float64(agg.PeakRSSKB.MedianKB)/1024)
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		fatal("marshal: %v", err)
	}
	if *out == "" {
		os.Stdout.Write(data)
		fmt.Println()
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fatal("write results: %v", err)
	}
}

// runScenario executes one scenario's iterations: a batch of Workers
// concurrent children per iteration (same inputs; concurrent access to the
// same file is the realistic service shape), or a single child otherwise.
func runScenario(plan *planFile, sc *scenario, iters int, timeout time.Duration) (*aggregate, error) {
	workers := sc.Workers
	if workers < 1 {
		workers = 1
	}
	var walls, cpus, allocs []float64
	var rssList []int64
	var gcs []uint32
	var engines []float64
	var cancels []float64
	var batchWalls []float64
	var dg digest
	stable := true
	var errs []string

	for i := 0; i < iters; i++ {
		batchStart := time.Now()
		results := make([]*childResult, workers)
		var batchErr error
		if workers == 1 {
			r, err := spawnChild(plan, sc, timeout)
			if err != nil {
				batchErr = err
			}
			results[0] = r
		} else {
			var mu sync.Mutex
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				w := w
				wg.Add(1)
				go func() {
					defer wg.Done()
					r, err := spawnChild(plan, sc, timeout)
					mu.Lock()
					results[w] = r
					if err != nil {
						batchErr = err
					}
					mu.Unlock()
				}()
			}
			wg.Wait()
		}
		if batchErr != nil {
			return nil, batchErr
		}
		batchWalls = append(batchWalls, time.Since(batchStart).Seconds()*1000)
		for _, r := range results {
			if r == nil {
				return nil, fmt.Errorf("worker produced no result")
			}
			if r.Error != "" {
				errs = append(errs, r.Error)
			}
			if sc.CancelAfterMs > 0 && r.CancelLatencyMs == 0 {
				errs = append(errs, "parse finished before the cancel timer fired; raise cancel_after_ms or use a bigger input")
			}
			walls = append(walls, r.WallMs)
			cpus = append(cpus, r.CPUMs)
			allocs = append(allocs, float64(r.AllocBytes)/(1<<20))
			rssList = append(rssList, r.PeakRSSKB)
			gcs = append(gcs, r.NumGC)
			if r.EngineInitMs > 0 {
				engines = append(engines, r.EngineInitMs)
			}
			if r.CancelLatencyMs > 0 {
				cancels = append(cancels, r.CancelLatencyMs)
			}
			d := digest{Nodes: r.Nodes, TextBytes: r.TextBytes, Tables: r.Tables, Media: r.Media}
			if dg == (digest{}) {
				dg = d
			} else if dg != d {
				stable = false
			}
		}
	}
	return &aggregate{
		Name: sc.Name, Iters: iters, Workers: workers,
		WallMs:    summarise(walls),
		CPUMs:     summarise(cpus),
		PeakRSSKB: summariseRSS(rssList),
		AllocMB:   summarise(allocs),
		NumGC: gcSum{
			Median: uint32(medianGC(gcs)),
			Max:    maxGC(gcs),
		},
		EngineInitMs:    medianF(engines),
		CancelLatencyMs: medianF(cancels),
		Digest:          dg,
		DigestStable:    stable,
		Errors:          errs,
		BatchWallMs:     medianF(batchWalls),
	}, nil
}

// spawnChild writes a one-scenario plan to a temp file, runs this binary in
// child mode and parses the JSON line it prints.
func spawnChild(plan *planFile, sc *scenario, timeout time.Duration) (*childResult, error) {
	sub := planFile{Root: plan.Root, Scenarios: []scenario{*sc}}
	tmp, err := os.CreateTemp("", "perf-bench-plan-*.json")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	data, _ := json.Marshal(sub)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	tmp.Close()

	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "child", "-plan-file", tmp.Name())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	line, rerr := bufio.NewReader(stdout).ReadString('\n')
	werr := cmd.Wait()
	if rerr != nil && line == "" {
		return nil, fmt.Errorf("child: %v (wait %v)", rerr, werr)
	}
	var r childResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &r); err != nil {
		return nil, fmt.Errorf("child output: %v", err)
	}
	return &r, nil
}

// ---------------------------------------------------------------- child mode

func runChild(args []string) {
	fs := flag.NewFlagSet("child", flag.ExitOnError)
	planPath := fs.String("plan-file", "", "one-scenario plan JSON")
	fs.Parse(args)

	raw, err := os.ReadFile(*planPath)
	if err != nil {
		fatal("read plan: %v", err)
	}
	var plan planFile
	if err := json.Unmarshal(raw, &plan); err != nil {
		fatal("plan: %v", err)
	}
	if len(plan.Scenarios) != 1 {
		fatal("child mode needs exactly one scenario")
	}
	sc := plan.Scenarios[0]
	r := executeScenario(&plan, &sc)
	data, _ := json.Marshal(r)
	os.Stdout.Write(data)
	fmt.Println()
}

func executeScenario(plan *planFile, sc *scenario) *childResult {
	r := &childResult{Scenario: sc.Name}
	cpu0 := procCPUms()
	var engine *ocr.Engine
	if sc.OCR {
		t0 := time.Now()
		e, err := ocr.New()
		if err != nil {
			r.Error = fmt.Sprintf("ocr init: %v", err)
			return r
		}
		r.EngineInitMs = time.Since(t0).Seconds() * 1000
		engine = e
		defer engine.Close()
	}
	opts := []owl.Option{}
	if sc.Recursion > 0 {
		opts = append(opts, owl.WithRecursion(sc.Recursion))
	}
	if engine != nil {
		opts = append(opts, owl.WithOCR(engine))
	}

	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)

	wallStart := time.Now()
	if sc.CancelAfterMs > 0 {
		f, err := os.Open(plan.resolve(sc.Files[0]))
		if err != nil {
			r.Error = fmt.Sprintf("open %s: %v", sc.Files[0], err)
			return r
		}
		defer f.Close()
		ctx, cancel := context.WithCancel(context.Background())
		var cancelAt time.Time
		timer := time.AfterFunc(time.Duration(sc.CancelAfterMs)*time.Millisecond, func() {
			cancelAt = time.Now()
			cancel()
		})
		_, perr := owl.Parse(ctx, owl.NewSource(sc.Files[0], f), opts...)
		timer.Stop()
		cancel()
		r.WallMs = time.Since(wallStart).Seconds() * 1000
		if !cancelAt.IsZero() {
			r.CancelLatencyMs = time.Since(cancelAt).Seconds() * 1000
		}
		if perr == nil {
			r.Error = "cancel scenario finished without cancellation"
		} else {
			r.CancelError = perr.Error()
		}
	} else {
		for _, file := range sc.Files {
			f, err := os.Open(plan.resolve(file))
			if err != nil {
				r.Error = fmt.Sprintf("open %s: %v", file, err)
				break
			}
			doc, perr := owl.Parse(context.Background(), owl.NewSource(file, f), opts...)
			f.Close()
			if perr != nil {
				r.Error = fmt.Sprintf("parse %s: %v", file, perr)
				break
			}
			owl.Walk(doc, func(n *owl.Node) bool {
				r.Nodes++
				r.TextBytes += int64(len(n.Text))
				if n.Type == owl.LabelTable {
					r.Tables++
				}
				if n.Media != nil {
					r.Media++
				}
				return true
			})
		}
		r.WallMs = time.Since(wallStart).Seconds() * 1000
	}
	runtime.ReadMemStats(&m1)
	r.AllocBytes = int64(m1.TotalAlloc - m0.TotalAlloc)
	r.NumGC = m1.NumGC - m0.NumGC
	r.CPUMs = procCPUms() - cpu0
	r.PeakRSSKB = peakRSSKB()
	return r
}

func (p *planFile) resolve(f string) string {
	if filepath.IsAbs(f) {
		return f
	}
	return filepath.Join(p.Root, f)
}

// procCPUms reads the process CPU time (user+system) in ms from
// /proc/self/stat (Linux; USER_HZ is 100 on all real kernels). Returns 0 on
// other platforms — local development runs just validate mechanics.
func procCPUms() float64 {
	data, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0
	}
	// Fields after the comm field (which may contain spaces, in parentheses).
	i := bytes.LastIndexByte(data, ')')
	if i < 0 || i+2 >= len(data) {
		return 0
	}
	fields := strings.Fields(string(data[i+2:]))
	// After stripping comm+state, utime is field 11 and stime 12 (0-based).
	if len(fields) < 12 {
		return 0
	}
	ut, _ := strconv.ParseFloat(fields[11], 64)
	st, _ := strconv.ParseFloat(fields[12], 64)
	return (ut + st) * 10 // 100 Hz ticks -> ms
}

// peakRSSKB reads the VmHWM high-water mark (kB) from /proc/self/status;
// 0 on other platforms.
func peakRSSKB() int64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, _ := strconv.ParseInt(fields[1], 10, 64)
				return v
			}
		}
	}
	return 0
}

// ---------------------------------------------------------------- gen mode

func runGen(args []string) {
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	out := fs.String("out", "corpus", "output directory")
	pdfPages := fs.String("pdf", "8,100,1000", "synthetic digital PDFs: page counts (comma separated)")
	xlsxRows := fs.String("xlsx", "10000,100000,1000000", "synthetic XLSX files: row counts")
	docxMB := fs.String("docx-mb", "", "synthetic DOCX files: compressed size targets in MB")
	zipEntries := fs.String("zip", "200,1000", "synthetic ZIP archives: entry counts")
	odtParas := fs.String("odt-paras", "", "synthetic ODT: paragraph counts")
	odsRows := fs.String("ods-rows", "", "synthetic ODS: row counts")
	odpPages := fs.String("odp-pages", "", "synthetic ODP: page counts")
	pptxSlides := fs.String("pptx-slides", "", "synthetic PPTX: slide counts (100 paragraphs per slide)")
	ofdPages := fs.String("ofd-pages", "", "synthetic OFD: page counts (10 text objects per page)")
	csvLines := fs.String("csv-lines", "", "synthetic CSV: line counts")
	rtfParas := fs.String("rtf-paras", "", "synthetic RTF: paragraph counts")
	txtLines := fs.String("txt-lines", "", "synthetic TXT: line counts")
	htmlParas := fs.String("html-paras", "", "synthetic HTML: paragraph counts")
	mdParas := fs.String("md-paras", "", "synthetic Markdown: paragraph counts")
	fs.Parse(args)

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fatal("mkdir: %v", err)
	}
	type genJob struct {
		path string
		fn   func(string) error
		desc string
	}
	var jobs []genJob
	for _, p := range ints(*pdfPages) {
		p := p
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("pdf_%d.pdf", p)), func(s string) error { return genPDF(s, p) }, fmt.Sprintf("%d pages", p)})
	}
	for _, r := range ints(*xlsxRows) {
		r := r
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("xlsx_%d.xlsx", r)), func(s string) error { return genXLSX(s, r) }, fmt.Sprintf("%d rows", r)})
	}
	for _, mb := range ints(*docxMB) {
		mb := mb
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("docx_%dmb.docx", mb)), func(s string) error { return genDOCX(s, int64(mb)<<20) }, fmt.Sprintf("%d MB target", mb)})
	}
	for _, n := range ints(*zipEntries) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("zip_%d.zip", n)), func(s string) error { return genZIP(s, n) }, fmt.Sprintf("%d entries", n)})
	}
	for _, n := range ints(*odtParas) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("odt_%d.odt", n)), func(s string) error { return genODT(s, n) }, fmt.Sprintf("%d paragraphs", n)})
	}
	for _, n := range ints(*odsRows) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("ods_%d.ods", n)), func(s string) error { return genODS(s, n) }, fmt.Sprintf("%d rows", n)})
	}
	for _, n := range ints(*odpPages) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("odp_%d.odp", n)), func(s string) error { return genODP(s, n) }, fmt.Sprintf("%d pages", n)})
	}
	for _, n := range ints(*pptxSlides) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("pptx_%d.pptx", n)), func(s string) error { return genPPTX(s, n) }, fmt.Sprintf("%d slides", n)})
	}
	for _, n := range ints(*ofdPages) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("ofd_%d.ofd", n)), func(s string) error { return genOFD(s, n) }, fmt.Sprintf("%d pages", n)})
	}
	for _, n := range ints(*csvLines) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("csv_%d.csv", n)), func(s string) error { return genCSV(s, n) }, fmt.Sprintf("%d lines", n)})
	}
	for _, n := range ints(*rtfParas) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("rtf_%d.rtf", n)), func(s string) error { return genRTF(s, n) }, fmt.Sprintf("%d paragraphs", n)})
	}
	for _, n := range ints(*txtLines) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("txt_%d.txt", n)), func(s string) error { return genTXT(s, n) }, fmt.Sprintf("%d lines", n)})
	}
	for _, n := range ints(*htmlParas) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("html_%d.html", n)), func(s string) error { return genHTML(s, n) }, fmt.Sprintf("%d paragraphs", n)})
	}
	for _, n := range ints(*mdParas) {
		n := n
		jobs = append(jobs, genJob{filepath.Join(*out, fmt.Sprintf("md_%d.md", n)), func(s string) error { return genMD(s, n) }, fmt.Sprintf("%d paragraphs", n)})
	}
	for _, j := range jobs {
		t0 := time.Now()
		if err := j.fn(j.path); err != nil {
			fatal("gen %s: %v", j.path, err)
		}
		fmt.Fprintf(os.Stderr, "perf-bench: %s (%s) done in %.1fs\n", j.path, j.desc, time.Since(t0).Seconds())
	}
}

func ints(spec string) []int {
	var out []int
	for _, s := range strings.Split(spec, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		v, err := strconv.Atoi(s)
		if err != nil {
			fatal("bad int %q: %v", s, err)
		}
		out = append(out, v)
	}
	return out
}

// rng is a deterministic LCG so generated corpora are byte-identical across
// machines and runs.
type rng struct{ x uint64 }

func (r *rng) next() uint64 {
	r.x = r.x*6364136223846793005 + 1442695040888963407
	return r.x
}

var words = []string{"document", "parsing", "benchmark", "resource", "baseline", "measurement",
	"extraction", "structure", "content", "archive", "throughput", "memory", "latency",
	"concurrency", "cancellation", "reproducible", "digest", "iteration", "median", "sample"}

// genPDF writes a minimal but valid digital PDF: Helvetica base14 text lines
// (10 words x 40 lines per page), deterministic content.
func genPDF(path string, pages int) error {
	r := rng{x: uint64(pages) * 42}
	var buf bytes.Buffer
	// Object numbering: 1 catalog, 2 pages tree, 3 font, then per page
	// (4+2i) content, (5+2i) page.
	objOffsets := map[int]int64{}
	writeObj := func(id int, body []byte) {
		objOffsets[id] = int64(buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n", id)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	var kids bytes.Buffer
	for i := 0; i < pages; i++ {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", 5+2*i)
	}
	writeObj(1, []byte(fmt.Sprintf("<</Type /Catalog /Pages 2 0 R>>")))
	writeObj(2, []byte(fmt.Sprintf("<</Type /Pages /Kids [%s] /Count %d>>", kids.String(), pages)))
	writeObj(3, []byte("<</Type /Font /Subtype /Type1 /BaseFont /Helvetica>>"))
	for i := 0; i < pages; i++ {
		var c bytes.Buffer
		c.WriteString("BT /F1 11 Tf 14 TL 72 740 Td\n")
		for ln := 0; ln < 40; ln++ {
			var w bytes.Buffer
			for k := 0; k < 10; k++ {
				if k > 0 {
					w.WriteByte(' ')
				}
				w.WriteString(words[r.next()%uint64(len(words))])
			}
			fmt.Fprintf(&c, "(page %d line %d %s) Tj T*\n", i+1, ln+1, w.String())
		}
		c.WriteString("ET")
		writeObj(4+2*i, []byte(fmt.Sprintf("<</Length %d>>\nstream\n%s\nendstream", c.Len(), c.String())))
		writeObj(5+2*i, []byte(fmt.Sprintf(
			"<</Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources <</Font <</F1 3 0 R>>>> /Contents %d 0 R>>", 4+2*i)))
	}
	xrefAt := int64(buf.Len())
	nObjs := 4 + 2*pages
	fmt.Fprintf(&buf, "xref\n0 %d\n", nObjs)
	buf.WriteString("0000000000 65535 f \n")
	for id := 1; id < nObjs; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", objOffsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<</Size %d /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", nObjs, xrefAt)
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// genXLSX writes a minimal XLSX: one worksheet with `rows` data rows of five
// columns (text + four numbers), streamed through flate.
func genXLSX(path string, rows int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	cw := newCountingWriter(f)
	zw := zip.NewWriter(cw)
	write := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(body))
		return err
	}
	if err := write("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`); err != nil {
		return err
	}
	if err := write("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`); err != nil {
		return err
	}
	if err := write("xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`); err != nil {
		return err
	}
	if err := write("xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`); err != nil {
		return err
	}
	sw, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(sw, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`); err != nil {
		return err
	}
	w := bufio.NewWriterSize(sw, 1<<20)
	flush := func() error { return w.Flush() }
	row := func(i int) error {
		_, err := fmt.Fprintf(w,
			`<row r="%d"><c r="A%d" t="inlineStr"><is><t>row-%d</t></is></c><c r="B%d"><v>%d</v></c><c r="C%d"><v>%d</v></c><c r="D%d"><v>%d</v></c><c r="E%d"><v>%d</v></c></row>`,
			i, i, i, i, i*2, i, i*3, i, i*4, i, i)
		return err
	}
	for i := 1; i <= rows; i++ {
		if err := row(i); err != nil {
			return err
		}
		if i%4096 == 0 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if _, err := io.WriteString(sw, `</sheetData></worksheet>`); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return cw.Flush()
}

// genDOCX writes a minimal DOCX grown to roughly `target` compressed bytes
// (word/document.xml paragraph stream; text compresses ~10:1).
func genDOCX(path string, target int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	cw := newCountingWriter(f)
	zw := zip.NewWriter(cw)
	write := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(body))
		return err
	}
	if err := write("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`); err != nil {
		return err
	}
	if err := write("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`); err != nil {
		return err
	}
	dw, err := zw.Create("word/document.xml")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(dw, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`); err != nil {
		return err
	}
	w := bufio.NewWriterSize(dw, 1<<20)
	r := rng{x: 7}
	flush := func() error { return w.Flush() }
	for i := 0; cw.n < target; i++ {
		if i%200 == 0 {
			if _, err := fmt.Fprintf(w, `<w:p><w:r><w:t>section %d heading</w:t></w:r></w:p>`, i/200+1); err != nil {
				return err
			}
		}
		var b strings.Builder
		b.WriteString(`<w:p><w:r><w:t>`)
		for k := 0; k < 20; k++ {
			b.WriteString(words[r.next()%uint64(len(words))])
			b.WriteByte(' ')
		}
		b.WriteString(`</w:t></w:r></w:p>`)
		if _, err := io.WriteString(w, b.String()); err != nil {
			return err
		}
		if i%512 == 0 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if _, err := io.WriteString(dw, `</w:body></w:document>`); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return cw.Flush()
}

// genZIP writes an archive with `n` small text entries (parseable children
// for the recursion scenario; the listing scenario only reads them).
func genZIP(path string, n int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	r := rng{x: uint64(n) * 3}
	for i := 0; i < n; i++ {
		w, err := zw.Create(fmt.Sprintf("docs/f%04d.txt", i))
		if err != nil {
			return err
		}
		var b bytes.Buffer
		fmt.Fprintf(&b, "entry %d\n", i)
		for k := 0; k < 30; k++ {
			fmt.Fprintf(&b, "%s %s %s %s\n",
				words[r.next()%uint64(len(words))], words[r.next()%uint64(len(words))],
				words[r.next()%uint64(len(words))], words[r.next()%uint64(len(words))])
		}
		if _, err := w.Write(b.Bytes()); err != nil {
			return err
		}
	}
	return zw.Close()
}

// countingWriter counts compressed bytes reaching the file so genDOCX can
// stop at a size target.
type countingWriter struct {
	w io.Writer
	n int64
}

func newCountingWriter(w io.Writer) *countingWriter { return &countingWriter{w: w} }

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (c *countingWriter) Flush() error {
	if f, ok := c.w.(*os.File); ok {
		return f.Sync()
	}
	return nil
}

// ---------------------------------------------------------------- XML-family

type zipPart struct {
	Name   string
	Body   func(w *bufio.Writer) error // streamed bodies for big parts
	Static string                      // or a literal body
	Stored bool
}

// genODT writes a minimal OpenDocument text with `paras` paragraphs.
func genODT(path string, paras int) error {
	parts := []zipPart{
		{Name: "mimetype", Static: "application/vnd.oasis.opendocument.text", Stored: true},
		{Name: "META-INF/manifest.xml", Static: `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.text"/><manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>`},
		{Name: "content.xml", Body: func(w *bufio.Writer) error {
			if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text>`); err != nil {
				return err
			}
			for i := 0; i < paras; i++ {
				if _, err := fmt.Fprintf(w, `<text:p>baseline measurement paragraph %d document parsing resource extraction</text:p>`, i); err != nil {
					return err
				}
			}
			_, err := io.WriteString(w, `</office:text></office:body></office:document-content>`)
			return err
		}},
	}
	return writeZipPartsStream(path, parts)
}

// genODS writes a minimal OpenDocument spreadsheet with `rows` rows of five cells.
func genODS(path string, rows int) error {
	parts := []zipPart{
		{Name: "mimetype", Static: "application/vnd.oasis.opendocument.spreadsheet", Stored: true},
		{Name: "META-INF/manifest.xml", Static: `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.spreadsheet"/></manifest:manifest>`},
		{Name: "content.xml", Body: func(w *bufio.Writer) error {
			if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:spreadsheet><table:table table:name="Data">`); err != nil {
				return err
			}
			for i := 0; i < rows; i++ {
				if _, err := fmt.Fprintf(w, `<table:table-row><table:table-cell office:value-type="string"><text:p>row-%d</text:p></table:table-cell>`, i); err != nil {
					return err
				}
				for c := 0; c < 4; c++ {
					if _, err := fmt.Fprintf(w, `<table:table-cell office:value-type="float" office:value="%d"><text:p>%d</text:p></table:table-cell>`, i*(c+2), i*(c+2)); err != nil {
						return err
					}
				}
				if _, err := io.WriteString(w, `</table:table-row>`); err != nil {
					return err
				}
			}
			_, err := io.WriteString(w, `</table:table></office:spreadsheet></office:body></office:document-content>`)
			return err
		}},
	}
	return writeZipPartsStream(path, parts)
}

// genODP writes a minimal OpenDocument presentation with `pages` draw pages.
func genODP(path string, pages int) error {
	parts := []zipPart{
		{Name: "mimetype", Static: "application/vnd.oasis.opendocument.presentation", Stored: true},
		{Name: "META-INF/manifest.xml", Static: `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.presentation"/></manifest:manifest>`},
		{Name: "content.xml", Body: func(w *bufio.Writer) error {
			if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:svg="urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0"><office:body><office:presentation>`); err != nil {
				return err
			}
			for i := 0; i < pages; i++ {
				if _, err := fmt.Fprintf(w, `<draw:page draw:name="page%d"><draw:frame svg:width="20cm" svg:height="3cm" svg:x="2cm" svg:y="2cm"><draw:text-box><text:p>slide %d title content</text:p><text:p>baseline measurement body line for this page</text:p></draw:text-box></draw:frame></draw:page>`, i, i); err != nil {
					return err
				}
			}
			_, err := io.WriteString(w, `</office:presentation></office:body></office:document-content>`)
			return err
		}},
	}
	return writeZipPartsStream(path, parts)
}

// genPPTX writes a minimal PPTX with `slides` slides of 100 paragraphs each
// (part structure mirrors the reader's expectations: presentation.xml sldIdLst,
// relationship targets, per-slide p:sp text bodies).
func genPPTX(path string, slides int) error {
	var ct bytes.Buffer
	ct.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>`)
	var presRels bytes.Buffer
	presRels.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`)
	var sldLst, slideRels bytes.Buffer
	sldLst.WriteString(`<?xml version="1.0" encoding="UTF-8"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst>`)
	slideRels.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i < slides; i++ {
		fmt.Fprintf(&ct, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, i+1)
		fmt.Fprintf(&sldLst, `<p:sldId id="%d" r:id="rS%d"/>`, 256+i, i+1)
		fmt.Fprintf(&slideRels, `<Relationship Id="rS%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, i+1, i+1)
	}
	sldLst.WriteString(`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`)
	slideRels.WriteString(`</Relationships>`)

	parts := []zipPart{
		{Name: "[Content_Types].xml", Static: ct.String()},
		{Name: "_rels/.rels", Static: presRels.String()},
		{Name: "ppt/presentation.xml", Static: sldLst.String()},
		{Name: "ppt/_rels/presentation.xml.rels", Static: slideRels.String()},
	}
	for i := 0; i < slides; i++ {
		i := i
		parts = append(parts, zipPart{Name: fmt.Sprintf("ppt/slides/slide%d.xml", i+1), Body: func(w *bufio.Writer) error {
			if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>`); err != nil {
				return err
			}
			for k := 0; k < 100; k++ {
				if _, err := fmt.Fprintf(w, `<p:sp><p:txBody><a:p><a:r><a:t>slide %d line %d baseline measurement body text</a:t></a:r></a:p></p:txBody></p:sp>`, i+1, k); err != nil {
					return err
				}
			}
			_, err := io.WriteString(w, `</p:spTree></p:cSld></p:sld>`)
			return err
		}})
	}
	return writeZipPartsStream(path, parts)
}

// genOFD writes a minimal OFD with `pages` pages of 10 text objects each.
func genOFD(path string, pages int) error {
	var docPages bytes.Buffer
	docPages.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages>`)
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&docPages, `<ofd:Page ID="%d" BaseLoc="Pages/Page_%d/Content.xml"/>`, i+1, i)
	}
	docPages.WriteString(`</ofd:Pages></ofd:Document>`)

	parts := []zipPart{
		{Name: "OFD.xml", Static: `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`},
		{Name: "Doc_0/Document.xml", Static: docPages.String()},
	}
	for i := 0; i < pages; i++ {
		i := i
		parts = append(parts, zipPart{Name: fmt.Sprintf("Doc_0/Pages/Page_%d/Content.xml", i), Body: func(w *bufio.Writer) error {
			if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content>`); err != nil {
				return err
			}
			for k := 0; k < 10; k++ {
				if _, err := fmt.Fprintf(w, `<ofd:TextObject Boundary="%d %d 100 8"><ofd:TextCode>page %d line %d baseline measurement</ofd:TextCode></ofd:TextObject>`, 20+k*15, 20+(k*20)%250, i+1, k); err != nil {
					return err
				}
			}
			_, err := io.WriteString(w, `</ofd:Content></ofd:Page>`)
			return err
		}})
	}
	return writeZipPartsStream(path, parts)
}

// writeZipPartsStream assembles parts with optional streamed bodies.
func writeZipPartsStream(path string, parts []zipPart) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, p := range parts {
		var w io.Writer
		if p.Stored {
			w, err = zw.CreateHeader(&zip.FileHeader{Name: p.Name, Method: zip.Store})
		} else {
			w, err = zw.Create(p.Name)
		}
		if err != nil {
			return err
		}
		if p.Body != nil {
			bw := bufio.NewWriterSize(w, 1<<20)
			if err := p.Body(bw); err != nil {
				return err
			}
			if err := bw.Flush(); err != nil {
				return err
			}
		} else if _, err := w.Write([]byte(p.Static)); err != nil {
			return err
		}
	}
	return zw.Close()
}

// genCSV writes `lines` lines of four comma-separated fields.
func genCSV(path string, lines int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(w, "value-a-%d,value-b-%d,value-c-%d,value-d-%d\n", i, i, i, i); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// genRTF writes a minimal RTF with `paras` paragraphs.
func genRTF(path string, paras int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	if _, err := io.WriteString(w, "{\\rtf1\\ansi\\deff0"); err != nil {
		return err
	}
	for i := 0; i < paras; i++ {
		if _, err := fmt.Fprintf(w, "baseline measurement paragraph %d text\\par\n", i); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(w, "}"); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// genTXT writes `lines` plain text lines (control: per-paragraph checks exist).
func genTXT(path string, lines int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(w, "baseline measurement line %d document parsing resource\n", i); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// genHTML writes an HTML document with `paras` paragraphs.
func genHTML(path string, paras int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	if _, err := io.WriteString(w, "<html><head><title>perf</title></head><body>"); err != nil {
		return err
	}
	for i := 0; i < paras; i++ {
		if _, err := fmt.Fprintf(w, "<p>baseline measurement paragraph %d document parsing resource extraction</p>", i); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(w, "</body></html>"); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// genMD writes a Markdown document with `paras` shallow paragraphs.
func genMD(path string, paras int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	if _, err := io.WriteString(w, "# perf document\n\n"); err != nil {
		return err
	}
	for i := 0; i < paras; i++ {
		if _, err := fmt.Fprintf(w, "baseline measurement paragraph %d document parsing resource extraction\n\n", i); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// ------------------------------------------------------------- aggregation

func summarise(v []float64) summary {
	if len(v) == 0 {
		return summary{}
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return summary{Median: medianF(s), Min: s[0], Max: s[len(s)-1]}
}

func medianF(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func summariseRSS(v []int64) rss {
	if len(v) == 0 {
		return rss{}
	}
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	var med int64
	if len(s)%2 == 1 {
		med = s[len(s)/2]
	} else {
		med = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return rss{MedianKB: med, MinKB: s[0], MaxKB: s[len(s)-1]}
}

func medianGC(v []uint32) float64 {
	f := make([]float64, len(v))
	for i, x := range v {
		f[i] = float64(x)
	}
	return medianF(f)
}

func maxGC(v []uint32) uint32 {
	var m uint32
	for _, x := range v {
		if x > m {
			m = x
		}
	}
	return m
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "perf-bench: "+f+"\n", a...)
	os.Exit(1)
}
