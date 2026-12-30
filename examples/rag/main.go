// Command rag-example demonstrates owl's RAG data-preparation path: parse any
// supported document into the IR, split it into retrieval chunks that carry
// heading paths and source provenance, and print one JSON object per chunk —
// ready to feed an embedding pipeline or index. No vector store or model is
// involved; embeddings and retrieval stay in the consuming application.
//
// Usage:
//
//	go run ./examples/rag -budget 1500 -overlap 100 report.pdf report.docx
//
// Each output line is one owl.Chunk serialized to JSON (text, repeated
// context, heading path, contributing node ids, aggregated provenance).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
)

func main() {
	budget := flag.Int("budget", 1500, "chunk size budget (runes unless -count is set)")
	overlap := flag.Int("overlap", 0, "trailing overlap between split chunks (runes like the budget)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: rag-example [-budget N] [-overlap N] <file>...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	enc := json.NewEncoder(os.Stdout)
	for _, name := range flag.Args() {
		data, err := os.ReadFile(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rag-example: %v\n", err)
			os.Exit(1)
		}
		doc, err := owl.Parse(context.Background(), owl.NewSource(name, bytes.NewReader(data)))
		if err != nil {
			fmt.Fprintf(os.Stderr, "rag-example: parse %s: %v\n", name, err)
			os.Exit(1)
		}
		for _, c := range owl.Chunks(doc, owl.ChunkOptions{Budget: *budget, Overlap: *overlap}) {
			if err := enc.Encode(map[string]any{
				"source":       name,
				"text":         c.Text,
				"context":      c.Context,
				"heading_path": c.HeadingPath,
				"nodes":        c.NodeIDs,
				"prov":         c.Prov,
				"oversized":    c.Oversized,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "rag-example: encode: %v\n", err)
				os.Exit(1)
			}
		}
	}
}
