package owl

import (
	"strings"
	"testing"
)

func TestParseMarkdownHeadings(t *testing.T) {
	doc := parseSource(t, "a.md", "# 文档标题\n\n## 第一节\n\n正文段落。")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 3 {
		t.Fatalf("节点数 = %d, 期望 3", len(nodes))
	}
	if nodes[0].Type != LabelTitle || nodes[0].Level != 1 || nodes[0].Text != "文档标题" {
		t.Errorf("一级标题不符: %+v", nodes[0])
	}
	if nodes[1].Type != LabelSectionHeader || nodes[1].Level != 2 || nodes[1].Text != "第一节" {
		t.Errorf("二级标题不符: %+v", nodes[1])
	}
	if nodes[2].Type != LabelText || nodes[2].Text != "正文段落。" {
		t.Errorf("段落不符: %+v", nodes[2])
	}
}

func TestParseMarkdownList(t *testing.T) {
	doc := parseSource(t, "b.md", "- 甲\n- 乙\n\n1. 第一\n2. 第二")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("顶层节点数 = %d, 期望 2", len(nodes))
	}
	list, ordered := nodes[0], nodes[1]
	if list.Type != LabelGroup || list.Group.Kind != GroupList {
		t.Fatalf("无序列表容器不符: %+v", list)
	}
	if ordered.Attrs["md.ordered"] != true {
		t.Errorf("有序列表 md.ordered = %v, 期望 true", ordered.Attrs["md.ordered"])
	}
	if len(list.Children) != 2 || doc.Node(list.Children[0]).Text != "甲" {
		t.Errorf("无序列表项不符: %+v", list.Children)
	}
	if len(ordered.Children) != 2 || doc.Node(ordered.Children[1]).Text != "第二" {
		t.Errorf("有序列表项不符: %+v", ordered.Children)
	}
}

func TestParseMarkdownCodeAndTable(t *testing.T) {
	doc := parseSource(t, "c.md", "```go\nfmt.Println(\"hi\")\n```\n\n| 列一 | 列二 |\n| --- | --- |\n| 甲 | 乙 |")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("顶层节点数 = %d, 期望 2", len(nodes))
	}
	code := nodes[0]
	if code.Type != LabelCode || code.Attrs["md.lang"] != "go" {
		t.Errorf("代码块不符: %+v", code)
	}
	if !strings.Contains(code.Text, `fmt.Println("hi")`) {
		t.Errorf("代码内容缺失: %q", code.Text)
	}
	td := nodes[1].Table
	if td == nil || td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("表格规模不符: %+v", td)
	}
	if !td.Cells[0][0].Header || td.Cells[0][0].Text != "列一" {
		t.Errorf("表头不符: %+v", td.Cells[0])
	}
	if td.Cells[1][1].Text != "乙" {
		t.Errorf("单元格不符: %+v", td.Cells[1])
	}
}

func TestParseMarkdownImageAndLink(t *testing.T) {
	doc := parseSource(t, "d.md", "看[官网](https://owl.dev)与图片：\n\n![徽标](https://owl.dev/logo.png)")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("顶层节点数 = %d, 期望 2", len(nodes))
	}
	if nodes[0].Text != "看官网与图片：" {
		t.Errorf("链接文本提取不符: %q", nodes[0].Text)
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "https://owl.dev/logo.png" {
		t.Errorf("媒体登记不符: %+v", doc.Media)
	}
	// 图片挂在所在段落节点下。
	para := nodes[1]
	if para.Type != LabelText || para.Text != "" {
		t.Fatalf("图片段落不符: %+v", para)
	}
	if len(para.Children) != 1 {
		t.Fatalf("图片段落子节点数 = %d, 期望 1", len(para.Children))
	}
	pic := doc.Node(para.Children[0])
	if pic.Type != LabelPicture {
		t.Fatalf("图片节点类型 = %q, 期望 %q", pic.Type, LabelPicture)
	}
	if pic.Media.Index != 0 || pic.Media.Desc != "徽标" {
		t.Errorf("图片引用不符: %+v", pic.Media)
	}
}

func TestParseMarkdownBlockquoteLifted(t *testing.T) {
	doc := parseSource(t, "e.md", "> 引用的内容。")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 1 || nodes[0].Type != LabelText || nodes[0].Text != "引用的内容。" {
		t.Errorf("引用块应提升为正文: %+v", nodes)
	}
}

func TestParseMarkdownLinkAttrs(t *testing.T) {
	doc := parseSource(t, "links.md", "参考[文档](https://owl.dev/doc)与[仓库](https://github.com/3th1nk/owl)。")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 1 || nodes[0].Type != LabelText {
		t.Fatalf("段落不符: %+v", nodes)
	}
	links, _ := nodes[0].Attrs["md.links"].([]string)
	if len(links) != 2 || links[0] != "https://owl.dev/doc" || links[1] != "https://github.com/3th1nk/owl" {
		t.Errorf("md.links 不符: %v", nodes[0].Attrs["md.links"])
	}
	if nodes[0].Text != "参考文档与仓库。" {
		t.Errorf("链接文本提取不符: %q", nodes[0].Text)
	}
}
