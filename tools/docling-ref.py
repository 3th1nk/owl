#!/usr/bin/env python3
"""Generate docling reference text for owlcmp -refdir.

Purpose (external reference cross-check):
  pdf -- reading-order text lines from docling-parse (docling's PDF text
         layer), joined line by line; replaces the text-layer subset of
         OmniDocBench that cannot obtain source PDFs (P2 stratified alignment).
  doc -- plain-text export from docling's light-format backends
         (DOCX/PPTX/XLSX/HTML/Markdown/CSV/TXT) (P1: consistent with the
         corresponding docling backends on the comparison corpus).

Usage: python tools/docling-ref.py <pdf|doc> <input dir> <output dir> [-P workers] [-timeout seconds]
  Recursively enumerates the input directory and writes
  <output dir>/<filename without extension>.txt by relative path;
  failures are written to <output dir>/_failures.tsv (owlcmp treats them as
  missing reference text).
  Then cross-check: go run ./cmd/owlcmp -refdir <output dir> -ext <ext> <input dir>
  In pdf mode each file runs in an isolated subprocess: docling-parse is a
  native library and pathological samples can segfault (pdf.js corpus
  issue19800.pdf measured SIGSEGV on 7.29.1); a single-file crash or timeout
  only marks that file's reference as failed.

Environment (evaluation-machine only, not shipped; docling 2.158.0 /
docling-parse 7.29.1 verified 2026-12-12):
  uv venv --python 3.12 /tmp/owl-docling-venv
  uv pip install --python /tmp/owl-docling-venv/bin/python docling docling-parse
  /tmp/owl-docling-venv/bin/python -I tools/docling-ref.py ...

Projection conventions (aligned with owl.Text; smaller differences expose
real content divergence):
  - pdf: skip text lines in invisible rendering modes (Tr 3/7, OCR hidden
    layer) -- owl.Text excludes LayerInvisible and docling's own text path
    filters them too; map U+0000 to U+FFFD (same as docling; unmappable glyphs
    stay visible).
  - doc: restore Markdown tables embedded in docling's plain-text export to
    tab-separated rows (same convention as owl.Text table projection); skip
    separator rows.
"""
import argparse
import re
import subprocess
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

PDF_EXTS = {".pdf"}
DOC_EXTS = {".docx", ".pptx", ".xlsx", ".xlsm", ".html", ".htm", ".md", ".markdown", ".csv", ".txt"}

_local = threading.local()  # one parser instance per thread (thread-safety boundary unknown; do not share)

_SEP_ROW = re.compile(r"^\|[\s:|\-]+\|$")
_CELL_SPLIT = re.compile(r"(?<!\\)\|")

def unmark_tables(text):
    """Convert Markdown table rows to tab-separated; drop separator rows."""
    out = []
    for line in text.split("\n"):
        s = line.strip()
        if not s.startswith("|"):
            out.append(line)
        elif not _SEP_ROW.match(s):
            cells = [c.strip().replace("\\|", "|") for c in _CELL_SPLIT.split(s[1:-1])]
            out.append("\t".join(cells))
    return "\n".join(out)

def pdf_text(path):
    """docling-parse: extract reading-order text lines per page."""
    from docling_parse.pdf_parser import ContentConfig, ContentLevel, DoclingPdfParser
    from docling_core.types.doc.page import PdfCellRenderingMode

    parser = getattr(_local, "pdf_parser", None)
    if parser is None:
        parser = _local.pdf_parser = DoclingPdfParser(loglevel="fatal")
    cfg = ContentConfig(
        char_cells_content_level=ContentLevel.COMPUTE,
        word_cells_content_level=ContentLevel.SKIP,
        line_cells_content_level=ContentLevel.COMPUTE_AND_MATERIALIZE,
        shapes_content_level=ContentLevel.SKIP,
    )
    invisible = {PdfCellRenderingMode.INVISIBLE, PdfCellRenderingMode.ONLY_CLIPPING}
    doc = parser.load(str(path), lazy=True, content_config=cfg)
    try:
        lines = []
        for page_no in range(1, doc.number_of_pages() + 1):
            for cell in doc.get_page(page_no).textline_cells:
                if cell.rendering_mode not in invisible:
                    lines.append(cell.text.replace("\x00", "\ufffd"))
        return "\n".join(lines)
    finally:
        doc.unload()

