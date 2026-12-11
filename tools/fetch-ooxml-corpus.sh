#!/bin/sh
# 拉取 OOXML 对拍语料：Apache POI test-data 的 DOCX/PPTX/XLSX 样本
# （Apache-2.0，业界标准测试语料），存放到
# ${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi/<类别>/。
# 语料不入库（.gitignore 已忽略），完整性以 tools/ooxml-corpus.sha256
# 校验：sh tools/fetch-ooxml-corpus.sh --verify（清单路径相对语料根
# 目录；重生成命令见清单头部注释）。
# 语料基点：apache/poi test-data@trunk（POI 默认分支为 trunk，
# 2026-12-11 当日 head；此前误写 main 曾致 404）。
#
# 用法：sh tools/fetch-ooxml-corpus.sh [--verify]
#   缺省：curated 名单 15 个（每类 5 个代表样本，contents API 串行
#   直拉，与 fetch-pdf-corpus.sh 缺省档同构）；
#   FULL=1：三类别全量（document/slideshow/spreadsheet，trees 枚举
#   + 12 路并行逐文件）；
#   --verify 只按清单校验本地文件，失败列出并返回非零。
set -e
DEST="${OOXML_CORPUS:-/tmp/ooxml-corpus}/poi"
# 清单路径解析为绝对路径：校验时要切到语料根目录，相对路径会失效。
SHA_LIST="$(cd "$(dirname "$0")" && pwd)/ooxml-corpus.sha256"
BRANCH=trunk

if [ "${1:-}" = "--verify" ]; then
  status=0
  out="$(cd "$DEST" && shasum -a 256 -c "$SHA_LIST")" || status=$?
  # 全部通过时 grep -v 选不出行返回 1，不能让 set -e 误判为失败。
  printf '%s\n' "$out" | grep -v ': OK$' || true
  echo "校验通过 $(printf '%s\n' "$out" | grep -c ': OK$') 个文件，目录 $DEST"
  exit "$status"
fi

# curated 名单：15 个（每类 5 个），覆盖常见生成器形态与特性
#（Word/图表/页眉页脚/master/SmartArt/宏表/裁剪图等）。特征以
# 文件名与 POI 用途注释，内容以 owl 解析断言为准。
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
    echo "拉取 $1/$2"
  else
    echo "失败 $1/$2"
    rm -f "$3"
  fi
}

if [ "${FULL:-0}" != "1" ]; then
  # curated 档：串行直拉（15 个，分钟级）。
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
  echo "完成：成功 $ok，失败 $fail，目录 $DEST"
  echo "语料基点：apache/poi@test-data@$BRANCH"
  exit 0
fi

# 全量档：trees 枚举 + 12 路并行逐文件。
td_tree=$(gh api "repos/apache/poi/git/trees/$BRANCH" --jq '.tree[] | select(.path == "test-data") | .sha')
mkdir -p "$DEST"
for cat in document slideshow spreadsheet; do
  cat_tree=$(gh api "repos/apache/poi/git/trees/$td_tree" --jq '.tree[] | select(.path == "'$cat'") | .sha')
  gh api "repos/apache/poi/git/trees/$cat_tree" --jq '.tree[].path | select(endswith(".docx") or endswith(".pptx") or endswith(".xlsx") or endswith(".xlsm"))' > "$DEST/$cat.list"
  echo "$cat: $(grep -c . "$DEST/$cat.list") 个文件"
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
      echo "失败 $1"
    fi
  ' "$DEST/$cat"
  echo "  $cat 落盘 $(ls "$DEST/$cat" | wc -l | tr -d ' ')"
done
echo "完成：目录 $DEST"
echo "生成清单：cd $DEST && find . -type f ! -name '*.list' | sed 's|^\./||' | sort | xargs shasum -a 256 > tools/ooxml-corpus.sha256"
echo "语料基点：apache/poi@test-data@$BRANCH"
