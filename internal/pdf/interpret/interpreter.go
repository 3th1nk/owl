// Package interpret 提供 PDF 内容流的文本算子解释器：图形状态栈、
// 文本矩阵与显示算子（Tj/TJ/'/"），输出字符事实
// （Unicode、页内坐标、字号）。格式语义按 ISO 32000 第 9 章，
// 容错参照 hayro-interpret（Apache-2.0，见 NOTICE）；图形绘制类
// 算子只消费操作数不产生输出；不执行 Type3 字形程序（CharProc），
// Type3 的推进量按 /Widths × FontMatrix[0] 换算。
package interpret

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Glyph 为字符事实。
type Glyph struct {
	Text    string  // 解码后的文本（一次显示算子的产物）
	X, Y    float64 // 该段文本起点的用户空间坐标（原点左下）
	X1      float64 // 该段终点 x（按宽度度量推进，原点左下）
	Size    float64 // 字号（Tf 值，未含缩放）
	FontRef string  // 字体资源名（如 /F1），供上游查字体
	// Logical 为 true 表示整段文本由单个码位的 ToUnicode dst 贡献
	// 多字符（连字字形 dst，规范规定逻辑序）——RTL 行反转时该段
	// 字符不再反转。
	Logical bool
	// FontName 为字体基础名（/BaseFont），供装配层粗体信号；可为空。
	FontName string
	// Rotated 为 true 表示文本矩阵含旋转分量（tm b≠0，如 arXiv 页缘
	// 竖排水印戳）；斜置（仅 c≠0 的剪切）不算。装配层据此排除标题候选。
	Rotated bool
	// SP 为产出该文本的内容流 /StructParents（页面或 Form XObject 的
	// 标记内容命名空间键）；MCID 为该文本所处的标注内容序号（最内层
	// 带 MCID 的 BDC 序列，ISO 32000 14.6.2）。未开启追踪或流未标记时
	// 两者为 -1——Tagged PDF 结构树经 (SP, MCID) 定位内容。
	SP   int
	MCID int
}

// FontProvider 返回资源名对应的字体（含宽度度量）。
type FontProvider func(resourceName string) *font.Font

// Seg 为用户空间的一条线段（矢量路径绘制的产物，供表格线框检测）。
type Seg struct {
	X0, Y0, X1, Y1 float64
}

// pathPoint 为路径构造期的用户空间点。
type pathPoint struct {
	x, y float64
}

// FontResolver 依据资源名返回字体（资源字典 → 字体字典 → font.Font）。
// 与 FontProvider 同构，保留别名以兼容既有调用点。
type FontResolver = FontProvider

// FormProvider 按资源名返回 Form XObject 的内容流、变换矩阵、局部
// 字体表、对象身份（id 参与环检测，须对同一对象稳定，如解析缓存里
// 的 *Stream 指针）与子级 provider（该 Form 自己的 /Resources/XObject，
// 嵌套 Do 用它解析；nil 表示无子级 XObject）。xoRef 为同一子级字典的
// 图像资源名→对象号解析（图像放置回调按它取流；nil 时保留外层）。
// ok 为 false 表示引用缺失（Do 跳过）。
type FormProvider func(name string) (content []byte, matrix [6]float64, fonts FontProvider, child FormProvider, xoRef func(name string) (syntax.Ref, bool), id any, ok bool)

// Interpreter 解释单页内容流（可多段拼接）。
type Interpreter struct {
	forms FormProvider // Form XObject 解析回调，nil 时 Do 跳过
	out   []Glyph
	paths []Seg

	ctx         context.Context // 时间预算（G4），SetContext 注入；nil 视为永不取消
	err         error           // 解析中断原因（ctx 取消），Run 检查后提前退出
	activeForms map[any]bool    // 活跃 Form 对象身份：环引用剪枝（深度限不限度广度）
	ctm         [6]float64      // 当前变换矩阵
	stack       [][6]float64
	tmSet       bool
	tm          [6]float64 // 文本矩阵
	tlm         [6]float64 // 行矩阵
	leading     float64
	tf          string // 当前字体资源名
	tfSize      float64
	tz          float64 // 水平缩放（百分数）
	tc          float64 // 字符间距（Tc）
	tw          float64 // 空格间距（Tw）
	fonts       FontProvider
	depth       int // Form 嵌套深度
	maxOut      int

	spResolver     func(id any) int                                   // 对象身份 → /StructParents；nil 为不追踪标记内容
	propsRes       func(id any, name string) *syntax.Dict             // /Properties 资源解析（DP 与带名 BDC）
	xoRef          func(name string) (syntax.Ref, bool)               // 当前流 XObject 资源名→对象号；nil 为不解析
	imagePlacement func(name string, bbox [4]float64, ref syntax.Ref) // 图像放置回调；nil 为不追踪
	curID          any                                                // 当前内容流的对象身份（页面字典或 Form 流）
	sp             int                                                // 当前流 /StructParents，-1 未标记
	mcid           int                                                // 当前生效 MCID（最内层带 MCID 的 BDC），-1 无
	mcidPrev       []int                                              // 标注内容嵌套栈：BDC 压旧值，EMC 弹出
	mcActual       []*mcActualText                                    // 标注内容 ActualText 栈：BDC 压入（各层），EMC 弹出

	path      []pathPoint // 当前路径的点（构造中）
	pathRect  *[4]float64 // re 构造的矩形（x y w h），非矩形路径为 nil
	hasStroke bool        // 本路径是否含直线段（区别于单点）
}

