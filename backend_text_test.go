package owl

import (
	"bytes"
	"testing"
)

// parseSource 构造输入并解析，测试共用的便捷入口。
func parseSource(t *testing.T, name, content string) *Document {
	t.Helper()
	return parseSourceBytes(t, name, []byte(content))
}

// parseSourceBytes 为字节流版本的测试入口。
func parseSourceBytes(t *testing.T, name string, content []byte) *Document {
	t.Helper()
	doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(content)))
	if err != nil {
		t.Fatalf("Parse(%q): %v", name, err)
	}
	return doc
}

// bodyNodes 返回根节点下的正文子节点。
func bodyNodes(t *testing.T, doc *Document) []*Node {
	t.Helper()
	root := doc.Node(doc.Root)
	if root == nil {
		t.Fatal("根节点不存在")
	}
	var nodes []*Node
	for _, id := range root.Children {
		n := doc.Node(id)
		if n != nil {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func TestParseTextParagraphs(t *testing.T) {
	doc := parseSource(t, "a.txt", "第一段内容。\n\n第二段内容。\n多行段落。\n\n第三段。")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 3 {
		t.Fatalf("段落数 = %d, 期望 3", len(nodes))
	}
	for i, want := range []string{"第一段内容。", "第二段内容。\n多行段落。", "第三段。"} {
		if nodes[i].Text != want {
			t.Errorf("段落 %d = %q, 期望 %q", i, nodes[i].Text, want)
		}
		if nodes[i].Type != LabelText {
			t.Errorf("段落 %d 类型 = %q, 期望 %q", i, nodes[i].Type, LabelText)
		}
	}
}

func TestParseTextHeadings(t *testing.T) {
	doc := parseSource(t, "b.txt", "第一章 总则\n\n1. 范围\n\n1.2 引用标准\n\n第一节 说明\n\n普通正文，无标题。")
	nodes := bodyNodes(t, doc)
	wantLevels := []int{1, 1, 2, 2, 0}
	if len(nodes) != len(wantLevels) {
		t.Fatalf("节点数 = %d, 期望 %d", len(nodes), len(wantLevels))
	}
	for i, n := range nodes {
		if wantLevels[i] == 0 {
			if n.Type != LabelText {
				t.Errorf("节点 %d 应为正文，得到 %q", i, n.Type)
			}
			continue
		}
		if n.Type != LabelSectionHeader {
			t.Errorf("节点 %d 应为标题，得到 %q", i, n.Type)
		}
		if n.Level != wantLevels[i] {
			t.Errorf("节点 %d 层级 = %d, 期望 %d", i, n.Level, wantLevels[i])
		}
	}
}

func TestParseTextProvenance(t *testing.T) {
	doc := parseSource(t, "c.txt", "第一行\n\n第三行")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("段落数 = %d, 期望 2", len(nodes))
	}
	if got := nodes[0].Prov[0].Locators[0].Value; got != "1" {
		t.Errorf("首段行号 = %q, 期望 \"1\"", got)
	}
	if got := nodes[1].Prov[0].Locators[0].Value; got != "3" {
		t.Errorf("次段行号 = %q, 期望 \"3\"", got)
	}
}
