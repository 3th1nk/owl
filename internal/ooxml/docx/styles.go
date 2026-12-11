// Package docx 提供 DOCX（WordprocessingML）的最小读取器：样式（标题
// 级别与编号引用）、正文块（段落/表格）、文本收集与页眉页脚。移植语义
// 参照 craft-libs/craft-docx（MIT OR Apache-2.0），见 NOTICE；不含
// 修订、公式、SmartArt（编号格式还原、脚注尾注、批注等已交付，现状见
// 仓库 AGENTS.md 欠账记录）。
package docx

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Styles 为 styles.xml 中的标题判定与样式编号信息。
type Styles struct {
	outline map[string]int
	defs    map[string]styleDef
}

// styleDef 为一个段落样式的编号引用与继承链。
type styleDef struct {
	basedOn  string
	numID    int  // 样式 numPr 的编号定义 ID，-1 无
	ilvl     int  // 样式 numPr 的层级，缺省 0（与 numId 独立继承）
	hasNumPr bool // 样式自身是否带 numPr（其 ilvl 就近生效）
}

// ReadStyles 解析 styles.xml。部件定位优先走关系，主部件为默认路径时
// 回退 word/styles.xml。缺失或损坏返回空表（无标题与编号判定）。
func ReadStyles(p *ooxml.Package, mainPart string) *Styles {
	s := &Styles{outline: map[string]int{}, defs: map[string]styleDef{}}
	data, err := p.Part("word/styles.xml")
	if err == nil {
		s.parse(data)
		return s
	}
	rels := p.RelsOf(mainPart)
	if rel, ok := rels.First("styles"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			s.parse(data)
		}
	}
	return s
}

// parse 解析样式表。标题级别双路判定：
//  1. w:pPr/w:outlineLvl（0..=8 饱和）；
//  2. 内置段落样式名 "heading 1".."heading 9"（前 8 字符 ASCII 大小写
//     不敏感 + 单个数字，craft 语义），outlineLvl 已设时不覆盖。
//
// 另补 styleId 形如 "Heading1".."Heading9" 的兜底（第三方生成器常见，
// craft 未做）。
func (s *Styles) parse(data []byte) {
	root, _ := ooxml.ParseTree(data) // 截断的部分树同样可用
	for _, st := range root.ChildrenOf("style") {
		if st.Attr("type") != "paragraph" {
			continue
		}
		id := st.Attr("styleId")
		if id == "" {
			continue
		}
		def := styleDef{numID: -1}
		if b := st.Child("basedOn"); b != nil {
			def.basedOn = b.Attr("val")
		}
		builtin := st.Attr("customStyle") != "1"
		level := -1

		if ppr := st.Child("pPr"); ppr != nil {
			if lvl := ppr.Child("outlineLvl"); lvl != nil {
				if v, err := strconv.Atoi(lvl.Attr("val")); err == nil {
					if v > 9 {
						v = 9
					}
					level = v
				}
			}
			if numPr := ppr.Child("numPr"); numPr != nil {
				def.hasNumPr = true
				if e := numPr.Child("numId"); e != nil {
					if v, err := parseInt(e.Attr("val")); err == nil {
						def.numID = v
					}
				}
				if e := numPr.Child("ilvl"); e != nil {
					if v, err := parseInt(e.Attr("val")); err == nil && v >= 0 && v <= 8 {
						def.ilvl = v
					}
				}
			}
		}
		s.defs[id] = def
		if level < 0 && builtin {
			if nameEl := st.Child("name"); nameEl != nil {
				level = builtinHeadingLevel(nameEl.Attr("val"))
			}
		}
		if level < 0 {
			level = styleIDHeadingLevel(id)
		}
		if level >= 0 && level <= 8 {
			s.outline[id] = level
		}
	}
}

// OutlineLevel 返回样式的标题级别（0 基），非标题或未知样式返回 -1。
func (s *Styles) OutlineLevel(styleID string) int {
	if styleID == "" {
		return -1
	}
	if v, ok := s.outline[styleID]; ok {
		return v
	}
	return -1
}

// StyleNumbering 解析样式的编号引用：沿 basedOn 链，numId 与 ilvl 独立
// 继承、各自取链上最近声明（docling 同语义），ilvl 缺省 0。
// numId <= 0 表示无编号。链成环或超过 16 层时停止。
func (s *Styles) StyleNumbering(styleID string) (numID, ilvl int) {
	numID, ilvl = -1, 0
	seen := map[string]bool{}
	for id, depth := styleID, 0; id != "" && !seen[id] && depth < 16; depth++ {
		seen[id] = true
		def, ok := s.defs[id]
		if !ok {
			break
		}
		if def.hasNumPr {
			if def.numID > 0 {
				return def.numID, ilvl
			}
			if def.numID == 0 {
				return 0, 0 // 样式显式清除编号（numId=0）
			}
			ilvl = def.ilvl // 自身 numPr 只带 ilvl 时就近生效
		}
		id = def.basedOn
	}
	return -1, 0
}

// builtinHeadingLevel 对齐 craft 的内置样式名匹配：
// trim 后前 8 字符须为 "heading "（ASCII 大小写不敏感），
// 剩余部分恰为单个数字 1..=9，返回数字减一。
func builtinHeadingLevel(name string) int {
	name = strings.TrimSpace(name)
	if len(name) < 9 {
		return -1
	}
	if !strings.EqualFold(name[:8], "heading ") {
		return -1
	}
	rest := name[8:]
	if len(rest) != 1 || rest[0] < '1' || rest[0] > '9' {
		return -1
	}
	return int(rest[0] - '1')
}

// styleIDHeadingLevel 兜底：styleId 形如 "Heading1".."Heading9"
// （大小写不敏感）时返回对应级别。
func styleIDHeadingLevel(id string) int {
	if len(id) != 8 || !strings.EqualFold(id[:7], "heading") {
		return -1
	}
	d := id[7]
	if d < '1' || d > '9' {
		return -1
	}
	return int(d - '1')
}
