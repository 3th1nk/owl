package owl

import (
	"strconv"
	"strings"
	"testing"
)

// Sequence of top-level body node types under the root.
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
	src := `<!DOCTYPE html><html><head><title>Test</title><style>x{}</style></head><body>
		<h1>Main Heading</h1>
		<h2>Section</h2>
		<p>Paragraph content.</p>
		<ul><li>Item one</li><li>Item two</li></ul>
		<ol><li>First</li></ol>
		<pre><code class="language-go">println("hi")</code></pre>
		<table>
			<tr><th>Col one</th><th>Col two</th></tr>
			<tr><td rowspan="2">Row span</td><td>A</td></tr>
			<tr><td>B</td></tr>
		</table>
		<div>Footer text</div>
	</body></html>`
	doc := parseSource(t, "page.html", src)

	if got := doc.Node(doc.Root).Attrs["html.mode"]; got != "readability" && got != "full" {
		t.Errorf("html.mode = %v", got)
	}

	// Content should convert completely in either mode.
	all := Markdown(doc)
	for _, want := range []string{
		"Main Heading", "Section", "Paragraph content.", "Item one", "Item two", "First",
		"println(\"hi\")", "Col one", "Row span", "A", "B", "Footer text",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("Markdown export missing %q\noutput:\n%s", want, all)
		}
	}
}

func TestParseHTMLTableSpans(t *testing.T) {
	// Mode is always full: short text falls below the threshold, so Readability falls back.
	src := `<html><body><table>
		<tr><th>A</th><th>B</th></tr>
		<tr><td rowspan="2">Merged</td><td>1</td></tr>
		<tr><td colspan="2">Wide</td></tr>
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
		t.Fatal("table node not found")
	}
	td := tableNode.Table
	// Logical grid criterion: the wide cell sits at column 1 spanning 2 columns
	// (1-2), the third column really exists; cells covered by a rowspan from above
	// are zero-value placeholders, and cell index equals column index.
	if td == nil || td.Rows != 3 || td.Cols != 3 {
		t.Fatalf("table size mismatch: %+v", td)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Error("first row should be header cells")
	}
	if td.Cells[1][0].RowSpan != 2 {
		t.Errorf("rowspan = %d, want 2", td.Cells[1][0].RowSpan)
	}
	if td.Cells[2][0].Text != "" {
		t.Errorf("cell covered by rowspan should be zero-value placeholder: %+v", td.Cells[2][0])
	}
	if td.Cells[2][1].ColSpan != 2 || td.Cells[2][1].Text != "Wide" {
		t.Errorf("colspan cell mismatch: %+v", td.Cells[2])
	}
}

func TestParseHTMLLinksAndImages(t *testing.T) {
	src := `<html><body>
		<p>See <a href="https://owl.dev/a">docs</a> and images<img src="/img/logo.png" alt="logo">.</p>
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
	if textNode == nil || !strings.Contains(textNode.Text, "See docs and images.") {
		t.Errorf("paragraph text mismatch: %+v", textNode)
	}
	if textNode != nil {
		links := textNode.Links
		if len(links) != 1 || links[0] != "https://owl.dev/a" {
			t.Errorf("links not recorded: %v", links)
		}
	}
	if picNode == nil {
		t.Fatal("picture node not found")
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "/img/logo.png" {
		t.Errorf("media registration mismatch: %+v", doc.Media)
	}
	if picNode.Media.Index != 0 || picNode.Media.Desc != "logo" {
		t.Errorf("picture ref mismatch: %+v", picNode.Media)
	}
}

// TestParseHTMLBareBlockImage: an img that is a direct child of a block
// container (no surrounding text block) is content in its own right and must
// not be dropped.
func TestParseHTMLBareBlockImage(t *testing.T) {
	src := `<html><body><p>Before</p><img src="/img/bare.png" alt="bare"><p>After</p></body></html>`
	doc := parseSource(t, "bare.html", src)

	var pics []*Node
	var texts []string
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelPicture:
			pics = append(pics, n)
		case LabelText:
			texts = append(texts, n.Text)
		}
		return true
	})
	if len(pics) != 1 {
		t.Fatalf("picture nodes = %d, want 1", len(pics))
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "/img/bare.png" {
		t.Errorf("media registration mismatch: %+v", doc.Media)
	}
	if pics[0].Media == nil || pics[0].Media.Index != 0 || pics[0].Media.Desc != "bare" {
		t.Errorf("picture ref mismatch: %+v", pics[0].Media)
	}
	if len(texts) != 2 || texts[0] != "Before" || texts[1] != "After" {
		t.Errorf("text nodes = %q", texts)
	}
}