// mcActualText 为一层标注内容的替换文本（ISO 32000 14.11.2.2：
// /Span<</ActualText ...>> BDC 声明序列内容的替换文本，排版断词的
// 软连字符、连字展开等场景；文字与可见字形不必一一对应）。
type mcActualText struct {
	text string
	used bool // 首字形已承载替换文本
}

// maxOperands 单算子操作数缓冲上限：垃圾内容流只堆数字不出算子时
// 防分配爆炸（全量语料 poppler-90-0-fuzzed 实测）。
const maxOperands = 100_000

// maxDepth 限制 q/Q 嵌套与 Form XObject 递归。
const maxDepth = 64

// thinStroke 为填充矩形视作线段的最大厚度（pt），常见表线画法。
const thinStroke = 3.0

// SetForms 设置 Form XObject 解析回调（nil 时 Do 跳过）。
func (in *Interpreter) SetForms(fp FormProvider) { in.forms = fp }

// New 建解释器；初始 CTM 由页面继承（如旋转页的矩阵）传入。
// fonts 为 nil 时（页资源缺失）替换为恒返回 nil 的解析器——解码走
// Latin-1 回退，且调用 nil 函数值会 panic。
func New(initialCTM [6]float64, fonts FontProvider, maxGlyphs int) *Interpreter {
	if fonts == nil {
		fonts = func(string) *font.Font { return nil }
	}
	return &Interpreter{ctm: initialCTM, fonts: fonts, tz: 100, maxOut: maxGlyphs, activeForms: map[any]bool{}, sp: -1, mcid: -1}
}

// SetStructParents 启用标记内容追踪：对象身份（页面字典或 Form 流）→
// 该流 /StructParents 的回调。注入后 Glyph 携带 SP/MCID（Tagged PDF
// 结构树的内容定位键）；不注入则两者恒为 -1，零开销。
func (in *Interpreter) SetStructParents(fn func(id any) int) { in.spResolver = fn }

// SetProperties 注入 /Properties 资源解析（当前流对象身份 → 资源名 →
// 属性字典），供 DP 与带名 BDC 取 MCID。
func (in *Interpreter) SetProperties(fn func(id any, name string) *syntax.Dict) { in.propsRes = fn }

// SetIdentity 设定页面级内容流的对象身份并刷新 /StructParents；Form
// 进入时由 runForm 自动切换。
func (in *Interpreter) SetIdentity(id any) {
	in.curID = id
	if in.spResolver != nil {
		in.sp = in.spResolver(id)
	}
}

// SetImagePlacement 注册图像放置回调：Do 引用的 XObject 未被解析为
// Form（即图像/非 Form 对象）且能在当前流资源里解析出对象号时，以
// 资源名与单元方经 CTM 变换后的页面包围盒回调（Tagged PDF /Alt 经
// OBJR /Obj 关联图像后可按几何参与阅读排序；Media 提取按对象号取
// 流）。Form XObject 内的图像由 runForm 随子级 provider 换装后同样
// 回调——名字在 Form 自己的资源字典里，页面级字典解析不到。
func (in *Interpreter) SetImagePlacement(fn func(name string, bbox [4]float64, ref syntax.Ref)) {
	in.imagePlacement = fn
}

// SetXObjectRefs 设置页面级 XObject 资源名→对象号解析；Form 进入时
// 由 runForm 换装为其 /Resources/XObject 的解析。
func (in *Interpreter) SetXObjectRefs(fn func(name string) (syntax.Ref, bool)) { in.xoRef = fn }

