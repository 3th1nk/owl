#!/bin/sh
# 拉取 OOXML 对拍语料：Apache POI test-data 的 DOCX/PPTX/XLSX 样本
# （Apache-2.0，业界标准测试语料），存放到
# ${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi/<类别>/。
# 语料不入库（.gitignore 已忽略），完整性以 tools/ooxml-corpus.sha256
# 校验（sh tools/fetch-ooxml-corpus.sh --verify）。
# 语料基点：apache/poi test-data（2026-12-11 当日 main head）。
# 单元级小样本（testdata/docx|pptx|xlssx 下的 7 个 POI 样本）直接
# 入库，见 testdata/README.md。
#
# 用法：sh tools/fetch-ooxml-corpus.sh [--verify]
#   缺省逐类别枚举 + 12 路并行逐文件拉取（gh 认证 5000 次/时）；
#   --verify 只按清单校验本地文件。
set -e
DEST="${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi"
SHA_LIST="$(dirname "$0")/ooxml-corpus.sha256"

if [ "${1:-}" = "--verify" ]; then
  (cd "$(dirname "$SHA_LIST")" && shasum -a 256 -c "$(basename "$SHA_LIST")")
  exit 0
fi

CATEGORIES="document slideshow spreadsheet"
mkdir -p "$DEST"

for cat in $CATEGORIES; do
  echo "枚举 test-data/$cat ..."
  # trees API 枚举权威无分页歧义（pdf.js 语料批的教训）。
  td_tree=$(gh api repos/apache/poi/git/trees/main --jq '.tree[] | select(.path == "test-data") | .sha')
  cat_tree=$(gh api "repos/apache/poi/git/trees/$td_tree" --jq ".tree[] | select(.path == \"$cat\") | .sha")
  gh api "repos/apache/poi/git/trees/$cat_tree" --jq '.tree[] | select(.blob) | .path + " " + .sha' > "$DEST/$cat.paths"
  total=$(grep -c . "$DEST/$cat.paths")
  echo "  $cat: $total 个文件"
  mkdir -p "$DEST/$cat"
  # 逐文件：contents API 拿内容；SHA 记入清单（拉取完成后统一汇总）。
  cut -d' ' -f1 "$DEST/$cat.paths" | grep '\.\(docx\|pptx\|xlsx\|xlsm\)$' | xargs -P 12 -n 1 sh -c '
    dest="$0/$1"
    [ -s "$dest" ] && exit 0
    gh api "repos/apache/poi/contents/test-data/$2/$1" -H "Accept: application/vnd.github.raw" > "$dest" || rm -f "$dest"
  ' "$DEST/$cat" "$cat"
done

# 汇总 SHA-256 清单（相对语料根的路径）。
(cd "$DEST" && find . -type f ! -name "*.paths" | sed 's|^\./||' | sort | xargs shasum -a 256 > "$SHA_LIST")
echo "完成：$(grep -c . "$SHA_LIST") 个文件，清单 $SHA_LIST"
echo "校验：sh tools/fetch-ooxml-corpus.sh --verify（在语料根执行时）"