func TestParseHTMLReadabilityArticlePage(t *testing.T) {
	// Typical article page: Readability extraction takes effect; nav and comments stay out of the body.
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
		t.Errorf("html.mode = %v, want readability", got)
	}
	out := Text(doc)
	if !strings.Contains(out, "正文第") {
		t.Errorf("body text missing:\n%s", out)
	}
	if strings.Contains(out, "沙发") || strings.Contains(out, "版权信息") {
		t.Errorf("page furniture not stripped:\n%s", out)
	}
	// Readability mode keeps original document tree DOM paths (html>body>article>p[1]),
	// matching full mode, rather than extracted subtree paths like div>div>...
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
		t.Errorf("readability provenance DOM path = %q, want %q", firstPPath, "html>body>article>p[1]")
	}
}

func TestParseHTMLFallbackToFull(t *testing.T) {
	// Zero-text page: all Readability fallback rounds yield nothing, so fall back to full-document conversion.
	src := `<html><body><div><img src="/a.png"></div>` +
		`<div class="hero"><img src="/b.png"></div></body></html>`
	doc := parseSource(t, "short.html", src)
	if got := doc.Node(doc.Root).Attrs["html.mode"]; got != "full" {
		t.Errorf("html.mode = %v, want full", got)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 2 {
		t.Errorf("picture nodes = %d, want 2", pics)
	}
}

func TestParseHTMLShortPageKeepsContent(t *testing.T) {
	// Short-text page: after Readability fallbacks, take the longest round (original JS
	// behavior); content must not be lost.
	src := `<html><body><nav>Nav</nav><p>A short paragraph.</p><p>Another one.</p></body></html>`
	doc := parseSource(t, "short2.html", src)
	out := Text(doc)
	if !strings.Contains(out, "A short paragraph.") || !strings.Contains(out, "Another one.") {
		t.Errorf("short page content missing:\n%s", out)
	}
}

func TestParseHTMLDomPathProvenance(t *testing.T) {
	src := `<html><body><div><p>Paragraph A.</p><p>Paragraph B.</p></div></body></html>`
	doc := parseSource(t, "path.html", src)
	var texts []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText {
			texts = append(texts, n)
		}
		return true
	})
	if len(texts) < 2 {
		t.Fatalf("text blocks = %d", len(texts))
	}
	for i, tn := range texts[:2] {
		prov := tn.Prov[0].Locators[0]
		if prov.Kind != LocatorDOM {
			t.Errorf("locator kind = %+v", prov)
		}
		wantOrdinal := "[" + strconv.Itoa(i+1) + "]"
		if !strings.Contains(prov.Value, ">p"+wantOrdinal) {
			t.Errorf("text block %d DOM path missing ordinal %s: %q", i, wantOrdinal, prov.Value)
		}
	}
	// The two paragraph paths must be distinguishable.
	if texts[0].Prov[0].Locators[0].Value == texts[1].Prov[0].Locators[0].Value {
		t.Error("sibling paragraphs should have distinct DOM paths")
	}
}

// TestParseHTMLOrderedList: an <ol> container carries both the HTML-specific
// and the canonical ordered flag, so the exporters keep the ordering (HTML
// export <ol>, content_list sub_type).
func TestParseHTMLOrderedList(t *testing.T) {
	src := `<html><body><ol><li>first</li><li>second</li></ol><ul><li>bullet</li></ul></body></html>`
	doc := parseSource(t, "lists.html", src)

	var lists []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			lists = append(lists, n)
		}
		return true
	})
	if len(lists) != 2 {
		t.Fatalf("list containers = %d, want 2", len(lists))
	}
	if v, _ := lists[0].Attrs["html.ordered"].(bool); !v {
		t.Errorf("ol html.ordered = %v", lists[0].Attrs["html.ordered"])
	}
	if v, _ := lists[0].Attrs["md.ordered"].(bool); !v {
		t.Errorf("ol md.ordered = %v", lists[0].Attrs["md.ordered"])
	}
	if v, _ := lists[1].Attrs["md.ordered"].(bool); v {
		t.Errorf("ul md.ordered = %v, want false", lists[1].Attrs["md.ordered"])
	}
	if out := HTML(doc); !strings.Contains(out, "<ol>") || strings.Count(out, "<ul>") != 1 {
		t.Errorf("HTML export lost list ordering: %s", out)
	}
	cl, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	if !strings.Contains(string(cl), `"sub_type": "decimal"`) {
		t.Errorf("content_list missing ordered sub_type: %s", cl)
	}
}
