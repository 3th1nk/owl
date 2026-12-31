package main

// Offline retrieval experiment for chunking strategies (tools/rag-eval
// -retrieval). Uses the same parsed source content, the same automatically
// generated queries and the same lexical BM25 retriever for every chunking
// strategy; no embedding model or external service participates.

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/3th1nk/owl"
)

type parsedDoc struct {
	path string
	doc  *owl.Document
}

type srcBlock struct {
	text  string
	kind  string // heading | text | table
	level int
	prov  []owl.Provenance
}

func sourceBlocks(doc *owl.Document) []srcBlock {
	var out []srcBlock
	var walk func(id owl.NodeID)
	walk = func(id owl.NodeID) {
		n := doc.Node(id)
		if n == nil {
			return
		}
		switch n.Layer {
		case owl.LayerFurniture, owl.LayerBackground, owl.LayerInvisible, owl.LayerNotes:
			return
		}
		switch n.Type {
		case owl.LabelTitle, owl.LabelSectionHeader:
			if t := strings.TrimSpace(n.Text); t != "" {
				out = append(out, srcBlock{text: t, kind: "heading", level: n.Level, prov: n.Prov})
			}
			return
		case owl.LabelTable:
			if n.Table != nil {
				if t := tablePlainText(n.Table); t != "" {
					out = append(out, srcBlock{text: t, kind: "table", prov: n.Prov})
				}
			}
			return
		case owl.LabelText, owl.LabelListItem, owl.LabelCode, owl.LabelFormula:
			if t := strings.TrimSpace(n.Text); t != "" {
				out = append(out, srcBlock{text: t, kind: "text", prov: n.Prov})
			}
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(doc.Root)
	return out
}

func tablePlainText(td *owl.TableData) string {
	var rows []string
	for _, row := range td.Cells {
		var cells []string
		for _, c := range row {
			if t := strings.TrimSpace(c.Text); t != "" {
				cells = append(cells, t)
			}
		}
		if len(cells) > 0 {
			rows = append(rows, strings.Join(cells, " | "))
		}
	}
	return strings.Join(rows, "\n")
}

type evalChunk struct {
	doc      string
	text     string
	context  string
	heading  []string
	prov     []owl.Provenance
	tokens   []string
	tokenCnt map[string]int
}

func (c *evalChunk) finish() {
	var b strings.Builder
	b.WriteString(strings.Join(c.heading, " "))
	b.WriteByte('\n')
	b.WriteString(c.context)
	b.WriteByte('\n')
	b.WriteString(c.text)
	c.tokens = tokenize(b.String())
	c.tokenCnt = make(map[string]int, len(c.tokens))
	for _, t := range c.tokens {
		c.tokenCnt[t]++
	}
}

func tokenize(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			// CJK ideographs/kana/hangul are single-rune tokens; other
			// scripts accumulate words.
			if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
				flush()
				out = append(out, string(r))
				continue
			}
			cur = append(cur, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func fixedChunks(doc *owl.Document, path string, budget, overlap int) []evalChunk {
	if budget <= 0 {
		budget = 1500
	}
	blocks := sourceBlocks(doc)
	if len(blocks) == 0 {
		return nil
	}
	var full []rune
	var blockOf []int
	for bi, b := range blocks {
		if bi > 0 {
			full = append(full, '\n', '\n')
			blockOf = append(blockOf, -1, -1)
		}
		for _, r := range b.text {
			full = append(full, r)
			blockOf = append(blockOf, bi)
		}
	}
	step := budget - overlap
	if step < 1 {
		step = budget
	}
	var out []evalChunk
	for start := 0; start < len(full); start += step {
		end := start + budget
		if end > len(full) {
			end = len(full)
		}
		if start >= end {
			break
		}
		seen := map[int]bool{}
		var prov []owl.Provenance
		for _, bi := range blockOf[start:end] {
			if bi >= 0 && !seen[bi] {
				seen[bi] = true
				prov = append(prov, blocks[bi].prov...)
			}
		}
		c := evalChunk{doc: path, text: string(full[start:end]), prov: prov}
		out = append(out, c)
		if end == len(full) {
			break
		}
	}
	for i := range out {
		out[i].finish()
	}
	return out
}

func recursiveChunks(doc *owl.Document, path string, budget, overlap int) []evalChunk {
	if budget <= 0 {
		budget = 1500
	}
	blocks := sourceBlocks(doc)
	var out []evalChunk
	var cur []srcBlock
	curSize := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		var b strings.Builder
		var prov []owl.Provenance
		for i, blk := range cur {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(blk.text)
			prov = append(prov, blk.prov...)
		}
		out = append(out, evalChunk{doc: path, text: b.String(), prov: prov})
		// overlap carry: keep trailing blocks up to overlap units (never all)
		if overlap > 0 && len(cur) > 1 {
			carrySize := 0
			start := len(cur)
			for i := len(cur) - 1; i >= 1; i-- {
				sz := len([]rune(cur[i].text)) + 2
				if carrySize+sz > overlap {
					break
				}
				carrySize += sz
				start = i
			}
			if start < len(cur) {
				cur = append([]srcBlock(nil), cur[start:]...)
				curSize = 0
				for _, b := range cur {
					curSize += len([]rune(b.text)) + 2
				}
				return
			}
		}
		cur, curSize = nil, 0
	}
	for _, blk := range blocks {
		if n := len([]rune(blk.text)); n > budget {
			flush()
			// Oversized block: split into budget-sized pieces at rune
			// boundaries (mirrors the fixed fallback without structure).
			r := []rune(blk.text)
			for start := 0; start < len(r); start += budget {
				end := start + budget
				if end > len(r) {
					end = len(r)
				}
				out = append(out, evalChunk{doc: path, text: string(r[start:end]), prov: blk.prov})
			}
			continue
		}
		sz := len([]rune(blk.text)) + 2
		if len(cur) > 0 && curSize+sz > budget {
			flush()
		}
		cur = append(cur, blk)
		curSize += sz
	}
	flush()
	for i := range out {
		out[i].finish()
	}
	return out
}

func headingChunks(doc *owl.Document, path string, budget, overlap int) []evalChunk {
	if budget <= 0 {
		budget = 1500
	}
	blocks := sourceBlocks(doc)
	var out []evalChunk
	var stack []struct {
		level int
		text  string
	}
	pathNow := func() []string {
		p := make([]string, len(stack))
		for i, e := range stack {
			p[i] = e.text
		}
		return p
	}
	var body []srcBlock
	curSize := 0
	flush := func() {
		if len(body) == 0 {
			return
		}
		var b strings.Builder
		var prov []owl.Provenance
		for i, blk := range body {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(blk.text)
			prov = append(prov, blk.prov...)
		}
		out = append(out, evalChunk{doc: path, text: b.String(), heading: pathNow(), prov: prov})
		if overlap > 0 && len(body) > 1 {
			carrySize := 0
			start := len(body)
			for i := len(body) - 1; i >= 1; i-- {
				sz := len([]rune(body[i].text)) + 2
				if carrySize+sz > overlap {
					break
				}
				carrySize += sz
				start = i
			}
			if start < len(body) {
				body = append([]srcBlock(nil), body[start:]...)
				curSize = 0
				for _, b := range body {
					curSize += len([]rune(b.text)) + 2
				}
				return
			}
		}
		body, curSize = nil, 0
	}
	for _, blk := range blocks {
		if blk.kind == "heading" {
			flush()
			lvl := blk.level
			if lvl < 1 {
				lvl = 1
			}
			for len(stack) > 0 && stack[len(stack)-1].level >= lvl {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, struct {
				level int
				text  string
			}{lvl, blk.text})
			continue
		}
		if n := len([]rune(blk.text)); n > budget {
			flush()
			r := []rune(blk.text)
			for start := 0; start < len(r); start += budget {
				end := start + budget
				if end > len(r) {
					end = len(r)
				}
				out = append(out, evalChunk{doc: path, text: string(r[start:end]), heading: pathNow(), prov: blk.prov})
			}
			continue
		}
		sz := len([]rune(blk.text)) + 2
		if len(body) > 0 && curSize+sz > budget {
			flush()
		}
		body = append(body, blk)
		curSize += sz
	}
	flush()
	for i := range out {
		out[i].finish()
	}
	return out
}

func structureChunks(doc *owl.Document, path string, budget, overlap int) []evalChunk {
	cs := owl.Chunks(doc, owl.ChunkOptions{Budget: budget, Overlap: overlap})
	out := make([]evalChunk, 0, len(cs))
	for _, c := range cs {
		out = append(out, evalChunk{doc: path, text: c.Text, context: c.Context, heading: c.HeadingPath, prov: c.Prov})
	}
	for i := range out {
		out[i].finish()
	}
	return out
}

type evalQuery struct {
	Query      string
	Doc        string
	Gold       string
	Kind       string // heading | passage | table
	Parts      []string
	queryToks  []string
	goldToks   []string
	partTokens [][]string
}

func snippetWords(s string, maxWords int) string {
	f := strings.Fields(s)
	if len(f) > maxWords {
		f = f[:maxWords]
	}
	return strings.Join(f, " ")
}

func generateQueries(docs []parsedDoc, maxQueries int) []evalQuery {
	var all []evalQuery
	for _, pd := range docs {
		blocks := sourceBlocks(pd.doc)
		perDoc := 0
		// Heading queries: heading -> first body block beneath it.
		for i := 0; i < len(blocks) && perDoc < 2; i++ {
			if blocks[i].kind != "heading" || len([]rune(blocks[i].text)) < 4 {
				continue
			}
			for j := i + 1; j < len(blocks); j++ {
				if blocks[j].kind == "heading" {
					break
				}
				if blocks[j].kind == "text" && len([]rune(blocks[j].text)) >= 40 {
					gold := snippetWords(blocks[j].text, 16)
					q := evalQuery{Query: blocks[i].text, Doc: pd.path, Gold: gold, Kind: "heading"}
					if q.queryToks = tokenize(q.Query); len(q.queryToks) > 0 {
						q.goldToks = tokenize(q.Gold)
						if len(q.goldToks) > 0 {
							all = append(all, q)
							perDoc++
						}
					}
					break
				}
			}
		}
		// Passage queries: short keyword query -> a longer gold snippet.
		textSeen := 0
		for _, blk := range blocks {
			if perDoc >= 4 {
				break
			}
			if blk.kind != "text" || len([]rune(blk.text)) < 80 {
				continue
			}
			textSeen++
			if textSeen%2 == 0 {
				continue
			}
			q := evalQuery{
				Query: snippetWords(blk.text, 6),
				Doc:   pd.path,
				Gold:  snippetWords(blk.text, 24),
				Kind:  "passage",
			}
			if q.queryToks = tokenize(q.Query); len(q.queryToks) > 0 {
				q.goldToks = tokenize(q.Gold)
				if len(q.goldToks) > 0 {
					all = append(all, q)
					perDoc++
				}
			}
		}
		// Table queries: header row -> one data row (all cells required).
		for _, blk := range blocks {
			if perDoc >= 5 || blk.kind != "table" {
				continue
			}
			lines := strings.Split(blk.text, "\n")
			if len(lines) < 2 {
				continue
			}
			cells := strings.Split(lines[len(lines)-1], " | ")
			gold := strings.Join(cells, " ")
			if len(tokenize(gold)) < 2 {
				continue
			}
			q := evalQuery{Query: lines[0], Doc: pd.path, Gold: gold, Kind: "table", Parts: cells}
			if q.queryToks = tokenize(q.Query); len(q.queryToks) > 0 {
				q.goldToks = tokenize(q.Gold)
				if len(q.goldToks) > 0 {
					for _, part := range q.Parts {
						q.partTokens = append(q.partTokens, tokenize(part))
					}
					all = append(all, q)
					perDoc++
				}
			}
		}
	}
	if maxQueries > 0 && len(all) > maxQueries {
		step := float64(len(all)) / float64(maxQueries)
		sampled := make([]evalQuery, 0, maxQueries)
		for i := 0; i < maxQueries; i++ {
			sampled = append(sampled, all[int(float64(i)*step)])
		}
		all = sampled
	}
	return all
}

func containsAllTokens(cnt map[string]int, toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	need := map[string]int{}
	for _, t := range toks {
		need[t]++
	}
	for t, n := range need {
		if cnt[t] < n {
			return false
		}
	}
	return true
}

type bm25Index struct {
	chunks []evalChunk
	df     map[string]int
	avgdl  float64
}

// newBM25Index builds a lexical BM25 index. avgdlCap bounds the average chunk
// length used in length normalization (the original experiment capped it at
// 80 tokens; pass 0 to use the true average). Exposed as -bm25-avgdl-cap so
// long-chunk corpora can be evaluated with or without the guard.
func newBM25Index(chunks []evalChunk, avgdlCap float64) *bm25Index {
	df := map[string]int{}
	total := 0
	for i := range chunks {
		total += len(chunks[i].tokens)
		seen := map[string]bool{}
		for _, t := range chunks[i].tokens {
			if !seen[t] {
				seen[t] = true
				df[t]++
			}
		}
	}
	avg := 1.0
	if len(chunks) > 0 {
		avg = float64(total) / float64(len(chunks))
		if avgdlCap > 0 && avg > avgdlCap {
			avg = avgdlCap
		}
		if avg < 1 {
			avg = 1
		}
	}
	return &bm25Index{chunks: chunks, df: df, avgdl: avg}
}

func (ix *bm25Index) search(query []string, k int) []int {
	const k1, b = 1.2, 0.75
	scores := make([]float64, len(ix.chunks))
	for _, t := range query {
		df := ix.df[t]
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (float64(len(ix.chunks)-df)+0.5)/(float64(df)+0.5))
		for i := range ix.chunks {
			tf := ix.chunks[i].tokenCnt[t]
			if tf == 0 {
				continue
			}
			dl := float64(len(ix.chunks[i].tokens))
			scores[i] += idf * float64(tf) * (k1 + 1) / (float64(tf) + k1*(1-b+b*dl/ix.avgdl))
		}
	}
	idx := make([]int, len(ix.chunks))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool {
		if scores[idx[i]] != scores[idx[j]] {
			return scores[idx[i]] > scores[idx[j]]
		}
		return idx[i] < idx[j]
	})
	if k > len(idx) {
		k = len(idx)
	}
	var out []int
	for _, i := range idx[:k] {
		if scores[i] > 0 {
			out = append(out, i)
		}
	}
	return out
}

