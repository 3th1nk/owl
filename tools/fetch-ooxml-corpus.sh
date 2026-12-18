#!/bin/sh
# Fetch OOXML cross-check corpus: DOCX/PPTX/XLSX samples from Apache POI
# test-data (Apache-2.0, industry-standard test corpus), stored in
# ${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi/<category>/.
# Corpus is not committed (.gitignore ignores it), integrity verified with
# tools/ooxml-corpus.sha256: sh tools/fetch-ooxml-corpus.sh --verify (manifest
# paths relative to corpus root; regeneration command in the manifest header
# comment).
# Corpus base: apache/poi test-data@trunk (POI default branch is trunk,
# head on 2026-12-11; earlier mistakenly used main causing 404).
#
# Usage: sh tools/fetch-ooxml-corpus.sh [--verify]
#   default: 15 curated entries (5 representative samples per category,
#   contents API fetched serially; same shape as fetch-pdf-corpus.sh default);
#   FULL=1: all three categories (document/slideshow/spreadsheet, trees
#   enumeration + 12-way parallel per file);
#   --verify only checks local files against the manifest, lists failures and
#   returns non-zero.
set -e
DEST="${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi"
# manifest path resolved to absolute: verification cds to the corpus root, relative paths break.
SHA_LIST="$(cd "$(dirname "$0")" && pwd)/ooxml-corpus.sha256"
BRANCH=trunk

if [ "${1:-}" = "--verify" ]; then
  status=0
  out="$(cd "$DEST" && shasum -a 256 -c "$SHA_LIST")" || status=$?
  # grep -v selects nothing when all pass (returns 1); don't let set -e misjudge it as failure.
  printf '%s\n' "$out" | grep -v ': OK$' || true
  echo "Verified $(printf '%s\n' "$out" | grep -c ': OK$') files in $DEST"
  exit "$status"
fi

# Curated list: 15 files (5 per category) covering common generator shapes
# and features (Word/charts/header-footer/master/SmartArt/macro sheet/clipped
# images, etc.). Features are noted by filename and POI usage; content is
# asserted by owl parsing tests.
DOC_CURATED='
51921-Word-Crash067.docx
52288.docx
60293.docx
Bug54771a.docx
Bug54771b.docx
'
PPT_CURATED='
2411-Performance_Up.pptx
45541_Footer.pptx
SampleShow.pptx
SmartArt.pptx
WithMaster.pptx
'
XLS_CURATED='
123233_charts.xlsx
45544.xlsx
46535.xlsx
47089.xlsm
ExcelPivotTableSample.xlsx
'

fetch_one() { # cat name dest
  if gh api "repos/apache/poi/contents/test-data/$1/$2" \
      -H "Accept: application/vnd.github.raw" > "$3" 2>/dev/null \
     && head -c 2 "$3" | grep -q "PK"; then
    echo "Fetching $1/$2"
  else
    echo "Failed $1/$2"
    rm -f "$3"
  fi
}

if [ "${FULL:-0}" != "1" ]; then
  # curated mode: fetch serially (15 files, minutes).
  mkdir -p "$DEST/document" "$DEST/slideshow" "$DEST/spreadsheet"
  ok=0; fail=0
  for name in $DOC_CURATED; do
    fetch_one document "$name" "$DEST/document/$name" && ok=$((ok+1)) || fail=$((fail+1))
  done
  for name in $PPT_CURATED; do
    fetch_one slideshow "$name" "$DEST/slideshow/$name" && ok=$((ok+1)) || fail=$((fail+1))
  done
  for name in $XLS_CURATED; do
    fetch_one spreadsheet "$name" "$DEST/spreadsheet/$name" && ok=$((ok+1)) || fail=$((fail+1))
  done
  echo "Done: $ok succeeded, $fail failed, dir $DEST"
  echo "Corpus base: apache/poi@test-data@$BRANCH"
  exit 0
fi

# full mode: trees enumeration + 12-way parallel per file.
td_tree=$(gh api "repos/apache/poi/git/trees/$BRANCH" --jq '.tree[] | select(.path == "test-data") | .sha')
mkdir -p "$DEST"
for cat in document slideshow spreadsheet; do
  cat_tree=$(gh api "repos/apache/poi/git/trees/$td_tree" --jq '.tree[] | select(.path == "'$cat'") | .sha')
  gh api "repos/apache/poi/git/trees/$cat_tree" --jq '.tree[].path | select(endswith(".docx") or endswith(".pptx") or endswith(".xlsx") or endswith(".xlsm"))' > "$DEST/$cat.list"
  echo "$cat: $(grep -c . "$DEST/$cat.list") files"
done

for cat in document slideshow spreadsheet; do
  mkdir -p "$DEST/$cat"
  cat "$DEST/$cat.list" | xargs -P 12 -n 1 sh -c '
    dest="$0/$1"
    [ -s "$dest" ] && head -c 2 "$dest" | grep -q "PK" && exit 0
    if gh api "repos/apache/poi/contents/test-data/'"$cat"'/$1" \
        -H "Accept: application/vnd.github.raw" > "$dest" 2>/dev/null \
       && head -c 2 "$dest" | grep -q "PK"; then
      :
    else
      rm -f "$dest"
      echo "Failed $1"
    fi
  ' "$DEST/$cat"
  echo "  $cat: $(ls "$DEST/$cat" | wc -l | tr -d ' ') on disk"
done
echo "Done: $DEST"
echo "Generate manifest: cd $DEST && find . -type f ! -name '*.list' | sed 's|^\./||' | sort | xargs shasum -a 256 > tools/ooxml-corpus.sha256"
echo "Corpus base: apache/poi@test-data@$BRANCH"
