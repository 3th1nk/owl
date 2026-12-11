#!/usr/bin/env python3
"""docling 参照文本生成：为 owlcmp -refdir 预生成参照纯文本。

用途（design.md 第十三章出口判据的外部参照）：
  pdf — docling-parse（docling 的 PDF 文本层）的阅读序文本行，逐行拼接；
        替代拿不到源 PDF 的 OmniDocBench 数字版子集（P2 分层对齐）。
  doc — docling 轻格式后端（DOCX/PPTX/XLSX/HTML/Markdown/CSV/TXT）的
        纯文本导出（P1「与 docling 对应后端在对照集上一致」）。

用法：python tools/docling-ref.py <pdf|doc> <输入目录> <输出目录> [-P 并发] [-timeout 秒]
  递归枚举输入目录，按相对路径写 <输出目录>/<文件名去扩展名>.txt；
  失败清单写 <输出目录>/_failures.tsv（owlcmp 侧记为参照文本缺失）。
  随后对拍：go run ./cmd/owlcmp -refdir <输出目录> -ext <扩展名> <输入目录>
  pdf 模式逐文件起子进程隔离：docling-parse 是原生库，病态样本会段
  错误（pdf.js 语料 issue19800.pdf 在 7.29.1 上实测 SIGSEGV），单文件
  崩溃或超时只记为该文件参照失败。

环境（依赖仅评测机安装，不进发布物；docling 2.158.0 /
docling-parse 7.29.1 核对，2026-12-12）：
  uv venv --python 3.12 /tmp/owl-docling-venv
  uv pip install --python /tmp/owl-docling-venv/bin/python docling docling-parse
  /tmp/owl-docling-venv/bin/python -I tools/docling-ref.py ...

投影口径（与 owl.Text 对齐，差异越小越能暴露真实的内容分歧）：
  - pdf：不可见渲染模式（Tr 3/7，OCR 隐藏层）的文本行不计——owl.Text
    排除 LayerInvisible，docling 自身文本路径同样过滤；U+0000 换
    U+FFFD（docling 同款，无法映射的字形保持可见）。
  - doc：docling 的纯文本导出内嵌 Markdown 表格，还原为制表符分隔行
    （owl.Text 的表格投影同口径），分隔行不计。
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

_local = threading.local()  # 每线程一份解析器实例（线程安全边界未知，不跨线程共享）

_SEP_ROW = re.compile(r"^\|[\s:|\-]+\|$")
_CELL_SPLIT = re.compile(r"(?<!\\)\|")

def unmark_tables(text):
    """Markdown 表格行还原为制表符分隔，分隔行丢弃。"""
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
    """docling-parse：逐页取阅读序文本行。"""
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
    """docling DocumentConverter：纯文本导出，表格还原为制表符分隔。"""
    from docling.datamodel.base_models import ConversionStatus
    from docling.document_converter import DocumentConverter

    conv = getattr(_local, "converter", None)
    if conv is None:
        conv = _local.converter = DocumentConverter()
    result = conv.convert(str(path))
    if result.status == ConversionStatus.FAILURE:
        raise RuntimeError(f"转换失败: {result.error_message or ''}"[:200])
    return unmark_tables(result.document.export_to_text())

def pdf_text_isolated(path, timeout):
    """子进程里跑 docling-parse，隔离原生崩溃；返回参照文本。"""
    try:
        r = subprocess.run([sys.executable, "-I", __file__, "--pdf-one", str(path)],
                           capture_output=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        raise RuntimeError(f"解析超时（{timeout}s）") from None
    if r.returncode != 0:
        # 负退出码 = 被信号终止（-11 即 SIGSEGV）；Python 异常取 stderr 末行
        # （异常类型与消息），去掉冗长的文档 key 前缀。
        if r.returncode < 0:
            raise RuntimeError(f"docling-parse 失败: 信号 {-r.returncode}")
        lines = r.stderr.decode("utf-8", "replace").strip().splitlines()
        detail = lines[-1] if lines else f"退出码 {r.returncode}"
        detail = re.sub(r"with key key=.*?\.pdf: ", "", detail)
        raise RuntimeError(f"docling-parse 失败: {detail[:200]}")
    return r.stdout.decode("utf-8", "replace")

def run_one(mode, src, rel, out, timeout=60):
    """返回 (相对路径, ok|empty|fail, 字符数, 错误信息)。"""
    dest = out / rel.with_suffix(".txt")
    try:
        if mode == "pdf":
            text = pdf_text_isolated(src, timeout)
        else:
            text = doc_text(src)
    except Exception as e:  # 单文件失败不拖垮批次
        dest.unlink(missing_ok=True)  # 清掉上次运行可能留下的旧参照
        return rel, "fail", 0, f"{type(e).__name__}: {e}"[:200]
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(text, encoding="utf-8")
    return rel, "ok" if text.strip() else "empty", len(text), ""

def main(mode, src, dst, workers, timeout):
    src, dst = Path(src), Path(dst)
    exts = PDF_EXTS if mode == "pdf" else DOC_EXTS
    files = sorted(p for p in src.rglob("*") if p.is_file() and p.suffix.lower() in exts)
    print(f"模式 {mode}，语料 {len(files)} 个文件", flush=True)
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
    print(f"{'类别':<8} {'ok':>5} {'empty':>6} {'fail':>5} {'字符量':>10}")
    for cat in sorted(stats):
        s = stats[cat]
        print(f"{cat:<8} {s['ok']:>5} {s['empty']:>6} {s['fail']:>5} {s['chars']:>10}")
    total = sum(s['ok'] + s['empty'] + s['fail'] for s in stats.values())
    done = total - len(fails)
    print(f"参照生成成功：{done}/{total} = {100.0*done/total:.1f}%，耗时 {time.time()-start:.0f}s" if total else "无文件")
    if fails:
        (dst / "_failures.tsv").write_text(
            "".join(f"{name}\t{err}\n" for name, err in fails), encoding="utf-8")
        print(f"失败清单（{len(fails)} 个，全量见 _failures.tsv；前 10）：")
        for name, err in fails[:10]:
            print(f"  {name}: {err}")

if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--pdf-one":  # 子进程入口：参照文本写到 stdout
        sys.stdout.buffer.write(pdf_text(Path(sys.argv[2])).encode("utf-8"))
        sys.exit()
    ap = argparse.ArgumentParser(description="docling 参照文本生成（供 owlcmp -refdir 对拍）")
    ap.add_argument("mode", choices=["pdf", "doc"], help="pdf = docling-parse；doc = docling 轻格式后端")
    ap.add_argument("src", help="输入目录（递归枚举）")
    ap.add_argument("dst", help="输出目录（按相对路径写 <文件名去扩展名>.txt）")
    ap.add_argument("-P", type=int, default=8, help="并发数")
    ap.add_argument("-timeout", type=int, default=60, help="pdf 模式单文件超时秒数")
    a = ap.parse_args()
    main(a.mode, a.src, a.dst, a.P, a.timeout)