type retrievalResult struct {
	name          string
	chunks        int
	queries       int
	recall5       float64
	recall10      float64
	mrr           float64
	dcg10         float64
	citation      float64
	split         float64
	tableQueries  int
	tableComplete float64
}

func evaluateRetrieval(name string, chunks []evalChunk, queries []evalQuery, avgdlCap float64) retrievalResult {
	ix := newBM25Index(chunks, avgdlCap)
	res := retrievalResult{name: name, chunks: len(chunks), queries: len(queries)}
	var r5, r10, mrr, dcg10, cite, split, tableComplete float64
	tableN := 0
	for _, q := range queries {
		top := ix.search(q.queryToks, 10)
		rel := make([]bool, len(top))
		docCnt := map[string]int{}
		anyInChunk := false
		inTop5 := false
		firstRank := 0
		dcg := 0.0
		for rank, ci := range top {
			c := &chunks[ci]
			if c.doc == q.Doc {
				for t, n := range c.tokenCnt {
					docCnt[t] += n
				}
			}
			ok := c.doc == q.Doc && containsAllTokens(c.tokenCnt, q.goldToks)
			rel[rank] = ok
			if ok {
				anyInChunk = true
				if firstRank == 0 {
					firstRank = rank + 1
				}
				dcg += 1 / math.Log2(float64(rank+2))
				if rank < 5 {
					inTop5 = true
				}
			}
		}
		if inTop5 {
			r5++
		}
		if anyInChunk {
			r10++
		}
		if firstRank > 0 {
			mrr += 1 / float64(firstRank)
			// DCG@10 (binary relevance, not normalized by IDCG): each relevant
			// chunk in the top 10 adds 1/log2(rank+2); queries without a
			// matching chunk contribute zero. Values compare chunking strategies
			// under the same queries; they are not an IDCG-normalized nDCG.
			dcg10 += dcg
			if len(top) > 0 && rel[0] && len(chunks[top[0]].prov) > 0 {
				cite++
			}
		}
		if !anyInChunk && containsAllTokens(docCnt, q.goldToks) {
			split++
		}
		if q.Kind == "table" {
			tableN++
			ok := false
			for _, ci := range top {
				c := &chunks[ci]
				if c.doc != q.Doc {
					continue
				}
				all := true
				for _, pt := range q.partTokens {
					if len(pt) > 0 && !containsAllTokens(c.tokenCnt, pt) {
						all = false
						break
					}
				}
				if all && len(q.partTokens) > 0 {
					ok = true
					break
				}
			}
			if ok {
				tableComplete++
			}
		}
	}
	n := float64(len(queries))
	if n > 0 {
		res.recall5, res.recall10, res.mrr, res.dcg10 = r5/n, r10/n, mrr/n, dcg10/n
		res.citation, res.split = cite/n, split/n
	}
	res.tableQueries = tableN
	if tableN > 0 {
		res.tableComplete = tableComplete / float64(tableN)
	}
	return res
}