def doc_text(path):
    """docling DocumentConverter: plain-text export, tables restored to tab-separated."""
    from docling.datamodel.base_models import ConversionStatus
    from docling.document_converter import DocumentConverter

    conv = getattr(_local, "converter", None)
    if conv is None:
        conv = _local.converter = DocumentConverter()
    result = conv.convert(str(path))
    if result.status == ConversionStatus.FAILURE:
        raise RuntimeError(f"conversion failed: {result.error_message or ''}"[:200])
    return unmark_tables(result.document.export_to_text())

def pdf_text_isolated(path, timeout):
    """Run docling-parse in a subprocess to isolate native crashes; return reference text."""
    try:
        r = subprocess.run([sys.executable, "-I", __file__, "--pdf-one", str(path)],
                           capture_output=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        raise RuntimeError(f"parse timed out ({timeout}s)") from None
    if r.returncode != 0:
        # Negative return code = killed by signal (-11 is SIGSEGV); for a
        # Python exception take the last stderr line (type and message),
        # stripping the verbose document key prefix.
        if r.returncode < 0:
            raise RuntimeError(f"docling-parse failed: signal {-r.returncode}")
        lines = r.stderr.decode("utf-8", "replace").strip().splitlines()
        detail = lines[-1] if lines else f"exit code {r.returncode}"
        detail = re.sub(r"with key key=.*?\.pdf: ", "", detail)
        raise RuntimeError(f"docling-parse failed: {detail[:200]}")
    return r.stdout.decode("utf-8", "replace")

def run_one(mode, src, rel, out, timeout=60):
    """Return (relative path, ok|empty|fail, char count, error message)."""
    dest = out / rel.with_suffix(".txt")
    try:
        if mode == "pdf":
            text = pdf_text_isolated(src, timeout)
        else:
            text = doc_text(src)
    except Exception as e:  # single-file failure does not abort the batch
        dest.unlink(missing_ok=True)  # remove stale reference from a previous run
        return rel, "fail", 0, f"{type(e).__name__}: {e}"[:200]
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(text, encoding="utf-8")
    return rel, "ok" if text.strip() else "empty", len(text), ""

def main(mode, src, dst, workers, timeout):
    src, dst = Path(src), Path(dst)
    exts = PDF_EXTS if mode == "pdf" else DOC_EXTS
    files = sorted(p for p in src.rglob("*") if p.is_file() and p.suffix.lower() in exts)
    print(f"mode {mode}, corpus {len(files)} files", flush=True)
    stats, fails = {}, []
    start = time.time()
    with ThreadPoolExecutor(max_workers=workers) as ex:
        jobs = ((p, p.relative_to(src)) for p in files)
        for rel, status, size, err in ex.map(
                lambda job: run_one(mode, job[0], job[1], dst, timeout), jobs):
            s = stats.setdefault(rel.suffix.lower(), {"ok": 0, "empty": 0, "fail": 0, "chars": 0})
            s[status] += 1
            s["chars"] += size
            if status == "fail":
                fails.append((str(rel), err))
    print(f"{'category':<8} {'ok':>5} {'empty':>6} {'fail':>5} {'chars':>10}")
    for cat in sorted(stats):
        s = stats[cat]
        print(f"{cat:<8} {s['ok']:>5} {s['empty']:>6} {s['fail']:>5} {s['chars']:>10}")
    total = sum(s['ok'] + s['empty'] + s['fail'] for s in stats.values())
    done = total - len(fails)
    print(f"reference generation succeeded: {done}/{total} = {100.0*done/total:.1f}%, elapsed {time.time()-start:.0f}s" if total else "no files")
    if fails:
        (dst / "_failures.tsv").write_text(
            "".join(f"{name}\t{err}\n" for name, err in fails), encoding="utf-8")
        print(f"failures ({len(fails)}; full list in _failures.tsv; first 10):")
        for name, err in fails[:10]:
            print(f"  {name}: {err}")

if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--pdf-one":  # child-process entry: write reference text to stdout
        sys.stdout.buffer.write(pdf_text(Path(sys.argv[2])).encode("utf-8"))
        sys.exit()
    ap = argparse.ArgumentParser(description="generate docling reference text (for owlcmp -refdir comparison)")
    ap.add_argument("mode", choices=["pdf", "doc"], help="pdf = docling-parse; doc = docling light-format backends")
    ap.add_argument("src", help="input directory (enumerated recursively)")
    ap.add_argument("dst", help="output directory (writes <filename without extension>.txt by relative path)")
    ap.add_argument("-P", type=int, default=8, help="number of workers")
    ap.add_argument("-timeout", type=int, default=60, help="per-file timeout in seconds for pdf mode")
    a = ap.parse_args()
    main(a.mode, a.src, a.dst, a.P, a.timeout)
