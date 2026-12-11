#!/bin/sh
# 拉取 HTML 正文抽取基准：mozilla/readability 的 test/test-pages
# （130 个页面目录：source.html 输入 + expected-metadata.json 期望），
# 存放到 ${RD_PAGES:-/tmp/readability-pages}/test-pages/<页名>/。
# owl 的 HTML 后端为 readability 移植（NOTICE 第 1 项），此测试页集
# 即移植同源基准。许可 Apache-2.0。
# 语料不入库（.gitignore 已忽略）；testdata/html 下入库 3 个小页
# （断言 html_test 同批），全量用本脚本。
# 语料基点：mozilla/readability@test-pages@main（2026-12-11）。
#
# 用法：sh tools/fetch-readability-pages.sh [--verify]
#   缺省：全量 130 页（trees 枚举 + 12 路并行，每页拉 source.html
#   与 expected-metadata.json）；--verify 按清单校验。
set -e
DEST="${RD_PAGES:-/tmp/readability-pages}/test-pages"
SHA_LIST="$(dirname "$0")/readability-pages.sha256"
BRANCH=main

if [ "${1:-}" = "--verify" ]; then
  (cd "$(dirname "$SHA_LIST")/.." && shasum -a 256 -c "$(basename "$SHA_LIST")")
  exit 0
fi

tp_tree=$(gh api "repos/mozilla/readability/git/trees/$BRANCH" --jq '.tree[] | select(.path == "test") | .sha')
pages_tree=$(gh api "repos/mozilla/readability/git/trees/$tp_tree" --jq '.tree[] | select(.path == "test-pages") | .sha')
pages=$(gh api "repos/mozilla/readability/git/trees/$pages_tree" --jq '.tree[] | select(.type == "tree") | .path')
echo "页面数 $(printf '%s\n' "$pages" | wc -l | tr -d ' ')"

printf '%s\n' "$pages" | xargs -P 12 -n 1 sh -c '
  d="$0/$1"
  [ -s "$d/source.html" ] && exit 0
  mkdir -p "$d"
  gh api "repos/mozilla/readability/contents/test/test-pages/$1/source.html" \
    -H "Accept: application/vnd.github.raw" > "$d/source.html" 2>/dev/null || rm -rf "$d"
  gh api "repos/mozilla/readability/contents/test/test-pages/$1/expected-metadata.json" \
    -H "Accept: application/vnd.github.raw" > "$d/expected-metadata.json" 2>/dev/null || true
' "$DEST"

echo "完成：落盘 $(ls "$DEST" | wc -l | tr -d ' ') 页，目录 $DEST"
echo "生成清单：cd $DEST && find . -type f | sed 's|^\./||' | sort | xargs shasum -a 256 > $SHA_LIST"
echo "语料基点：mozilla/readability@test-pages@$BRANCH"
