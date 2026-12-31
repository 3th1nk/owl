package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/3th1nk/owl"
)

const retrievalFixture = `# Retrieval Fixture

## Alpha Section

Alpha section paragraph explains the first topic with enough words to be selected as a query target passage in the offline experiment.

## Beta Section

Beta section paragraph discusses an unrelated second topic and provides another retrieval target for the generated query set.

| Metric | Value |
| --- | --- |
| Precision | 0.91 |
| Recall | 0.88 |
`

func parseRetrievalFixture(t *testing.T) *owl.Document {
	t.Helper()
	doc, err := owl.Parse(context.Background(), owl.NewSource("fixture.md", bytes.NewReader([]byte(retrievalFixture))))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return doc
}

func TestSourceBlocksAndChunkers(t *testing.T) {
	doc := parseRetrievalFixture(t)
	blocks := sourceBlocks(doc)
	kinds := map[string]int{}
	for _, b := range blocks {
		kinds[b.kind]++
	}
	if kinds["heading"] != 3 || kinds["text"] < 2 || kinds["table"] < 1 {
		t.Fatalf("source blocks kinds = %v, want headings/text/table", kinds)
	}
	for name, fn := range map[string]func(*owl.Document, string, int, int) []evalChunk{
		"fixed": fixedChunks, "recursive": recursiveChunks, "heading": headingChunks, "owl": structureChunks,
	} {
		chunks := fn(doc, "fixture.md", 80, 10)
		if len(chunks) == 0 {
			t.Errorf("%s produced no chunks", name)
			continue
		}
		for _, c := range chunks {
			if len(c.tokens) == 0 {
				t.Errorf("%s chunk has no tokens: %+v", name, c)
			}
			if len(c.prov) == 0 {
				t.Errorf("%s chunk lacks provenance: %+v", name, c)
			}
		}
	}
	structChunks := structureChunks(doc, "fixture.md", 200, 0)
	foundTable := false
	for _, c := range structChunks {
		if strings.Contains(c.text, "| Precision |") || strings.Contains(c.text, "Precision") {
			foundTable = true
		}
	}
	if !foundTable {
		t.Errorf("owl-structure chunks did not preserve the table text")
	}
}

func TestGenerateAndEvaluateRetrieval(t *testing.T) {
	doc := parseRetrievalFixture(t)
	docs := []parsedDoc{{path: "fixture.md", doc: doc}}
	queries := generateQueries(docs, 50)
	if len(queries) == 0 {
		t.Fatal("no queries generated")
	}
	kinds := map[string]int{}
	for _, q := range queries {
		kinds[q.Kind]++
		if len(q.queryToks) == 0 || len(q.goldToks) == 0 {
			t.Errorf("query missing tokens: %+v", q)
		}
	}
	if kinds["heading"] == 0 || kinds["passage"] == 0 {
		t.Errorf("query kinds = %v, want heading and passage", kinds)
	}
	// A chunk that contains a query's gold tokens should retrieve as relevant.
	var chunks []evalChunk
	for _, pd := range docs {
		chunks = append(chunks, structureChunks(pd.doc, pd.path, 200, 0)...)
	}
	res := evaluateRetrieval("owl", chunks, queries, 80)
	if res.recall10 == 0 {
		t.Errorf("retrieval recalled nothing: %+v", res)
	}
}

func TestContainsAllTokens(t *testing.T) {
	cnt := map[string]int{"alpha": 2, "beta": 1}
	if !containsAllTokens(cnt, []string{"alpha", "beta", "alpha"}) {
		t.Error("expected token multiset containment")
	}
	if containsAllTokens(cnt, []string{"alpha", "alpha", "alpha"}) {
		t.Error("token multiplicity not enforced")
	}
	if containsAllTokens(cnt, nil) {
		t.Error("empty gold tokens must not match")
	}
}