// SetContext 注入时间预算：Run/Do 循环检查取消，提前退出并保留已
// 收集的 Glyph/Paths（页面降级，design.md G4）。
func (in *Interpreter) SetContext(ctx context.Context) { in.ctx = ctx }

// Err 返回解析中断原因（ctx 取消）；nil 为正常跑完。
func (in *Interpreter) Err() error { return in.err }

// Glyphs 返回字符事实。
func (in *Interpreter) Glyphs() []Glyph { return in.out }

// Paths 返回矢量路径的线段集合。
func (in *Interpreter) Paths() []Seg { return in.paths }

// transform 把路径坐标经 CTM 变换到用户空间。
func (in *Interpreter) transform(x, y float64) pathPoint {
	return pathPoint{
		x: in.ctm[0]*x + in.ctm[2]*y + in.ctm[4],
		y: in.ctm[1]*x + in.ctm[3]*y + in.ctm[5],
	}
}

// Run 解释一段内容流。ops 为操作数缓冲，随算子清空。
func (in *Interpreter) Run(content []byte, resolve func(syntax.Object) syntax.Object) {
	p := &contentParser{src: content}
	var operands []syntax.Object

	// endOp 处理一个算子。
	endOp := func(op string) {
		in.apply(op, operands, resolve)
		operands = operands[:0]
	}

	for {
		if in.ctx != nil && in.ctx.Err() != nil {
			in.err = in.ctx.Err()
			return
		}
		p.skipSpace()
		if p.pos >= len(p.src) {
			if len(operands) > 0 {
				operands = operands[:0]
			}
			return
		}
		c := p.src[p.pos]
		switch {
		case c == '/' || c == '(' || c == '[' || c == '<' || c == '+' || c == '-' ||
			c == '.' || (c >= '0' && c <= '9'):
			if v, ok := p.parseOperand(); ok {
				if len(operands) >= maxOperands {
					operands = operands[:0] // 只堆数字不出算子的垃圾流：丢弃重计
				}
				operands = append(operands, v)
			}
		default:
			kw := p.parseName()
			if kw != "" {
				endOp(kw)
			} else {
				p.pos++ // 孤立 `]` 等定界符：parseName 不消费，强制推进防零推进死循环
			}
		}
	}
}

