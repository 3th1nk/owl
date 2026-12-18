#!/bin/sh
# Fetch HTML main-content extraction benchmark: mozilla/readability
# test/test-pages (130 page dirs: source.html input + expected-metadata.json
# expectation), stored in ${RD_PAGES:-/tmp/readability-pages}/test-pages/<page>/.
# owl's HTML backend is a readability port (NOTICE item 1); this test page
# set is the same-origin benchmark for the port. License Apache-2.0.
# Corpus is not committed (.gitignore ignores it), integrity verified with
# tools/readability-pages.sha256: sh tools/fetch-readability-pages.sh --verify
# (manifest paths relative to corpus root). testdata/html commits 3 small
# pages (assertions in html_test); use this script for the full set.
# Corpus base: mozilla/readability@test-pages@main (2026-12-11).
#
# Usage: sh tools/fetch-readability-pages.sh [--verify]
#   default: all 130 pages (trees enumeration + 12-way parallel, each page
#   fetches source.html and expected-metadata.json); --verify checks against
#   the manifest, lists failures and returns non-zero.
set -e
DEST="${RD_PAGES:-/tmp/readability-pages}/test-pages"
# manifest path resolved to absolute: verification cds to the corpus root, relative paths break.
SHA_LIST="$(cd "$(dirname "$0")" && pwd)/readability-pages.sha256"
BRANCH=main

if [ "${1:-}" = "--verify" ]; then
  status=0
  out="$(cd "$DEST" && shasum -a 256 -c "$SHA_LIST")" || status=$?
  # grep -v selects nothing when all pass (returns 1); don't let set -e misjudge it as failure.
  printf '%s\n' "$out" | grep -v ': OK$' || true
  echo "Verified $(printf '%s\n' "$out" | grep -c ': OK$') files in $DEST"
  exit "$status"
fi

tp_tree=$(gh api "repos/mozilla/readability/git/trees/$BRANCH" --jq '.tree[] | select(.path == "test") | .sha')
pages_tree=$(gh api "repos/mozilla/readability/git/trees/$tp_tree" --jq '.tree[] | select(.path == "test-pages") | .sha')
pages=$(gh api "repos/mozilla/readability/git/trees/$pages_tree" --jq '.tree[] | select(.type == "tree") | .path')
echo "Pages: $(printf '%s\n' "$pages" | wc -l | tr -d ' ')"

printf '%s\n' "$pages" | xargs -P 12 -n 1 sh -c '
  d="$0/$1"
  [ -s "$d/source.html" ] && exit 0
  mkdir -p "$d"
  gh api "repos/mozilla/readability/contents/test/test-pages/$1/source.html" \
    -H "Accept: application/vnd.github.raw" > "$d/source.html" 2>/dev/null || rm -rf "$d"
  gh api "repos/mozilla/readability/contents/test/test-pages/$1/expected-metadata.json" \
    -H "Accept: application/vnd.github.raw" > "$d/expected-metadata.json" 2>/dev/null || true
' "$DEST"

echo "Done: $(ls "$DEST" | wc -l | tr -d ' ') pages on disk, dir $DEST"
echo "Regenerate manifest body: cd $DEST && find . -type f | sed 's|^\./||' | sort | xargs shasum -a 256 (keep the header comment when writing $SHA_LIST)"
echo "Corpus base: mozilla/readability@test-pages@$BRANCH"
