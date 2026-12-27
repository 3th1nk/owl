package owl_test

// Concurrency contract tests for the library's caller-facing usage patterns:
//
//  1. one *Document parsed once, then read concurrently from multiple
//     goroutines through every export projection and Walk (the IR has no
//     internal mutation after Parse returns; this test pins that empirically
//     under -race);
//  2. concurrent Parse + RenderPage of independent documents (each call builds
//     its own renderer; the fallback fonts are renderer-local since the
//     shared-singleton fix -- this test is that fix's regression lock).
//
// Run under -race; every goroutine's output must match the serial reference
// byte for byte.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/3th1nk/owl"
)

func mustReadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestDocumentConcurrentReads(t *testing.T) {
	data := mustReadFixture(t, filepath.Join("pdf", "tagged-edge-h1toh6.pdf"))
	doc, err := owl.Parse(context.Background(), owl.NewSource("tagged-edge-h1toh6.pdf", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	type proj struct {
		name string
		run  func() ([]byte, error)
	}
	projs := []proj{
		{"markdown", func() ([]byte, error) { return []byte(owl.Markdown(doc)), nil }},
		{"html", func() ([]byte, error) { return []byte(owl.HTML(doc)), nil }},
		{"text", func() ([]byte, error) { return []byte(owl.Text(doc)), nil }},
		{"content_list", func() ([]byte, error) { return owl.ContentList(doc) }},
		{"ir_json", func() ([]byte, error) { return owl.MarshalJSON(doc) }},
		{"docx", func() ([]byte, error) { var b bytes.Buffer; err := owl.DOCX(doc, &b); return b.Bytes(), err }},
	}
	refs := make(map[string][]byte, len(projs))
	walkRef := 0
	owl.Walk(doc, func(n *owl.Node) bool {
		walkRef++
		return true
	})
	for _, p := range projs {
		b, err := p.run()
		if err != nil {
			t.Fatalf("serial reference %s: %v", p.name, err)
		}
		if len(b) == 0 {
			t.Fatalf("serial reference %s: empty output", p.name)
		}
		refs[p.name] = b
	}
	if walkRef == 0 {
		t.Fatal("serial reference: walk visited no nodes")
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for gw := range workers {
		wg.Add(1)
		go func(gw int) {
			defer wg.Done()
			visited := 0
			owl.Walk(doc, func(n *owl.Node) bool {
				visited++
				return true
			})
			if visited != walkRef {
				errs[gw] = fmt.Errorf("worker %d: walk visited %d nodes, want %d", gw, visited, walkRef)
				return
			}
			for round := 0; round < 2; round++ {
				for _, p := range projs {
					b, err := p.run()
					if err != nil {
						errs[gw] = fmt.Errorf("worker %d round %d %s: %w", gw, round, p.name, err)
						return
					}
					if !bytes.Equal(b, refs[p.name]) {
						errs[gw] = fmt.Errorf("worker %d round %d %s: output differs from serial reference", gw, round, p.name)
						return
					}
				}
			}
		}(gw)
	}
	wg.Wait()
	for gw, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", gw, err)
		}
	}
}

func TestConcurrentParseAndRender(t *testing.T) {
	fixtures := []string{
		filepath.Join("pdf", "tagged-edge-h1toh6.pdf"),
		filepath.Join("pdf", "span-table.pdf"),
		filepath.Join("docx", "poi-table.docx"),
	}
	var datas [][]byte
	var mdRefs []string
	var renderRef []byte
	for _, f := range fixtures {
		data := mustReadFixture(t, f)
		doc, err := owl.Parse(context.Background(), owl.NewSource(filepath.Base(f), bytes.NewReader(data)))
		if err != nil {
			t.Fatalf("serial reference parse %s: %v", f, err)
		}
		datas = append(datas, data)
		mdRefs = append(mdRefs, owl.Markdown(doc))
	}
	// RenderPage parses independently of Parse: reference from the first PDF.
	res, err := owl.RenderPage(context.Background(), datas[0], 1)
	if err != nil {
		t.Fatalf("serial reference render: %v", err)
	}
	renderRef = pixDigest(res)

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for gw := range workers {
		wg.Add(1)
		go func(gw int) {
			defer wg.Done()
			i := gw % len(fixtures)
			doc, err := owl.Parse(context.Background(), owl.NewSource(filepath.Base(fixtures[i]), bytes.NewReader(datas[i])))
			if err != nil {
				errs[gw] = fmt.Errorf("worker %d: parse: %w", gw, err)
				return
			}
			if md := owl.Markdown(doc); md != mdRefs[i] {
				errs[gw] = fmt.Errorf("worker %d: markdown differs from serial reference", gw)
				return
			}
			res, err := owl.RenderPage(context.Background(), datas[0], 1)
			if err != nil {
				errs[gw] = fmt.Errorf("worker %d: render: %w", gw, err)
				return
			}
			if !bytes.Equal(pixDigest(res), renderRef) {
				errs[gw] = fmt.Errorf("worker %d: render pixels differ from serial reference", gw)
			}
		}(gw)
	}
	wg.Wait()
	for gw, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", gw, err)
		}
	}
}

// pixDigest is a cheap deterministic digest of the rendered pixels.
func pixDigest(res *owl.RenderPageResult) []byte {
	sum := uint64(1469598103934665603)
	for _, b := range res.Image.Pix {
		sum ^= uint64(b)
		sum *= 1099511628211
	}
	out := make([]byte, 8)
	for i := range out {
		out[i] = byte(sum >> (i * 8))
	}
	return out
}