// apply 执行单个算子。
func (in *Interpreter) apply(op string, operands []syntax.Object, resolve func(syntax.Object) syntax.Object) {
	nums := func(n int) []float64 {
		out := make([]float64, n)
		for i := 0; i < n && i < len(operands); i++ {
			out[i] = toNum(operands[i])
		}
		return out
	}
	strOf := func(v syntax.Object) []byte {
		if s, ok := v.(syntax.String); ok {
			return s
		}
		return nil
	}

	switch op {
	case "q": // 保存图形状态
		if len(in.stack) < maxDepth {
			in.stack = append(in.stack, in.ctm)
		}
	case "Q": // 恢复
		if len(in.stack) > 0 {
			in.ctm = in.stack[len(in.stack)-1]
			in.stack = in.stack[:len(in.stack)-1]
		}
	case "cm":
		if m := nums(6); len(m) == 6 {
			in.ctm = mul([6]float64(m), in.ctm)
		}
	case "BT":
		in.tmSet = false
		in.leading = 0
	case "Tf":
		if len(operands) >= 2 {
			if name, ok := operands[0].(syntax.Name); ok {
				in.tf = string(name)
			}
			in.tfSize = toNum(operands[1])
		}
	case "TL":
		if m := nums(1); len(m) == 1 {
			in.leading = m[0]
		}
	case "Tc":
		if m := nums(1); len(m) == 1 {
			in.tc = m[0]
		}
	case "Tw":
		if m := nums(1); len(m) == 1 {
			in.tw = m[0]
		}
	case "Tz":
		if m := nums(1); len(m) == 1 {
			in.tz = m[0]
		}
	case "Td":
		if m := nums(2); len(m) == 2 {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.newLine(m[0], m[1])
		}
	case "TD":
		if m := nums(2); len(m) == 2 {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.leading = -m[1]
			in.newLine(m[0], m[1])
		}
	case "Tm":
		if m := nums(6); len(m) == 6 {
			in.tm = [6]float64(m)
			in.tlm = in.tm
			in.tmSet = true
		}
	case "T*":
		if !in.tmSet {
			in.resetTextLine()
		}
		in.newLine(0, -in.leading)
	case "Tj", "'", `"`:
		if op == "'" {
			if !in.tmSet {
				in.resetTextLine()
			}
			in.newLine(0, -in.leading)
		} else if op == `"` {
			if len(operands) >= 3 {
				if !in.tmSet {
					in.resetTextLine()
				}
				in.newLine(0, -toNum(operands[2]))
			}
		}
		// 最后一个操作数为字符串（' 与 " 前的数值为行距与字距）。
		if s := strOf(lastOperand(operands, -1)); s != nil {
			in.showText(s)
		}
	case "TJ":
		if arr, ok := lastOperand(operands, -1).(syntax.Array); ok {
			for _, item := range arr {
				switch it := item.(type) {
				case syntax.String:
					in.showText(it)
				case syntax.Int:
					in.shiftText(float64(it))
				case syntax.Real:
					in.shiftText(float64(it))
				}
			}
		}
	case "m": // moveto：开启新子路径
		if m := nums(2); len(m) == 2 {
			in.endSubpath()
			pt := in.transform(m[0], m[1])
			in.path = append(in.path, pt)
			in.hasStroke = false
		}
	case "l": // lineto
		if m := nums(2); len(m) == 2 && len(in.path) > 0 {
			in.path = append(in.path, in.transform(m[0], m[1]))
			in.hasStroke = true
		}
	case "c", "v", "y": // 曲线：取终点连线近似（表格线不用曲线）
		if m := nums(6); len(m) == 6 && len(in.path) > 0 {
			in.path = append(in.path, in.transform(m[4], m[5]))
			in.hasStroke = true
		} else if m := nums(4); op == "v" || op == "y" {
			if len(in.path) > 0 {
				in.path = append(in.path, in.transform(m[2], m[3]))
				in.hasStroke = true
			}
		}
	case "h": // 闭合当前子路径
		if len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
	case "re": // 矩形：四角作为闭合路径
		if m := nums(4); len(m) == 4 {
			in.endSubpath()
			x, y, w, h := m[0], m[1], m[2], m[3]
			pts := []pathPoint{
				in.transform(x, y),
				in.transform(x+w, y),
				in.transform(x+w, y+h),
				in.transform(x, y+h),
			}
			in.path = append(in.path, pts...)
			in.path = append(in.path, pts[0])
			in.hasStroke = true
			in.pathRect = &[4]float64{x, y, w, h}
		}
	case "S", "s": // 描边（s 先闭合）
		if op == "s" && len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
		in.emitPath(true, false)
	case "f", "F", "f*": // 填充：细长矩形视作线段
		in.emitPath(false, true)
	case "B", "B*", "b", "b*": // 填充 + 描边
		if op == "b" && len(in.path) > 1 {
			in.path = append(in.path, in.path[0])
		}
		in.emitPath(true, true)
	case "n": // 无绘制：丢弃路径
		in.endSubpath()
	case "Do":
		if len(operands) >= 1 && in.forms != nil && in.depth < maxDepth {
			if name, ok := operands[0].(syntax.Name); ok {
				if in.ctx != nil && in.ctx.Err() != nil {
					in.err = in.ctx.Err()
					return
				}
				if !in.runForm(string(name)) && in.imagePlacement != nil {
					// 非 Form XObject（图像）：单元方经 CTM 变换为页面
					// 包围盒回调。bbox = [x0, y0, x1, y1]（用户空间）。
					// 名字须能在当前流资源里解析出对象号（页面级
					// SetXObjectRefs 或 Form 子级换装），否则跳过。
					a := in.transform(0, 0)
					b := in.transform(1, 1)
					c := in.transform(0, 1)
					d := in.transform(1, 0)
					minX := math.Min(math.Min(a.x, b.x), math.Min(c.x, d.x))
					maxX := math.Max(math.Max(a.x, b.x), math.Max(c.x, d.x))
					minY := math.Min(math.Min(a.y, b.y), math.Min(c.y, d.y))
					maxY := math.Max(math.Max(a.y, b.y), math.Max(c.y, d.y))
					if in.xoRef != nil {
						if ref, ok := in.xoRef(string(name)); ok {
							in.imagePlacement(string(name), [4]float64{minX, minY, maxX, maxY}, ref)
						}
					}
				}
			}
		}
	case "BMC":
		// 标注内容序列开始（无属性字典，ISO 32000 Table 320）：与 EMC 配对
		// 压栈，防止内层 /Artifact BMC ... EMC 提前弹出外层 BDC 的 MCID
		// 与 ActualText。
		in.mcidPrev = append(in.mcidPrev, in.mcid)
		in.mcActual = append(in.mcActual, nil)
	case "BDC", "DP":
		// 标注内容序列开始（ISO 32000 14.6.2）：属性字典或 /Properties
		// 资源名，MCID 在字典里。嵌套时最内层带 MCID 者生效——无 MCID
		// 的样式标签（如标题内 Span）不遮蔽外层内容项。
		in.mcidPrev = append(in.mcidPrev, in.mcid)
		var pd *syntax.Dict
		if len(operands) >= 2 {
			var props syntax.Object
			switch t := operands[1].(type) {
			case *syntax.Dict:
				props = t
			case syntax.Name:
				props = in.lookupProps(string(t))
			case syntax.String:
				props = in.lookupProps(string(t))
			}
			pd, _ = props.(*syntax.Dict)
		}
		if pd != nil {
			if v, ok := pd.Get("MCID").(syntax.Int); ok && int(v) >= 0 {
				in.mcid = int(v)
			}
		}
		if op == "BDC" {
			// /ActualText（14.11.2.2）：声明本序列内容的替换文本
			//（独立于 MCID 追踪，无 MCID 的 Span 也可声明；排版断词
			// 的软连字符场景，poppler 的 beginActualText 同语义）。
			var act *mcActualText
			if pd != nil {
				if s, ok := pd.Get("ActualText").(syntax.String); ok {
					if text := syntax.TextString(s); text != "" {
						act = &mcActualText{text: text}
					}
				}
			}
			in.mcActual = append(in.mcActual, act)
		}
	case "EMC":
		// 标注内容序列结束：恢复外层 MCID 与 ActualText。
		if len(in.mcidPrev) > 0 {
			in.mcid = in.mcidPrev[len(in.mcidPrev)-1]
			in.mcidPrev = in.mcidPrev[:len(in.mcidPrev)-1]
		}
		if len(in.mcActual) > 0 {
			in.mcActual = in.mcActual[:len(in.mcActual)-1]
		}
	case "BI":
		// 内联图像由 contentParser 的 parseOperand 之外处理：跳过到 EI。
	}
}

