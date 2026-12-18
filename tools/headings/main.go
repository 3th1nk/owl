// headings exports heading lines parsed by owl (level + page number) for
// outline-tree ground-truth cross-checks (tools/outline_eval.py).
// Usage: headings [-P concurrency] <corpus-dir>
// Outputs TSV to stdout, one line per heading: file \t level \t page \t text;
// files that fail to parse output one line "file \t 0 \t 0 \t ERROR: message".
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
)

func main() {
	p := flag.Int("P", 8, "concurrency")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: headings [-P concurrency] <corpus-dir>")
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

	var mu sync.Mutex
	sem := make(chan struct{}, *p)
	var wg sync.WaitGroup
	out := func(s string) {
		mu.Lock()
		fmt.Println(s)
		mu.Unlock()
	}
	for _, f := range files {
		wg.Add(1)
		go func(f string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			for _, l := range dump(f) {
				out(l)
			}
		}(f)
	}
	wg.Wait()
}

func dump(name string) []string {
	f, err := os.Open(name)
	if err != nil {
		return []string{errLine(name, err)}
	}
	defer f.Close()
	doc, err := owl.Parse(context.Background(), owl.NewSource(filepath.Base(name), f))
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
