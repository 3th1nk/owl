package owl

import (
	"strings"
	"testing"
)

const mdSample = `# 使用手册

## 快速开始

安装后直接调用。

- 步骤甲
- 步骤乙

` + "```go\nprintln(\"hi\")\n```" + `

| 名称 | 值 |
| --- | --- |
| 甲 | 1 |
`

func TestMarkdownExportRoundTrip(t *testing.T) {
	doc := parseSource(t, "手册.md", mdSample)
	out := Markdown(doc)

	for _, want := range []string{
		"# 使用手册",
		"## 快速开始",
		"安装后直接调用。",
		"- 步骤甲",
		"- 步骤乙",
		"```go\nprintln(\"hi\")\n```",
		"| 名称 | 值 |",
		"| 甲 | 1 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("导出缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
}

func TestTextExport(t *testing.T) {
	doc := parseSource(t, "手册.md", mdSample)
	out := Text(doc)
	for _, want := range []string{"使用手册", "快速开始", "步骤甲", "名称\t值"} {
		if !strings.Contains(out, want) {
			t.Errorf("纯文本导出缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
}

func TestTextExportTable(t *testing.T) {
	doc := parseSource(t, "表.csv", "a,b\n1,2\n")
	out := Text(doc)
	if !strings.Contains(out, "a\tb") || !strings.Contains(out, "1\t2") {
		t.Errorf("CSV 表格导出不符:\n%s", out)
	}
}

// 格内换行在 md 管道表中以行内 <br/> 表达（GT 表格的格内换行即 br
// 节点，评测器归一化保留 br；管道表无法容纳真实换行）。
func TestMarkdownTableCellBreak(t *testing.T) {
	td := &TableData{Rows: 2, Cols: 1, Cells: [][]Cell{
		{{Text: "甲", Header: true}},
		{{Text: "第一行\n第二行"}},
	}}
	out := tableMarkdown(td)
	if !strings.Contains(out, "第一行<br/>第二行") || strings.Contains(out, "第一行\n") {
		t.Errorf("格内换行应渲染为 <br/>:\n%s", out)
	}
}

func TestWalkVisitsAll(t *testing.T) {
	doc := parseSource(t, "手册.md", mdSample)
	count := 0
	Walk(doc, func(n *Node) bool {
		count++
		return true
	})
	// 至少覆盖根 + 标题×2 + 段落 + 列表容器×1 + 列表项×2 + 代码 + 表格。
	if count < 9 {
		t.Errorf("遍历节点数 = %d, 偏少", count)
	}
}
