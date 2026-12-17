package owl

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// parseText 把纯文本解析为 IR：按空行切分段落，并用启发式识别编号标题。
func parseText(ctx context.Context, doc *Document, data []byte) error {
	lines := strings.Split(string(data), "\n")

	// 逐行累积段落，空行结束一个段落；记录段落占用的行范围用于溯源。
	var (
		para    []string
		first   int // 当前段落首行号（1 起），0 表示不在段落中
		last    int // 当前段落末行号
		lineNum int
	)
	flush := func() {
		if first == 0 {
			return
		}
		text := strings.Join(para, "\n")
		n := doc.NewNode()
		node := doc.Node(n)
		node.Layer = LayerBody
		node.Text = text
		if level := headingLevel(para[0]); level > 0 {
			node.Type = LabelSectionHeader
			node.Level = level
		} else {
			node.Type = LabelText
		}
		node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: lineRange(first, last)}}}}
		doc.AddChild(doc.Root, n)
		para, first = nil, 0
	}

	for _, line := range lines {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		lineNum++
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if first == 0 {
			first = lineNum
		}
		last = lineNum
		para = append(para, strings.TrimRight(line, "\r"))
	}
	flush()
	return nil
}

// headingLevel 依据首行推断标题层级，非标题返回 0。
// 识别"第 X 章/节/篇"与"1."、"1.2"、"一、"式的编号标题。
var (
	reChapter = regexp.MustCompile(`^第\s*[\d一二三四五六七八九十百]+\s*[章篇]`)
	reSection = regexp.MustCompile(`^第\s*[\d一二三四五六七八九十百]+\s*节`)
	reNumHead = regexp.MustCompile(`^(\d+(?:\.\d+)*)[.、\s]`)
)

func headingLevel(line string) int {
	switch {
	case reChapter.MatchString(line):
		return 1
	case reSection.MatchString(line):
		return 2
	}
	if m := reNumHead.FindStringSubmatch(line); m != nil {
		// "1." 为一级，"1.2" 为二级，以此类推。
		return 1 + strings.Count(m[1], ".")
	}
	return 0
}

// lineRange 把行号区间格式化为溯源定位值。
func lineRange(first, last int) string {
	if first == last {
		return strconv.Itoa(first)
	}
	return strconv.Itoa(first) + "-" + strconv.Itoa(last)
}
