#!/bin/sh
# OmniParseBench v1.1 (Datalab; scorer/code Apache-2.0, data licensed per source,
# see the dataset's licenses/ directory) fetcher: 4,532 single-page PDFs/PNGs
# under pages/ and per-page ground-truth test JSONs under gold/ (57,697 pass/fail
# tests, 29 suites). Scoring uses the official scorer:
#   uv pip install 'omni-parse-bench[benchmark]==1.13.2'
#   opb grade runs/<arm>/predictions   # predictions/<page_id>.json = {"pages":[{"html": ...}]}
#
# Usage: OMNI_DIR=<dir> sh tools/fetch-omniparse-bench.sh [--verify]
# HF_ENDPOINT defaults to hf-mirror.com (the upstream endpoint throttles per
# connection in this network). 12-way parallel fetch with magic-byte
# validation; resumable (valid non-empty files are skipped).
set -e
DEST="${OMNI_DIR:-/tmp/omniparse-bench}"
ENDPOINT="${HF_ENDPOINT:-https://hf-mirror.com}"
REPO="datasets/datalab-to/omni_parse_bench"
export DEST ENDPOINT REPO
mkdir -p "$DEST/pages" "$DEST/gold"

enum() {
  python3 - "$1" <<'PY'
import sys, os, urllib.request, json, re
kind = sys.argv[1]
ep = os.environ.get("HF_ENDPOINT", "https://hf-mirror.com")
url = f"{ep}/api/{os.environ['REPO']}/tree/main/{kind}?limit=1000"
files = []
while url:
    req = urllib.request.Request(url)
    with urllib.request.urlopen(req, timeout=60) as r:
        items = json.loads(r.read().decode())
    files.extend(it["path"] for it in items if it["type"] == "file")
    link = r.headers.get("Link")
    url = None
    if link:
        m = re.search(r'<([^>]+)>;\s*rel="next"', link)
        if m:
            url = m.group(1)
print("\n".join(files))
PY
}
enum pages > "$DEST/pages.list"
enum gold > "$DEST/gold.list"

if [ "${1:-}" = "--verify" ]; then
  bad=0
  while read p; do [ -s "$DEST/$p" ] || { echo "missing $p"; bad=$((bad+1)); }; done < "$DEST/pages.list"
  while read p; do [ -s "$DEST/$p" ] || { echo "missing $p"; bad=$((bad+1)); }; done < "$DEST/gold.list"
  echo "verify: $bad missing"
  exit "$bad"
fi

cat "$DEST/pages.list" "$DEST/gold.list" | xargs -P "${OMNI_PARALLEL:-12}" -n 1 -I{} sh -c '
  p="{}"
  case "$p" in
    *.pdf) m="%PDF"; n=5;;
    *.png) m="PNG"; n=8;;
    *) m=""; n=0;;
  esac
  [ -s "$DEST/$p" ] && { [ "$n" = 0 ] || head -c "$n" "$DEST/$p" | grep -q "$m"; } && exit 0
  curl -sL -m 600 -o "$DEST/$p.tmp" "$ENDPOINT/$REPO/resolve/main/$p"
  if [ "$n" = 0 ] || head -c "$n" "$DEST/$p.tmp" | grep -q "$m"; then mv "$DEST/$p.tmp" "$DEST/$p"; else rm -f "$DEST/$p.tmp"; fi
'
echo "done: $(ls "$DEST/pages" | wc -l) pages, $(ls "$DEST/gold" | wc -l) gold"
