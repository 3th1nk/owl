package owl

import (
	"strconv"
	"strings"
	"testing"
)

// 根节点下的第一层正文节点类型序列。
func topTypes(t *testing.T, doc *Document) []Label {
	t.Helper()
	root := doc.Node(doc.Root)
	var types []Label
	for _, id := range root.Children {
		n := doc.Node(id)
		if n != nil {
			types = append(types, n.Type)
		}
	}
	return types
}

func TestParseHTMLFullDocument(t *testing.T) {
	src := `<!DOCTYPE html><html><head><title>测试</title><style>x{}</style></head><body>
		<h1>主标题</h1>
		<h2>小节</h2>
		<p>段落内容。</p>
		<ul><li>项一</li><li>项二</li></ul>
		<ol><li>第一</li></ol>
		<pre><code class="language-go">println("hi")</code></pre>
		<table>
			<tr><th>列一</th><th>列二</th></tr>
			<tr><td rowspan="2">跨行</td><td>甲</td></tr>
			<tr><td>乙</td></tr>
		</table>
		<div>尾部文字</div>
	</body></html>`
	doc := parseSource(t, "page.html", src)

	if got := doc.Node(doc.Root).Attrs["html.mode"]; got != "readability" && got != "full" {
		t.Errorf("html.mode = %v", got)
	}

	// 无论走哪种模式，文档内容都应完整转换。
	all := Markdown(doc)
	for _, want := range []string{
		"主标题", "小节", "段落内容。", "项一", "项二", "第一",
		"println(\"hi\")", "列一", "跨行", "甲", "乙", "尾部文字",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("Markdown 导出缺少 %q\n输出:\n%s", want, all)
		}
	}
}

func TestParseHTMLTableSpans(t *testing.T) {
	// 模式固定走 full：短文本不足阈值时 Readability 失败回退。
	src := `<html><body><table>
		<tr><th>A</th><th>B</th></tr>
		<tr><td rowspan="2">合并</td><td>1</td></tr>
		<tr><td colspan="2">宽格</td></tr>
	</table></body></html>`
	doc := parseSource(t, "t.html", src)

	var tableNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tableNode = n
			return false
		}
		return true
	})
	if tableNode == nil {
		t.Fatal("未找到表格节点")
	}
	td := tableNode.Table
	// 逻辑网格口径：宽格落在列 1 跨 2 列（列 1-2），第三列真实存在；
	// 被上方 rowspan 覆盖的格以零值占位，格下标即列下标。
	if td == nil || td.Rows != 3 || td.Cols != 3 {
		t.Fatalf("表格规模不符: %+v", td)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Error("首行应为表头")
	}
	if td.Cells[1][0].RowSpan != 2 {
		t.Errorf("rowspan = %d, 期望 2", td.Cells[1][0].RowSpan)
	}
	if td.Cells[2][0].Text != "" {
		t.Errorf("被 rowspan 覆盖的格应为零值占位: %+v", td.Cells[2][0])
	}
	if td.Cells[2][1].ColSpan != 2 || td.Cells[2][1].Text != "宽格" {
		t.Errorf("colspan 单元格不符: %+v", td.Cells[2])
	}
}

func TestParseHTMLLinksAndImages(t *testing.T) {
	src := `<html><body>
		<p>看<a href="https://owl.dev/a">文档</a>与<img src="/img/logo.png" alt="徽标">。</p>
	</body></html>`
	doc := parseSource(t, "links.html", src)

	var textNode, picNode *Node
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelText:
			if textNode == nil {
				textNode = n
			}
		case LabelPicture:
			picNode = n
			return false
		}
		return true
	})
	if textNode == nil || !strings.Contains(textNode.Text, "看文档与。") {
		t.Errorf("段落文本不符: %+v", textNode)
	}
	if textNode != nil {
		links, _ := textNode.Attrs["html.links"].([]string)
		if len(links) != 1 || links[0] != "https://owl.dev/a" {
			t.Errorf("链接未记录: %v", textNode.Attrs["html.links"])
		}
	}
	if picNode == nil {
		t.Fatal("未找到图片节点")
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "/img/logo.png" {
		t.Errorf("媒体登记不符: %+v", doc.Media)
	}
	if picNode.Media.Index != 0 || picNode.Media.Desc != "徽标" {
		t.Errorf("图片引用不符: %+v", picNode.Media)
	}
}

