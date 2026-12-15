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
		// 表格 HTML-in-md：官方评测口径（表头进 thead/th，数据行 tbody/td）。
		"<table>",
		"<th>名称</th>",
		"<td>甲</td>",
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

// 格内换行在 md 内嵌 HTML 表中以行内 <br/> 表达（GT 表格的格内换行即
// br 节点，评测器归一化保留 br；cellHTMLText 统一转义 + 换行转 br）。
func TestMarkdownTableCellBreak(t *testing.T) {
	td := &TableData{Rows: 2, Cols: 1, Cells: [][]Cell{
		{{Text: "甲", Header: true}},
		{{Text: "第一行\n第二行"}},
	}}
	out := tableHTML(td)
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

func TestHTMLExport(t *testing.T) {
	doc := parseSource(t, "手册.md", mdSample)
	out := HTML(doc)
	for _, want := range []string{
		"<title>使用手册</title>",
		"<h1>使用手册</h1>",
		"<h2>快速开始</h2>",
		"<p>安装后直接调用。</p>",
		"<ul>", "<li>步骤甲</li>", "<li>步骤乙</li>",
		"<pre><code class=\"language-go\">println(&quot;hi&quot;)</code></pre>",
		"<table>", "<th>名称</th>", "<td>甲</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML 导出缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
}

func TestHTMLTableHeadSpan(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	root := doc.Root
	tbl := doc.NewNode()
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Table = &TableData{
		Rows: 2, Cols: 3,
		Cells: [][]Cell{
			{{Text: "名称", Header: true, ColSpan: 2}, {}, {Text: "值", Header: true}},
			{{Text: "甲", RowSpan: 2}, {Text: "乙"}, {Text: "1"}},
			{{}, {Text: "丙"}, {Text: "2"}},
		},
	}
	doc.AddChild(root, tbl)
	out := HTML(doc)
	for _, want := range []string{
		"<thead>",
		`<th colspan="2">名称</th>`,
		"<th>值</th>",
		`<td rowspan="2">甲</td>`,
		"</thead>",
		"<tbody>",
		"<td>丙</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML 表格导出缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
	// 被跨度覆盖的零值格不得再产出单元格（乙/1/丙/2 共 4 个实体格）。
	if strings.Count(out, "<td>") != 4 {
		t.Errorf("覆盖格被重复产出:\n%s", out)
	}
}

func TestContentListExport(t *testing.T) {
	doc := parseSource(t, "手册.md", mdSample)
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	out := string(data)
	for _, want := range []string{
		`"type": "text"`,
		`"text_level": 1`,
		`"type": "list"`,
		`"list_items"`,
		`"type": "table"`,
		`"table_body": "<table>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("content_list 缺少 %q。\n完整输出:\n%s", want, out)
		}
	}
}