// lookupProps 经 /Properties 资源解析标注内容属性（当前流身份参与，
// 页面与 Form 各有自己的资源表）。
func (in *Interpreter) lookupProps(name string) syntax.Object {
	if in.propsRes == nil {
		return nil
	}
	return in.propsRes(in.curID, name)
}

// endSubpath 丢弃当前构造中的路径。
func (in *Interpreter) endSubpath() {
	in.path = in.path[:0]
	in.pathRect = nil
	in.hasStroke = false
}

// emitPath 输出当前路径的线段并清空。stroke 表示描边类算子（各边
// 输出），fillRect 表示填充算子对细长矩形放行。
func (in *Interpreter) emitPath(stroke, fillRect bool) {
	defer in.endSubpath()
	if len(in.path) < 2 {
		return
	}
	thinRect := false
	if !stroke && in.pathRect != nil {
		// 填充：仅细长矩形（表线画法）产生线段。
		if in.pathRect[2] <= thinStroke || in.pathRect[3] <= thinStroke {
			thinRect = true
		}
	}
	if !stroke && !thinRect {
		return
	}
	if len(in.paths) > 200_000 {
		return
	}
	for i := 1; i < len(in.path); i++ {
		a, b := in.path[i-1], in.path[i]
		in.paths = append(in.paths, Seg{X0: a.x, Y0: a.y, X1: b.x, Y1: b.y})
	}
}