func TestParseHTMLReadabilityArticlePage(t *testing.T) {
	// 典型文章页：Readability 抽取生效，导航与评论不进入正文。
	var body strings.Builder
	body.WriteString(`<!DOCTYPE html><html><body>` +
		`<nav class="nav-menu"><a href="/">首页</a></nav>` +
		`<div class="sidebar"><p>相关推荐相关推荐相关推荐</p></div>` +
		`<article class="article-content"><h1>文章标题</h1>`)
	for i := 0; i < 8; i++ {
		body.WriteString(`<p>这是正文第` + string(rune('一'+i)) +
			`段，讲述了一个关于纯 Go 文档解析库的完整故事，从设计初衷到实现细节，` +
			`再到测试与发布，内容充实具体，远超导航链接的字符数量。</p>`)
	}
	body.WriteString(`</article>` +
		`<div class="comments"><p>沙发！</p></div>` +
		`<footer><p>版权信息</p></footer></body></html>`)
	doc := parseSource(t, "article.html", body.String())

	if got := doc.Node(doc.Root).Attrs["html.mode"]; got != "readability" {
		t.Errorf("html.mode = %v, 期望 readability", got)
	}
	out := Text(doc)
	if !strings.Contains(out, "正文第") {
		t.Errorf("正文缺失:\n%s", out)
	}
	if strings.Contains(out, "沙发") || strings.Contains(out, "版权信息") {
		t.Errorf("页面家具未被剥离:\n%s", out)
	}
	// Readability 模式保留原文档树 DOM 路径（html>body>article>p[1]），
	// 与 full 模式口径统一，而非抽取子树内的 div>div>… 路径。
	var firstPPath string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText && strings.HasPrefix(n.Text, "这是正文第一段") &&
			len(n.Prov) > 0 && len(n.Prov[0].Locators) > 0 {
			firstPPath = n.Prov[0].Locators[0].Value
			return false
		}
		return true
	})
	if firstPPath != "html>body>article>p[1]" {
		t.Errorf("readability 溯源 DOM 路径 = %q, 期望 %q", firstPPath, "html>body>article>p[1]")
	}
}

func TestParseHTMLFallbackToFull(t *testing.T) {
	// 零文本页面：Readability 各轮降级均无内容，回退全文档转换。
	src := `<html><body><div><img src="/a.png"></div>` +
		`<div class="hero"><img src="/b.png"></div></body></html>`
	doc := parseSource(t, "short.html", src)
	if got := doc.Node(doc.Root).Attrs["html.mode"]; got != "full" {
		t.Errorf("html.mode = %v, 期望 full", got)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 2 {
		t.Errorf("图片节点数 = %d, 期望 2", pics)
	}
}

func TestParseHTMLShortPageKeepsContent(t *testing.T) {
	// 短文本页面：Readability 降级后取最长一轮（JS 原版行为），
	// 内容不应丢失。
	src := `<html><body><nav>导航</nav><p>一小段内容。</p><p>另一小段。</p></body></html>`
	doc := parseSource(t, "short2.html", src)
	out := Text(doc)
	if !strings.Contains(out, "一小段内容。") || !strings.Contains(out, "另一小段。") {
		t.Errorf("短页内容缺失:\n%s", out)
	}
}

func TestParseHTMLDomPathProvenance(t *testing.T) {
	src := `<html><body><div><p>段落甲。</p><p>段落乙。</p></div></body></html>`
	doc := parseSource(t, "path.html", src)
	var texts []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText {
			texts = append(texts, n)
		}
		return true
	})
	if len(texts) < 2 {
		t.Fatalf("文本块数 = %d", len(texts))
	}
	for i, tn := range texts[:2] {
		prov := tn.Prov[0].Locators[0]
		if prov.Kind != LocatorDOM {
			t.Errorf("定位类型不符: %+v", prov)
		}
		wantOrdinal := "[" + strconv.Itoa(i+1) + "]"
		if !strings.Contains(prov.Value, ">p"+wantOrdinal) {
			t.Errorf("文本块 %d 的 DOM 路径缺少序号 %s: %q", i, wantOrdinal, prov.Value)
		}
	}
	// 两个段落路径应可区分。
	if texts[0].Prov[0].Locators[0].Value == texts[1].Prov[0].Locators[0].Value {
		t.Error("同级同类段落应有不同的 DOM 路径")
	}
}
