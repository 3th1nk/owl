# RAG data preparation

owl turns any supported document into retrieval-ready passages: one parse,
one IR, then chunks that carry heading paths and source provenance. No
embedding, vector store or model runs inside owl — those belong to the
consuming application.

## Chunks

`owl.Chunks(doc, owl.ChunkOptions{Budget, Overlap, Count})` splits the IR into
retrieval passages:

- Sections are bounded by headings; every chunk carries its `heading_path`
  (outermost first), including sheet and slide group labels.
- The budget is measured in runes, or in whatever unit the caller's `Count`
  function returns (typically tokens) — chunking never binds to a specific
  tokenizer.
- Tables are kept whole and render as GFM pipe tables (span/nested structure
  keeps HTML). Oversized plain tables split at row boundaries with the header
  block repeated into `Context`; `Context + "\n" + Text` reconstructs the
  source rows in order. A single row exceeding the budget is kept whole and
  flagged `oversized`.
- Each chunk aggregates its contributing source locations (`prov`): page
  rectangles with locators, DOCX/ODF anchors, sheet ranges (`sheet` + `A1:D9`),
  DOM paths and line ranges.

## Usage example

[`examples/rag`](../examples/rag/main.go) parses documents and prints one JSON
object per chunk — the shape an ingestion pipeline consumes:

```sh
go run ./examples/rag -budget 1500 -overlap 100 report.pdf quotes.xlsx
```

## Corpus evaluation

[`tools/rag-eval`](../tools/rag-eval/main.go) measures structural chunking
quality over a corpus: chunk counts, size distribution (p95/max), oversized
passages, heading-path coverage and — enforced — provenance coverage (the run
fails on chunks without provenance):

```sh
go run ./tools/rag-eval -budget 1500 corpus/*.pdf
```

For an end-to-end offline retrieval comparison, `-retrieval` chunks the same
parsed corpus with four strategies (fixed-size windows, block-recursive,
section-heading and owl's structure-aware `owl.Chunks`), generates a
deterministic query set from parsed headings, passages and table rows, and
ranks all chunks with the same lexical BM25 retriever. It reports Recall@5,
Recall@10, MRR, nDCG@10, citation accuracy (top-1 relevant chunk carries
provenance), split-answer incidence and table-answer completeness. No
embedding model or external service is involved:

```sh
go run ./tools/rag-eval -retrieval -budget 500 -overlap 100 -max-queries 200 corpus/*.pdf
```

Provenance completeness itself is institutionalized as a cross-format test
(`TestProvenanceCoverageCrossFormat`): every content node of every supported
format must carry a bounding box or locators, so `chunks`, `content_list`,
Markdown source mapping and JSON exports can always be traced back to the
source.

## Boundaries

Chunking quality depends on upstream extraction: heading detection drives the
paths, and OCR-backed scanned documents inherit OCR quality. Retrieval,
ranking and answer generation belong to the consuming application; owl does
not embed, index or summarize.