func runRetrieval(paths []string, budget, overlap, maxQueries int, avgdlCap float64) error {
	var docs []parsedDoc
	for _, p := range paths {
		data := mustRead(p)
		doc, err := owl.Parse(context.Background(), owl.NewSource(p, bytes.NewReader(data)))
		if err != nil {
			fmt.Fprintf(os.Stderr, "rag-eval: parse %s: %v\n", p, err)
			return err
		}
		docs = append(docs, parsedDoc{path: p, doc: doc})
	}
	queries := generateQueries(docs, maxQueries)
	if len(queries) == 0 {
		return fmt.Errorf("no retrieval queries generated (need documents with text or tables)")
	}
	byKind := map[string]int{}
	for _, q := range queries {
		byKind[q.Kind]++
	}
	fmt.Printf("retrieval corpus: docs=%d queries=%d (passage=%d heading=%d table=%d) budget=%d overlap=%d\n",
		len(docs), len(queries), byKind["passage"], byKind["heading"], byKind["table"], budget, overlap)
	strategies := []struct {
		name string
		fn   func(*owl.Document, string, int, int) []evalChunk
	}{
		{"fixed", fixedChunks},
		{"recursive", recursiveChunks},
		{"heading", headingChunks},
		{"owl-structure", structureChunks},
	}
	fmt.Printf("%-14s %8s %6s %7s %7s %7s %7s %7s %7s %8s\n",
		"strategy", "chunks", "R@5", "R@10", "MRR", "DCG@10", "Citation", "Split", "TableQ", "TableCmp")
	for _, st := range strategies {
		var chunks []evalChunk
		for _, pd := range docs {
			chunks = append(chunks, st.fn(pd.doc, pd.path, budget, overlap)...)
		}
		res := evaluateRetrieval(st.name, chunks, queries, avgdlCap)
		fmt.Printf("%-14s %8d %6.3f %7.3f %7.3f %7.3f %7.3f %7.3f %7d %8.3f\n",
			res.name, res.chunks, res.recall5, res.recall10, res.mrr, res.dcg10,
			res.citation, res.split, res.tableQueries, res.tableComplete)
	}
	return nil
}
