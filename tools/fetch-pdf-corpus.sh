#!/bin/sh
# Fetch S0-a cross-check corpus: 20 text-type samples from pdf.js test/pdfs
# (2026-12-11 list, filenames and SHAs as of that day's repo master), stored
# in /tmp/pdf-corpus/.
# Corpus is not committed; comparison baselines in docs/benchmarks.md.
# Corpus base: mozilla/pdf.js@361b4734bd74b343241a034195da6857265b1e13
# (master head on 2026-12-11; integrity pinned by tools/pdfjs-corpus.sha256).
#
# With FULL=1 fetches the full test/pdfs (tolerance-layer corpus, 1127 PDFs,
# see the full baseline section of docs/benchmarks.md) into
# ${PDF_CORPUS_FULL:-/tmp/pdf-corpus-full}/test/pdfs/.
# No sparse clone: bulk blob single stream repeatedly stalls on some networks
# (stuck twice at 20/45MB); per-file small transfers are reliable but slow
# (single stream ~40-80KB/s, 149MB total). Faster alternative on poor networks:
# manually download pdf.js-master.zip and extract only
# pdf.js-master/test/pdfs/*.pdf into $DEST -- the current baseline corpus
# comes from a manual zip download on 2026-12-11, integrity verified with
# tools/pdfjs-corpus.sha256.
set -e
DEST="${PDF_CORPUS:-/tmp/pdf-corpus}"

if [ "${FULL:-0}" = "1" ]; then
  DEST="${PDF_CORPUS_FULL:-/tmp/pdf-corpus-full}/test/pdfs"
  mkdir -p "$DEST"
  # Enumerate the list via git trees API (3 calls, authoritative and no
  # pagination ambiguity; contents API per_page paging once showed 6000+ duplicates).
  test_tree=$(gh api repos/mozilla/pdf.js/git/trees/master --jq '.tree[] | select(.path == "test") | .sha')
  pdfs_tree=$(gh api "repos/mozilla/pdf.js/git/trees/$test_tree" --jq '.tree[] | select(.path == "pdfs") | .sha')
  pdfs=$(gh api "repos/mozilla/pdf.js/git/trees/$pdfs_tree" --jq '.tree[].path | select(endswith(".pdf"))' | sort)
  echo "Full list: $(printf '%s\n' "$pdfs" | wc -l | tr -d ' ') PDFs"
  # 12-way parallel (can be several times faster when single-stream GitHub is ~40-80KB/s).
  printf '%s\n' "$pdfs" | xargs -P 12 -n 1 sh -c '
    dest="$0/$1"
    [ -s "$dest" ] && head -c 5 "$dest" | grep -q "%PDF-" && exit 0
    if gh api "repos/mozilla/pdf.js/contents/test/pdfs/$1" \
        -H "Accept: application/vnd.github.raw" > "$dest" 2>/dev/null \
       && head -c 5 "$dest" | grep -q "%PDF-"; then
      :
    else
      rm -f "$dest"
      echo "Failed $1"
    fi
  ' "$DEST"
  missing=0
  for name in $pdfs; do
    [ -s "$DEST/$name" ] || { echo "Missing $name"; missing=$((missing+1)); }
  done
  echo "Done: $(ls "$DEST" | wc -l | tr -d ' ') on disk, $missing missing, dir $DEST"
  echo "Corpus base: mozilla/pdf.js@$(gh api repos/mozilla/pdf.js/commits/master --jq .sha)"
  exit 0
fi
mkdir -p "$DEST"

CORPUS='
Embedded_font.pdf
ShowText-ShadingPattern.pdf
annotation-freetext.pdf
annotation-link-text-popup.pdf
annotation-text-widget.pdf
annotation-text-without-popup.pdf
arial_unicode_ab_cidfont.pdf
arial_unicode_en_cidfont.pdf
bug1947248_text.pdf
chrome-text-selection-markedContent.pdf
cidfont_cmap_overflow.pdf
complex_ttf_font.pdf
font_ascent_descent.pdf
freetext_no_appearance.pdf
freetexts.pdf
issue1002.pdf
issue10084_reduced.pdf
issue10175.pdf
issue10301.pdf
issue10402.pdf
issue1045.pdf
gradientfill.pdf
'

ok=0; fail=0
for name in $CORPUS; do
  dest="$DEST/$name"
  if [ -s "$dest" ] && head -c 5 "$dest" | grep -q "%PDF-"; then
    echo "Already have $name"
    ok=$((ok+1))
    continue
  fi
  if gh api "repos/mozilla/pdf.js/contents/test/pdfs/$name" \
      -H "Accept: application/vnd.github.raw" > "$dest" 2>/dev/null \
     && head -c 5 "$dest" | grep -q "%PDF-"; then
    echo "Fetching $name"
    ok=$((ok+1))
  else
    echo "Failed $name"
    rm -f "$dest"
    fail=$((fail+1))
  fi
done
echo "Done: $ok succeeded, $fail failed, dir $DEST"