// runForm 递归解释 Form XObject：内容流、/Matrix 前乘 CTM、局部
// 字体表覆盖。文本与路径输出汇入同一解释结果。同一 Form 对象嵌套
// 再入（环引用 A→B→A）直接剪枝——maxDepth 只限深度，环会在深度内
// 指数展开成事实挂死。判环按对象身份而非资源名：不同对象的同名
// Form 链是合法嵌套（Acrobat FillSign 的 Fm0 三层同名链，见
// issue19484_1），按名剪枝会误杀。进入 Form 期间 Do 的名字解析换用
// 其子级 provider（Form 自己的 /Resources/XObject，对齐 pdf.js 的
// 资源栈语义），退出恢复。
func (in *Interpreter) runForm(name string) bool {
	content, matrix, fonts, child, xoRef, id, ok := in.forms(name)
	if !ok || len(content) == 0 {
		return false
	}
	if in.activeForms[id] {
		return true
	}
	in.activeForms[id] = true
	defer delete(in.activeForms, id)
	savedForms, savedXO := in.forms, in.xoRef
	if child != nil {
		in.forms = child
		if xoRef != nil {
			in.xoRef = xoRef
		}
	}
	defer func() { in.forms, in.xoRef = savedForms, savedXO }()
	// 保存当前状态：CTM、文本矩阵、字体、标记内容状态。
	savedCTM, savedTM, savedTLM, savedTmSet := in.ctm, in.tm, in.tlm, in.tmSet
	savedTF, savedTFSize, savedFonts := in.tf, in.tfSize, in.fonts
	savedID, savedSP, savedMCID, savedPrev := in.curID, in.sp, in.mcid, in.mcidPrev

	in.ctm = mul(matrix, in.ctm)
	if fonts != nil {
		in.fonts = fonts
	}
	// Form 内容流有独立的标记内容命名空间：MCID 序列不跨流，栈清空、
	// SP 换装（对齐 poppler 每 Form 独立 Gfx 的语义）。
	in.mcidPrev = nil
	in.mcid = -1
	if in.spResolver != nil {
		in.curID = id
		in.sp = in.spResolver(id)
	}
	in.depth++
	in.Run(content, nil)
	in.depth--

	in.ctm, in.tm, in.tlm, in.tmSet = savedCTM, savedTM, savedTLM, savedTmSet
	in.tf, in.tfSize, in.fonts = savedTF, savedTFSize, savedFonts
	in.curID, in.sp, in.mcid, in.mcidPrev = savedID, savedSP, savedMCID, savedPrev
	return true
}

// resetTextLine 在无 BT 后 Tm 的容错场景初始化文本矩阵。
func (in *Interpreter) resetTextLine() {
	in.tm = [6]float64{1, 0, 0, 1, 0, 0}
	in.tlm = in.tm
	in.tmSet = true
}

// newLine 以行矩阵平移 (tx, ty)。
func (in *Interpreter) newLine(tx, ty float64) {
	in.tlm = mul([6]float64{1, 0, 0, 1, tx, ty}, in.tlm)
	in.tm = in.tlm
}

// showText 输出一次显示算子的字符事实，并按宽度度量精确推进文本
// 矩阵（ISO 32000 9.4.4：tx = (w/1000 × Tfs + Tc + Tw×isSpace) × Th）。
func (in *Interpreter) showText(data []byte) {
	if len(in.out) >= in.maxOut {
		in.advanceText(data)
		return
	}
	startX, startY := in.textOrigin()
	startTm := in.tm

	text := ""
	logical := false
	fontName := ""
	if f := in.fonts(in.tf); f != nil {
		text, logical = f.DecodeEx(data)
		fontName = f.Name
	} else {
		text = strings.Map(func(r rune) rune {
			if r < 0x20 {
				return -1
			}
			return r
		}, string(data))
	}
	// 纯空白段（空格字形独立成 TJ 段是排版常态，即词间分隔）照常
	// 产出字形：丢弃会让词粘连（arial_unicode_en_cidfont 的 <0001>
	// 空格段），poppler 亦保留。仅空解码结果跳过。
	if text == "" {
		in.advanceText(data)
		return
	}

	endTm := mul(translate(in.advanceText(data), 0), startTm)
	endX := in.ctm[0]*endTm[4] + in.ctm[2]*endTm[5] + in.ctm[4]

	size := in.currentSize()
	// 标注内容 /ActualText（ISO 32000-1 §14.9.4 / §14.11.2.2）：外层声明
	// 替换其整个子树（含嵌套 BDC），由首个产出字形承载、其余清空（几何推进
	// 保留，对齐 poppler ActualText 嵌套计数语义与结构树 /ActualText 约定）。
	for i := 0; i < len(in.mcActual); i++ {
		if act := in.mcActual[i]; act != nil {
			if act.used {
				text = ""
			} else {
				text = act.text
				logical = true
				act.used = true
			}
			break
		}
	}
	in.out = append(in.out, Glyph{Text: text, X: startX, Y: startY, X1: endX, Size: size, FontRef: in.tf, Logical: logical, FontName: fontName, Rotated: startTm[1] != 0, SP: in.sp, MCID: in.mcid})
}

