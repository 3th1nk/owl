package html

import (
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

// parseHTMLDoc 解析 HTML 字符串为文档树。
func parseHTMLDoc(t *testing.T, src string) *xhtml.Node {
	t.Helper()
	n, err := xhtml.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	return n
}

// textOf 收集子树文本。
func textOf(n *xhtml.Node) string {
	return strings.Join(strings.Fields(TextContent(n)), " ")
}

// articlePage 构造一个典型网页：导航、侧栏、评论区加一段长正文。
func articlePage(paragraphs int) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><title>测试文章</title>` +
		`<style>body{color:red}</style></head><body>` +
		`<nav class="nav-menu"><a href="/a">首页</a><a href="/b">分类</a></nav>` +
		`<div class="sidebar" id="side"><ul><li>推荐一</li><li>推荐二</li></ul></div>`)
	b.WriteString(`<article class="article-content"><h1>文章标题在这里</h1>`)
	for i := 0; i < paragraphs; i++ {
		// 每段约 120 个中文字符，保证超过评分的 25 字符与 500 字符阈值。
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
		t.Fatal("应能抽取到正文")
	}
	text := textOf(content)

	for _, want := range []string{"段正文内容", "文章标题在这里"} {
		if !strings.Contains(text, want) {
			t.Errorf("正文缺少 %q", want)
		}
	}
	for _, junk := range []string{"推荐一", "沙发", "版权所有", "首页"} {
		if strings.Contains(text, junk) {
			t.Errorf("正文不应包含页面家具 %q", junk)
		}
	}
}

func TestExtractDoesNotModifyInput(t *testing.T) {
	root := parseHTMLDoc(t, articlePage(6))
	Extract(root)
	// 抽取在副本上进行，原树保持完好。
	if len(CollectByTag(root, "nav")) == 0 {
		t.Error("原树的 nav 元素不应被删除")
	}
}

func TestExtractGarbagePageFails(t *testing.T) {
	// 无正文的纯导航页：低于 500 字符阈值且各轮降级都无内容，应返回 nil
	// 由调用方回退全文档。
	src := `<!DOCTYPE html><html><body>` +
		`<nav><a href="/">首页</a><a href="/x">栏目</a></nav>` +
		`<p>登录</p></body></html>`
	root := parseHTMLDoc(t, src)
	if content := Extract(root); content != nil {
		text := textOf(content)
		if len([]rune(text)) >= charThreshold {
			t.Errorf("垃圾页不应抽出达到阈值的正文: %q", text)
		}
	}
}

func TestCommaCountMultilingual(t *testing.T) {
	root := parseHTMLDoc(t, `<html><body><p id="z">甲，乙，丙，丁</p></body></html>`)
	p := CollectByTag(root, "p")[0]
	if got := commaCount(p); got != 3 {
		t.Errorf("中文逗号计数 = %d, 期望 3", got)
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
		t.Errorf("链接密度应在 (0,1) 内, 得到 %v", d)
	}
}
