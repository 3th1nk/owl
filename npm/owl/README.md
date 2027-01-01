# @3th1nk/owl

Command line tool of [owl](https://github.com/3th1nk/owl), a pure-Go universal document parsing and export library.

```sh
npx @3th1nk/owl -format md report.docx        # run without installing
npm install -g @3th1nk/owl                    # global install, binary `owl`
owl -format json-slices -o ir/ report.xlsx    # IR JSON for @3th1nk/owl-view
```

Parses PDF, DOCX, XLSX, XLSB, PPTX, DOC, XLS, PPT, ODT, ODS, ODP, OFD, RTF, HTML, Markdown, TXT, CSV, TSV, EPUB, MHTML, EML, Outlook MSG, ZIP/TAR archives and images into a structured IR (`json` / `json-slices` / `content_list`) or projections (`text` / `md` / `html` / `jsonl` / `csv` / `tsv` / `chunks`), and exports DOCX, XLSX, EPUB and PDF. Scanned PDFs and images work out of the box through the embedded OCR models; optional layout, formula and multilingual recognition models are managed with `owl models download`. Attachments and archive entries can be listed with `-format info` and parsed recursively (`-recurse-depth`, `-entry`), and `-format debug` renders an offline page/block/table-grid view.

Each npm install downloads only the prebuilt binary for its platform (~55-70 MB — the OCR models are embedded in the binary). Other install channels (GitHub release archives, `go install`) are described in the [main README](https://github.com/3th1nk/owl#installation). For npm-managed installs update with `npm install -g @3th1nk/owl@latest`; `owl upgrade` also works and replaces the binary in place.
