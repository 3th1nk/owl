// Command rag-eval reports structural chunking quality over a corpus: chunk
// counts, size distribution, heading-path and provenance coverage, oversized
// passages. It measures invariants of owl.Chunks output (the same data an
// ingestion pipeline would consume) without embeddings or retrieval — vector
// search quality depends on the consuming application's models and stays out
// of scope.
//
// Usage:
//
//	go run ./tools/rag-eval -budget 1500 corpus/*.pdf
//
// One summary line per file plus an aggregate; non-zero exit on invariant
// violations (chunks without provenance).
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/3th1nk/owl"
)

type stats struct {
	files     int
	chunks    int
	oversized int
	noHeading int
	noProv    int
	sizes     []int
}

func main() {
	budget := flag.Int("budget", 1500, "chunk size budget passed to owl.Chunks")
	overlap := flag.Int("overlap", 0, "chunk overlap passed to owl.Chunks")
	retrieval := flag.Bool("retrieval", false, "run offline BM25 retrieval experiment comparing fixed/recursive/heading/owl-structure chunking")
	maxQueries := flag.Int("max-queries", 200, "retrieval mode: cap on auto-generated queries")
	avgdlCap := flag.Float64("bm25-avgdl-cap", 80, "retrieval mode: cap on BM25 average chunk length in tokens (0 disables the cap)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: rag-eval [-budget N] [-overlap N] [-retrieval [-max-queries N] [-bm25-avgdl-cap N]] <file>...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *retrieval {
		if err := runRetrieval(flag.Args(), *budget, *overlap, *maxQueries, *avgdlCap); err != nil {
			fmt.Fprintf(os.Stderr, "rag-eval: %v\n", err)
			os.Exit(1)
		}
		return
	}

	var s stats
	fail := false
	fmt.Printf("%-52s %6s %8s %6s %6s %8s %8s\n", "file", "chunks", "p95-len", "max", "ovr", "no-head", "no-prov")
	for _, name := range flag.Args() {
		doc, err := owl.Parse(context.Background(), owl.NewSource(name, bytes.NewReader(mustRead(name))))
		if err != nil {
			fmt.Fprintf(os.Stderr, "rag-eval: parse %s: %v\n", name, err)
			os.Exit(1)
		}
		chunks := owl.Chunks(doc, owl.ChunkOptions{Budget: *budget, Overlap: *overlap})
		f := stats{files: 1, chunks: len(chunks)}
		for _, c := range chunks {
			n := len([]rune(c.Text))
			s.sizes = append(s.sizes, n)
			f.sizes = append(f.sizes, n)
			if c.Oversized {
				f.oversized++
			}
			if len(c.HeadingPath) == 0 {
				f.noHeading++
			}
			if len(c.Prov) == 0 {
				f.noProv++
			}
		}
		s.files++
		s.chunks += f.chunks
		s.oversized += f.oversized
		s.noHeading += f.noHeading
		s.noProv += f.noProv
		if f.noProv > 0 {
			fail = true
		}
		fmt.Printf("%-52s %6d %8d %6d %6d %8d %8d\n", name, f.chunks, pct(f.sizes, 95), maxOf(f.sizes), f.oversized, f.noHeading, f.noProv)
	}
	if s.chunks == 0 {
		fmt.Println("no chunks produced")
		os.Exit(2)
	}
	fmt.Printf("%-52s %6d %8d %6d %6d %8d %8d\n", "TOTAL", s.chunks, pct(s.sizes, 95), maxOf(s.sizes), s.oversized, s.noHeading, s.noProv)
	fmt.Printf("chunks without provenance: %d (must be 0); without heading path: %d\n", s.noProv, s.noHeading)
	if fail {
		os.Exit(1)
	}
}

func mustRead(name string) []byte {
	data, err := os.ReadFile(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rag-eval: %v\n", err)
		os.Exit(1)
	}
	return data
}

func maxOf(v []int) int {
	sort.Ints(v)
	if len(v) == 0 {
		return 0
	}
	return v[len(v)-1]
}

func pct(v []int, p int) int {
	sort.Ints(v)
	if len(v) == 0 {
		return 0
	}
	i := (len(v)*p + 99) / 100
	if i < 1 {
		i = 1
	}
	if i > len(v) {
		i = len(v)
	}
	return v[i-1]
}
