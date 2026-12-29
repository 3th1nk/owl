#!/bin/sh
# OmniParseBench four-suite subset run (bare-text and -ocr arms), same shape as
# run-pages.sh but over suite-pages.txt (763 pages). Runs on the Linux bench
# box (see README.md); resumable with atomic writes.
# Usage: [BIN=./owl] [WORK=<corpus dir>] [JOBS=8] [LIST=suite-pages.txt] sh run-suite.sh
BIN="${BIN:-./owl}"
WORK="${WORK:-.}"
JOBS="${JOBS:-8}"
LIST="${LIST:-suite-pages.txt}"
export BIN WORK JOBS LIST
cd "$WORK" || exit 1
[ -d pages ] || { echo "pages/ not found under WORK=$WORK" >&2; exit 1; }
[ -f "$LIST" ] || { echo "list not found: $LIST" >&2; exit 1; }
OUT=run-suite
export OUT
mkdir -p "$OUT/txt" "$OUT/txt-ocr"
date -u +%FT%TZ > "$OUT/start.txt"
# Arm 1: bare text (comparable to the pdftotext leaderboard row). PNG pages
# legitimately produce no output here (no text layer).
cat "$LIST" | xargs -P "$JOBS" -n 1 -I{} sh -c '
  [ -s "$OUT/txt/{}.txt" ] && exit 0
  "$BIN" -format text "pages/{}" > "$OUT/txt/{}.txt.tmp" 2>/dev/null && mv "$OUT/txt/{}.txt.tmp" "$OUT/txt/{}.txt" || rm -f "$OUT/txt/{}.txt.tmp"
'
ls "$OUT/txt" | wc -l > "$OUT/bare-count.txt"
date -u +%FT%TZ > "$OUT/bare-done.txt"
# Arm 2: -ocr (embedded PP-OCRv6 small tier, the published configuration).
cat "$LIST" | xargs -P "$JOBS" -n 1 -I{} sh -c '
  [ -s "$OUT/txt-ocr/{}.txt" ] && exit 0
  GOMEMLIMIT=3GiB "$BIN" -ocr -format text "pages/{}" > "$OUT/txt-ocr/{}.txt.tmp" 2>/dev/null && mv "$OUT/txt-ocr/{}.txt.tmp" "$OUT/txt-ocr/{}.txt" || rm -f "$OUT/txt-ocr/{}.txt.tmp"
'
ls "$OUT/txt-ocr" | wc -l > "$OUT/ocr-count.txt"
date -u +%FT%TZ > "$OUT/ocr-done.txt"
# One tar per arm: members are indexed by basename, so the two arms must not
# share an archive (both arms use identical page names).
tar czf run-suite-bare.tar.gz "$OUT/txt"
tar czf run-suite-ocr.tar.gz "$OUT/txt-ocr"
echo RUN_SUITE_DONE
