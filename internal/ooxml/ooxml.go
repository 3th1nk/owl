// Package ooxml 提供 OOXML 包（OPC，ECMA-376 Part 2）的最小读取层：
// zip 容器、部件命名规约、关系与 [Content_Types].xml 解析。
// 移植语义参照 craft-libs/craft-opc（MIT OR Apache-2.0），见 NOTICE。
package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

// Limits 为防资源耗尽的上限。
type Limits struct {
	MaxEntries int   // zip 条目数上限
	MaxPart    int64 // 单部件解压字节数上限
	MaxTotal   int64 // 全部已读部件的字节数上限
}

// DefaultLimits 返回默认上限（对齐 craft-xlsx 的量级、略保守）。
func DefaultLimits() Limits {
	return Limits{MaxEntries: 20_000, MaxPart: 256 << 20, MaxTotal: 512 << 20}
}

// Package 为打开的 OPC 包。部件名按 OPC 规约比较：`\` 视作 `/`、
// 去前导 `/`、ASCII 大小写不敏感。
type Package struct {
	files    map[string]*zip.File
	names    []string // 包内实际拼写，与 files 插入序一致
	rootRels Rels
	ct       *ContentTypes
	rels     map[string]Rels // 部件关系缓存，key 为规范化部件名
	read     int64
	limits   Limits
}

// Open 解析 OPC 包字节。条目数超限立即拒绝。
func Open(data []byte, limits Limits) (*Package, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("ooxml: open zip: %w", err)
	}
	if len(zr.File) > limits.MaxEntries {
		return nil, fmt.Errorf("ooxml: zip entry count %d exceeds cap %d", len(zr.File), limits.MaxEntries)
	}
	p := &Package{
		files:  make(map[string]*zip.File, len(zr.File)),
		rels:   map[string]Rels{},
		limits: limits,
	}
	for _, f := range zr.File {
		key := NormalizeName(f.Name)
		if _, dup := p.files[key]; dup {
			continue // 同名条目取第一个
		}
		p.files[key] = f
		p.names = append(p.names, f.Name)
	}

	// 根关系与内容类型：缺失按空处理，包仍可读。
	if root, err := p.Part(RelsPackagePath); err == nil {
		p.rootRels = parseRels(root, "", p.has)
	}
	if ct, err := p.Part("[Content_Types].xml"); err == nil {
		p.ct = parseContentTypes(ct)
	}
	return p, nil
}

// NormalizeName 把部件名归一为比较用键。
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "/"))
}

// has 判断包内是否存在部件（归一化比较）。
func (p *Package) has(name string) bool {
	_, ok := p.files[NormalizeName(name)]
	return ok
}

// Has 判断包内是否存在部件。
func (p *Package) Has(name string) bool { return p.has(name) }

// Names 返回包内部件的实际拼写列表。
func (p *Package) Names() []string { return p.names }

// Part 读取部件字节，受 MaxPart 与 MaxTotal 限制。
func (p *Package) Part(name string) ([]byte, error) {
	f, ok := p.files[NormalizeName(name)]
	if !ok {
		return nil, fmt.Errorf("ooxml: part not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("ooxml: open part %s: %w", name, err)
	}
	defer rc.Close()

	limit := p.limits.MaxPart
	if remain := p.limits.MaxTotal - p.read; remain < limit {
		limit = remain
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("ooxml: read part %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("ooxml: part exceeds size cap: %s", name)
	}
	p.read += int64(len(data))
	return data, nil
}

// RootRels 返回包根关系（_rels/.rels）。
func (p *Package) RootRels() Rels { return p.rootRels }

// RelsOf 返回部件的关系部分，结果按部件缓存。
func (p *Package) RelsOf(part string) Rels {
	key := NormalizeName(part)
	if rels, ok := p.rels[key]; ok {
		return rels
	}
	var rels Rels
	if data, err := p.Part(RelsPathFor(part)); err == nil {
		rels = parseRels(data, part, p.has)
	}
	p.rels[key] = rels
	return rels
}

// ByKind 返回关系列表中第一个指定 kind（类型 URI 尾段）的内部目标部件名。
func (p *Package) ByKind(rels Rels, kind string) (string, bool) {
	for _, r := range rels {
		if r.External || r.Kind() != kind {
			continue
		}
		return r.Target, true
	}
	return "", false
}

// XMLPart 读取部件并解析为 XML 根元素起始，供流式扫描器使用。
// 返回的 Decoder 已定位到第一个 StartElement。
func (p *Package) XMLPart(name string) ([]byte, error) {
	return p.Part(name)
}

// decodeXMLTokenize 供子包共用：把 XML 字节交给回调逐 token 处理。
// 出错即返回错误；调用方按需容忍截断。
func DecodeXMLTokenize(data []byte, each func(*xml.Decoder, xml.Token) error) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false // OOXML 生成器常见实体缺漏，宽容解析
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := each(dec, tok); err != nil {
			return err
		}
	}
}

// pathDir 返回部件名所在目录："xl/workbook.xml" → "xl"，无目录返回空。
func pathDir(part string) string {
	part = strings.TrimPrefix(part, "/")
	if i := strings.LastIndex(part, "/"); i >= 0 {
		return part[:i]
	}
	return ""
}

// PathBase 返回部件名的最后一段。
func PathBase(part string) string {
	if i := strings.LastIndex(part, "/"); i >= 0 {
		return part[i+1:]
	}
	return part
}

// PathJoin 以目录语义拼接路径段。
func PathJoin(dir, name string) string {
	if dir == "" {
		return name
	}
	return path.Join(dir, name)
}
