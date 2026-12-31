package html

import (
	"strings"
	"testing"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

// parseHTMLDoc parses an HTML string into a document tree.
func parseHTMLDoc(t *testing.T, src string) *xhtml.Node {
	t.Helper()
	n, err := xhtml.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	return n
}

// textOf collects subtree text.
func textOf(n *xhtml.Node) string {
	return strings.Join(strings.Fields(TextContent(n)), " ")
}

// articlePage builds a typical web page: nav, sidebar, comment area, and a long article body.
func articlePage(paragraphs int) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><title>测试文章</title>` +
		`<style>body{color:red}</style></head><body>` +
		`<nav class="nav-menu"><a href="/a">首页</a><a href="/b">分类</a></nav>` +
		`<div class="sidebar" id="side"><ul><li>推荐一</li><li>推荐二</li></ul></div>`)
	b.WriteString(`<article class="article-content"><h1>文章标题在这里</h1>`)
	for i := 0; i < paragraphs; i++ {
		// About 120 Chinese characters per paragraph, well above the 25- and 500-character scoring thresholds.
		b.WriteString(`<p>这是第` + string(rune('一'+i)) +
			`段正文内容，讲述了一个关于文档解析库的完整故事，包括设计的初衷、` +
			`实现的过程、遇到的问题以及最终的解决方案，内容充实而具体。</p>`)
	}
	b.WriteString(`</article>` +
		`<div class="comment-area"><p>沙发！</p><p>前排围观。</p></div>` +
		`<footer class="page-footer"><p>版权所有</p></footer>` +
		`</body></html>`)
	return b.String()
}

func TestExtractArticle(t *testing.T) {
	root := parseHTMLDoc(t, articlePage(6))
	content := Extract(root)
	if content == nil {
		t.Fatal("should extract article body")
	}
	text := textOf(content)

	for _, want := range []string{"段正文内容", "文章标题在这里"} {
		if !strings.Contains(text, want) {
			t.Errorf("article body missing %q", want)
		}
	}
	for _, junk := range []string{"推荐一", "沙发", "版权所有", "首页"} {
		if strings.Contains(text, junk) {
			t.Errorf("article body should not contain page chrome %q", junk)
		}
	}
}

func TestExtractDoesNotModifyInput(t *testing.T) {
	root := parseHTMLDoc(t, articlePage(6))
	Extract(root)
	// Extraction runs on a copy, leaving the original tree intact.
	if len(CollectByTag(root, "nav")) == 0 {
		t.Error("original tree nav element should not be removed")
	}
}

func TestExtractGarbagePageFails(t *testing.T) {
	// Pure navigation page with no article: below the 500-character threshold
	// and all fallback rounds are empty, so Extract returns nil for the caller
	// to fall back to full-document conversion.
	src := `<!DOCTYPE html><html><body>` +
		`<nav><a href="/">首页</a><a href="/x">栏目</a></nav>` +
		`<p>登录</p></body></html>`
	root := parseHTMLDoc(t, src)
	if content := Extract(root); content != nil {
		text := textOf(content)
		if len([]rune(text)) >= charThreshold {
			t.Errorf("garbage page should not extract body over threshold: %q", text)
		}
	}
}

func TestCommaCountMultilingual(t *testing.T) {
	root := parseHTMLDoc(t, `<html><body><p id="z">甲，乙，丙，丁</p></body></html>`)
	p := CollectByTag(root, "p")[0]
	if got := commaCount(p); got != 3 {
		t.Errorf("Chinese comma count = %d, want 3", got)
	}
}

func TestLinkDensity(t *testing.T) {
	e := &Extractor{flags: 0}
	root := parseHTMLDoc(t, `<html><body><div id="d">`+
		`<a href="/x">链接文字链接文字</a>普通文字内容`+
		`</div></body></html>`)
	div := CollectByTag(root, "div")[0]
	d := e.linkDensity(div)
	if d <= 0 || d >= 1 {
		t.Errorf("link density should be in (0,1), got %v", d)
	}
}

// TestInnerTextLenMatchesInnerText pins the allocation-free length helpers to
// the string-building innerText semantics, including whitespace edge cases
// (leading/trailing trim, multi-space collapse, tabs/newlines, non-ASCII
// whitespace that TrimSpace strips but \s does not touch).
func TestInnerTextLenMatchesInnerText(t *testing.T) {
	cases := []string{
		"<p>plain text</p>",
		"<p>  leading and trailing  </p>",
		"<p>a  b   c\td\ne</p>",
		"<p>a \u00a0 b</p>",
		"<p>a\n\u00a0\nb</p>",
		"<p> a  b <em>  c  </em> d </p>",
		"<p>\t\n  </p>",
		"<p>中文  空格　全角</p>",
		"<p>line1\t\vline2</p>",
	}
	for _, src := range cases {
		root := parseHTMLDoc(t, "<html><body>"+src+"</body></html>")
		p := CollectByTag(root, "p")[0]
		for _, norm := range []bool{false, true} {
			text := innerText(p, norm)
			b, r := innerTextLen(p, norm)
			if b != len(text) || r != utf8.RuneCountInString(text) {
				t.Errorf("innerTextLen(%q, normalize=%v) = (%d,%d), want (%d,%d) for %q",
					src, norm, b, r, len(text), utf8.RuneCountInString(text), text)
			}
		}
	}
}