// advanceText 按宽度度量推进文本矩阵，返回本次前进的用户空间水平量。
func (in *Interpreter) advanceText(data []byte) float64 {
	f := in.fonts(in.tf)
	th := in.tz / 100
	var total float64
	ws := 1.0 / 1000
	if f != nil {
		ws = f.AdvanceScale()
	}
	if f != nil && f.Kind == font.KindType0 {
		for i := 0; i+1 < len(data); i += 2 {
			cid := int(data[i])<<8 | int(data[i+1])
			w := f.GlyphWidth(cid)
			total += w*ws*in.tfSize + in.tc
		}
	} else {
		for _, c := range data {
			w := 500.0
			if f != nil {
				w = f.GlyphWidth(int(c))
			}
			total += w*ws*in.tfSize + in.tc
			if c == 32 {
				total += in.tw
			}
		}
	}
	total *= th
	in.tm = mul([6]float64{1, 0, 0, 1, total, 0}, in.tm)
	return total
}

// textOrigin 返回当前文本矩阵经 CTM 变换后的用户空间起点。
func (in *Interpreter) textOrigin() (float64, float64) {
	return in.ctm[0]*in.tm[4] + in.ctm[2]*in.tm[5] + in.ctm[4],
		in.ctm[1]*in.tm[4] + in.ctm[3]*in.tm[5] + in.ctm[5]
}

// currentSize 返回经 CTM 缩放的当前字号。
func (in *Interpreter) currentSize() float64 {
	size := in.tfSize * math.Hypot(in.ctm[0]*in.tm[0]+in.ctm[1]*in.tm[1],
		in.ctm[2]*in.tm[0]+in.ctm[3]*in.tm[1])
	if size == 0 {
		size = in.tfSize
	}
	return size
}

// shiftText 沿文本行方向平移文本矩阵（TJ 数值项：-v/1000 × Tfs × Th）。
func (in *Interpreter) shiftText(v float64) {
	tx := -v / 1000 * in.tfSize * (in.tz / 100)
	in.tm = mul([6]float64{1, 0, 0, 1, tx, 0}, in.tm)
}

// translate 构造平移矩阵。
func translate(tx, ty float64) [6]float64 {
	return [6]float64{1, 0, 0, 1, tx, ty}
}

// mul 计算 a × b 矩阵乘积（PDF 行向量约定）。
func mul(a, b [6]float64) [6]float64 {
	return [6]float64{
		a[0]*b[0] + a[1]*b[2],
		a[0]*b[1] + a[1]*b[3],
		a[2]*b[0] + a[3]*b[2],
		a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4],
		a[4]*b[1] + a[5]*b[3] + b[5],
	}
}

// toNum 宽容取数值。
func toNum(v syntax.Object) float64 {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t)
	case syntax.Real:
		return float64(t)
	}
	return 0
}

// lastOperand 取倒数第 i 个操作数（i=-1 为最后一个），越界返回 nil。
func lastOperand(l []syntax.Object, i int) syntax.Object {
	idx := len(l) + i
	if idx < 0 || idx >= len(l) {
		return nil
	}
	return l[idx]
}

// contentParser 为内容流词法：操作数与算子名。
type contentParser struct {
	src []byte
	pos int
}

func (p *contentParser) skipSpace() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == 0 || c == 0xC {
			p.pos++
			continue
		}
		return
	}
}

