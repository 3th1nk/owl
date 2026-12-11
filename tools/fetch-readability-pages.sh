#!/bin/sh
# 拉取 HTML 正文抽取基准：mozilla/readability 的 test/test-pages
# （130 个页面目录：source.html 输入 + expected-metadata.json 期望），
# 存放到 ${RD_PAGES:-/tmp/readability-pages}/test-pages/<页名>/。
# owl 的 HTML 后端为 readability 移植（NOTICE 第 1 项），此测试页集
# 即移植同源基准。许可 Apache-2.0。
# 语料不入库（.gitignore 已忽略），完整性以 tools/readability-pages.sha256
# 校验：sh tools/fetch-readability-pages.sh --verify（清单路径相对语料
# 根目录）。testdata/html 下入库 3 个小页（断言 html_test 同批），
# 全量用本脚本。
# 语料基点：mozilla/readability@test-pages@main（2026-12-11）。
#
# 用法：sh tools/fetch-readability-pages.sh [--verify]
#   缺省：全量 130 页（trees 枚举 + 12 路并行，每页拉 source.html
#   与 expected-metadata.json）；--verify 按清单校验，失败列出并返回非零。
set -e
DEST="${RD_PAGES:-/tmp/readability-pages}/test-pages"
# 清单路径解析为绝对路径：校验时要切到语料根目录，相对路径会失效。
SHA_LIST="$(cd "$(dirname "$0")" && pwd)/readability-pages.sha256"
BRANCH=main

if [ "${1:-}" = "--verify" ]; then
  status=0
  out="$(cd "$DEST" && shasum -a 256 -c "$SHA_LIST")" || status=$?
  # 全部通过时 grep -v 选不出行返回 1，不能让 set -e 误判为失败。
  printf '%s\n' "$out" | grep -v ': OK$' || true
  echo "校验通过 $(printf '%s\n' "$out" | grep -c ': OK$') 个文件，目录 $DEST"
  exit "$status"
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
echo "重生成清单正文：cd $DEST && find . -type f | sed 's|^\./||' | sort | xargs shasum -a 256（写入 $SHA_LIST 时保留头部注释）"
echo "语料基点：mozilla/readability@test-pages@$BRANCH"
