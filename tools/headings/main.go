// headings exports heading lines parsed by owl (level + page number) for
// outline-tree ground-truth cross-checks (tools/outline_eval.py).
// Usage: headings [-P concurrency] [-layout-model-dir dir] [-ocr-backend name] <corpus-dir>
// Outputs TSV to stdout, one line per heading: file \t level \t page \t text;
// files that fail to parse output one line "file \t 0 \t 0 \t ERROR: message".
// With -layout-model-dir every worker builds its own ocr engine (no shared
// inference) and injects it via owl.WithLayout: digital pages then route
// through the layout model (see backend applyDigitalLayout).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

func main() {
	p := flag.Int("P", 8, "concurrency")
	layoutDir := flag.String("layout-model-dir", "", "layout model directory (containing layout.onnx); enables digital-page layout routing")
	backend := flag.String("ocr-backend", "", "ocr engine inference backend (e.g. mps)")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: headings [-P concurrency] [-layout-model-dir dir] [-ocr-backend name] <corpus-dir>")
		os.Exit(2)
	}
	dir := flag.Arg(0)

	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(path), ".pdf") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// One engine per worker: ocr engines are not shared across goroutines.
	engines := make([][]owl.Option, *p)
	if *layoutDir != "" {
		for i := range engines {
			engOpts := []ocr.Option{ocr.WithLayoutModelDir(*layoutDir)}
			if *backend != "" {
				engOpts = append(engOpts, ocr.WithBackend(*backend))
			}
			eng, err := ocr.New(engOpts...)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(3)
			}
			engines[i] = []owl.Option{owl.WithLayout(eng)}
		}
	}

	filesCh := make(chan string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := func(s string) {
		mu.Lock()
		fmt.Println(s)
		mu.Unlock()
	}
	for i := 0; i < *p; i++ {
		wg.Add(1)
		go func(opts []owl.Option) {
			defer wg.Done()
			for f := range filesCh {
				for _, l := range dump(f, opts) {
					out(l)
				}
			}
		}(engines[i])
	}
	for _, f := range files {
		filesCh <- f
	}
	close(filesCh)
	wg.Wait()
}

func dump(name string, opts []owl.Option) []string {
	f, err := os.Open(name)
	if err != nil {
		return []string{errLine(name, err)}
	}
	defer f.Close()
	doc, err := owl.Parse(context.Background(), owl.NewSource(filepath.Base(name), f), opts...)
	if err != nil {
		return []string{errLine(name, err)}
	}
	var lines []string
	walk(doc, doc.Root, func(n *owl.Node) {
		if n.Type != owl.LabelTitle && n.Type != owl.LabelSectionHeader {
			return
		}
		page := 0
		if len(n.Prov) > 0 {
			page = n.Prov[0].Page
		}
		lines = append(lines, fmt.Sprintf("%s\t%d\t%d\t%s",
			name, n.Level, page, oneLine(n.Text)))
	})
	return lines
}

func walk(d *owl.Document, id owl.NodeID, fn func(*owl.Node)) {
	n := d.Node(id)
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Children {
		walk(d, c, fn)
	}
}

func oneLine(s string) string {
	r := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	return strings.TrimSpace(r.Replace(s))
}

func errLine(name string, err error) string {
	return fmt.Sprintf("%s\t0\t0\tERROR: %s", name, err)
}