// parseOperand 解析一个操作数（名字/字符串/数组/数值）。
// 数组内允许嵌套；内联图像（BI...EI）不做支持，遇 BI 跳过到 EI。
func (p *contentParser) parseOperand() (syntax.Object, bool) {
	c := p.src[p.pos]
	switch c {
	case '/':
		p.pos++
		start := p.pos
		for p.pos < len(p.src) && isRegularContent(p.src[p.pos]) {
			p.pos++
		}
		return syntax.Name(p.src[start:p.pos]), true
	case '(':
		// 字面串：处理转义（\ddd 八进制、\n\r\t\b\f、\( \) \\、行
		// 续接）——隐形文本（Tr 3）+ 自定义码表字体的 TJ 串依赖八进
		// 制转义，不解码会整段输出字面转义文本（issue7101）。
		depth := 1 // 起始 '(' 已消费
		var buf []byte
		p.pos++ // 跳过起始 '('
		for p.pos < len(p.src) {
			ch := p.src[p.pos]
			if ch == '\\' {
				p.pos++
				if p.pos >= len(p.src) {
					return nil, false
				}
				e := p.src[p.pos]
				switch e {
				case 'n':
					buf = append(buf, '\n')
				case 'r':
					buf = append(buf, '\r')
				case 't':
					buf = append(buf, '\t')
				case 'b':
					buf = append(buf, 8)
				case 'f':
					buf = append(buf, 0xC)
				case '(', ')', '\\':
					buf = append(buf, e)
				case '\r': // 行续接
					if p.pos+1 < len(p.src) && p.src[p.pos+1] == '\n' {
						p.pos++
					}
				case '\n':
					// 行续接
				default:
					if e >= '0' && e <= '7' {
						v := int(e - '0')
						n := 1
						for n < 3 && p.pos+1 < len(p.src) && p.src[p.pos+1] >= '0' && p.src[p.pos+1] <= '7' {
							p.pos++
							v = v*8 + int(p.src[p.pos]-'0')
							n++
						}
						buf = append(buf, byte(v&0xFF))
					} else {
						buf = append(buf, e)
					}
				}
				p.pos++
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					p.pos++
					return syntax.String(buf), true
				}
			}
			buf = append(buf, ch)
			p.pos++
		}
		return nil, false
	case '[':
		p.pos++
		arr := syntax.Array{}
		for {
			p.skipSpace()
			if p.pos >= len(p.src) {
				return arr, true
			}
			if p.src[p.pos] == ']' {
				p.pos++
				return arr, true
			}
			if v, ok := p.parseOperand(); ok {
				arr = append(arr, v)
			}
		}
	case '<':
		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '<' {
			// 内联字典（BDC/DP 的属性字典等）：成对解析键值，MCID
			// 就在这里。键为名字，值为任意操作数；坏流（键无值、
			// 未闭合）按已有内容收口，所有分支保证推进。
			p.pos += 2
			dict := syntax.NewDict()
			for {
				p.skipSpace()
				if p.pos >= len(p.src) {
					return dict, true
				}
				if p.src[p.pos] == '>' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
					p.pos += 2
					return dict, true
				}
				key, ok := p.parseOperand()
				if !ok {
					continue
				}
				name, isName := key.(syntax.Name)
				p.skipSpace()
				if p.pos >= len(p.src) {
					return dict, true
				}
				if p.src[p.pos] == '>' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
					p.pos += 2
					return dict, true
				}
				val, ok := p.parseOperand()
				if !ok {
					continue
				}
				if isName && val != nil {
					dict.Set(string(name), val)
				}
			}
		}
		// 十六进制字符串。
		p.pos++
		start := p.pos
		for p.pos < len(p.src) && p.src[p.pos] != '>' {
			p.pos++
		}
		out := hexToBytes(string(p.src[start:p.pos]))
		p.pos++
		return syntax.String(out), true
	default:
		start := p.pos
		for p.pos < len(p.src) {
			ch := p.src[p.pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '/' ||
				ch == '(' || ch == '[' || ch == '<' || ch == ']' || ch == '>' {
				break
			}
			p.pos++
		}
		if p.pos == start { // 首字符即定界符（如数组内的孤立 `)`）：空 token，强制推进防零推进
			p.pos++
			return nil, false
		}
		token := string(p.src[start:p.pos])
		if f, err := strconv.ParseFloat(token, 64); err == nil {
			if f == math.Trunc(f) && !strings.ContainsAny(token, ".eE") {
				return syntax.Int(int64(f)), true
			}
			return syntax.Real(f), true
		}
		// 非数值词元（算子误入操作数位）按名字处理，交由 apply 忽略。
		return syntax.Name(token), true
	}
}

// parseName 消费一个算子名（常规字符序列）。
func (p *contentParser) parseName() string {
	start := p.pos
	for p.pos < len(p.src) && isRegularContent(p.src[p.pos]) {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

// isRegularContent 判断内容流词法的常规字符（排除算子分界空白与括号；
// '>' 为规范分界符——字典内 /Name>> 相邻时名字必须在 > 处收口，否则
// 整段流被吞进一个名字）。
func isRegularContent(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', 0, 0xC, '/', '(', '[', '<', ']', '>':
		return false
	}
	return true
}

// hexToBytes 解码十六进制（尾半字节补 0）。
func hexToBytes(s string) []byte {
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n\f", r) {
			return -1
		}
		return r
	}, s)
	if len(clean)%2 == 1 {
		clean += "0"
	}
	out := make([]byte, len(clean)/2)
	for i := 0; i < len(out); i++ {
		hi := hexDigit(clean[i*2])
		lo := hexDigit(clean[i*2+1])
		if hi < 0 || lo < 0 {
			return nil
		}
		out[i] = byte(hi<<4 | lo)
	}
	return out
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
