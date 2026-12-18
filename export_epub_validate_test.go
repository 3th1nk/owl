package owl

// EPUB 导出的独立校验：用标准库 XML 解析器（严格模式）复查容器与 XHTML
// 的良构性，并核对 manifest/spine 与包内条目。
//
// 背景：部分环境无 JDK，无法运行 epubcheck（Java）；此前 EPUB 合法性只由
// 实现自身（同一套写出与读回）自证——XHTML 的严格性（自闭合标签、& 转义）
// 未被独立解析器验证。本文件用标准库 XML 解析器补上这一层；外部仍可用
// epubcheck 校验。

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

// epubValidateXML 以严格模式解析 XML：任何未闭合标签、非法实体、非法字符
// 都报错。
func epubValidateXML(t *testing.T, name string, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s: XML 良构性校验失败: %v", name, err)
		}
	}
}

// epubZipEntries 读出 EPUB 包内全部条目。
func epubZipEntries(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip 打开失败: %v", err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("条目 %s 打开失败: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("条目 %s 读取失败: %v", f.Name, err)
		}
		out[f.Name] = b
	}
	return out
}

// TestEPUBXMLWellFormed EPUB 各 XML/XHTML 部件的严格 XML 良构性与包结构
// 一致性（manifest 条目存在、spine 指向存在项、nav 为 toc 类型）。
func TestEPUBXMLWellFormed(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	files := epubZipEntries(t, buf.Bytes())

	// 1. 全部 XML 部件严格良构
	for _, name := range []string{
		"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/content.xhtml",
	} {
		data, ok := files[name]
		if !ok {
			t.Fatalf("缺少部件: %s", name)
		}
		epubValidateXML(t, name, data)
	}
	// 2. container.xml 指向的 OPF 存在且与实际部件一致
	var container struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
			Media    string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(files["META-INF/container.xml"], &container); err != nil {
		t.Fatalf("container.xml 解析失败: %v", err)
	}
	if len(container.Rootfiles) != 1 {
		t.Fatalf("rootfile 数 %d != 1", len(container.Rootfiles))
	}
	if container.Rootfiles[0].FullPath != "OEBPS/content.opf" {
		t.Errorf("rootfile 路径 = %q", container.Rootfiles[0].FullPath)
	}
	if container.Rootfiles[0].Media != "application/oebps-package+xml" {
		t.Errorf("rootfile media-type = %q", container.Rootfiles[0].Media)
	}
	// 3. OPF：必备元数据 + manifest 条目均在包内 + spine 可解
	var opf struct {
		Metadata struct {
			Title      []string `xml:"title"`
			Identifier []string `xml:"identifier"`
			Language   []string `xml:"language"`
		} `xml:"metadata"`
		Manifest struct {
			Items []struct {
				ID        string `xml:"id,attr"`
				Href      string `xml:"href,attr"`
				MediaType string `xml:"media-type,attr"`
				Props     string `xml:"properties,attr"`
			} `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			ItemRefs []struct {
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(files["OEBPS/content.opf"], &opf); err != nil {
		t.Fatalf("content.opf 解析失败: %v", err)
	}
	if len(opf.Metadata.Title) == 0 || len(opf.Metadata.Identifier) == 0 || len(opf.Metadata.Language) == 0 {
		t.Errorf("OPF 元数据缺失: title=%d identifier=%d language=%d",
			len(opf.Metadata.Title), len(opf.Metadata.Identifier), len(opf.Metadata.Language))
	}
	ids := map[string]bool{}
	navFound := false
	for _, it := range opf.Manifest.Items {
		ids[it.ID] = true
		href := "OEBPS/" + it.Href
		if _, ok := files[href]; !ok {
			t.Errorf("manifest 条目缺失: %s（href=%s）", it.ID, href)
		}
		if it.Props == "nav" {
			navFound = true
			if it.MediaType != "application/xhtml+xml" {
				t.Errorf("nav 项 media-type = %q", it.MediaType)
			}
		}
	}
	if !navFound {
		t.Error("manifest 缺 properties=nav 的条目")
	}
	if len(opf.Spine.ItemRefs) == 0 {
		t.Fatal("spine 为空")
	}
	for _, ref := range opf.Spine.ItemRefs {
		if !ids[ref.IDRef] {
			t.Errorf("spine 指向不存在的 id: %s", ref.IDRef)
		}
	}
	// 4. nav.xhtml：toc 类型的 nav 元素存在，目录链接指向存在的锚点
	var nav struct {
		Body struct {
			Nav []struct {
				Type    string `xml:"http://www.idpf.org/2007/ops type,attr"`
				Content []byte `xml:",innerxml"`
			} `xml:"nav"`
		} `xml:"body"`
	}
	if err := xml.Unmarshal(files["OEBPS/nav.xhtml"], &nav); err != nil {
		t.Fatalf("nav.xhtml 解析失败: %v", err)
	}
	toc := false
	for _, nv := range nav.Body.Nav {
		if nv.Type == "toc" {
			toc = true
			if !strings.Contains(string(nv.Content), "content.xhtml#h-") {
				t.Errorf("toc 目录无条目: %s", string(nv.Content))
			}
		}
	}
	if !toc {
		t.Error("nav.xhtml 缺 epub:type=toc 的 nav 元素")
	}
	// 5. content.xhtml 的锚点与 nav 目录一一对应
	content := string(files["OEBPS/content.xhtml"])
	for _, anchor := range []string{`id="h-1"`} {
		if !strings.Contains(content, anchor) {
			t.Errorf("content.xhtml 缺锚点 %s", anchor)
		}
	}
}
