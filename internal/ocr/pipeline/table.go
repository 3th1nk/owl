package pipeline

import (
	"fmt"
	"math"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// 表格结构识别（SLANet-plus）。模型分两段：encoder（CNN，build 包截断编译）
// 与解码头（ONNX Loop 自回归 GRU，本文件按 Loop 载荷权重手写解码）。
// 前后处理语义对齐 RapidTable 的 TablePreprocess / TableLabelDecode /
// TableMatch（参照取行为不取代码）。

// TableSideLen 为输入上限边长（官方缺省 488；窄长表格在更高输入下
// 结构识别显著改善，见 M5-b 与 TEDS 量化批的尺寸扫描实验）。
const TableSideLen = 488

// tableMaxSteps 为解码步数上限：Loop 迭代上限 1024，但 token/bbox 缓冲
// 501 长（写满后丢弃），输出至多 501 步。
const tableMaxSteps = 501

// TableWeights 为解码头权重（engine 从模型 Loop 载荷提取；GRU 两矩阵按
// 子图的 MatMul(x, W.T) 语义在此预转置为行主 [in,out]）。
type TableWeights struct {
	// 注意力：score = tanh(encProj + h·HiddenProjW+b)·AttnW；ctx = score^T·encFeat
	HiddenProjW, HiddenProjB []float32 // [256,256] [256]
	AttnW                    []float32 // [256,1]
	// GRU（Paddle 门序 [r, z, n]）：
	//   r=σ(xg[:256]+hg[:256])，z=σ(xg[256:512]+hg[256:512])，
	//   n=tanh(xg[512:768]+r⊙hg[512:768])，h'=z⊙h+(1-z)⊙n
	GRUInT, GRUInB []float32 // GRUInT [146,768]（已转置）
	GRUHhT, GRUHhB []float32 // GRUHhT [256,768]
	// 双输出头：token = (h·TokenMidW+b)·TokenOutW+b；bbox = σ((h·BBoxMidW+b)·BBoxOutW+b)
	TokenMidW, TokenMidB []float32 // [256,256] [256]
	TokenOutW, TokenOutB []float32 // [256,50]  [50]
	BBoxMidW, BBoxMidB   []float32 // [256,256] [256]
	BBoxOutW, BBoxOutB   []float32 // [256,8]   [8]

	Classes int // token 类数（50 = BOS + 词表 + EOS）
	EOS     int // EOS token id（49）
}

// tableWeightSpec 为 Loop 载荷权重的取数清单（onnx initializer 名）。
var tableWeightSpec = []struct {
	name      string
	transpose bool // ONNX 存 [out,in]，用前转置
	dst       func(w *TableWeights) *[]float32
}{
	{"linear_1.w_0", false, func(w *TableWeights) *[]float32 { return &w.HiddenProjW }},
	{"linear_1.b_0", false, func(w *TableWeights) *[]float32 { return &w.HiddenProjB }},
	{"linear_2.w_0", false, func(w *TableWeights) *[]float32 { return &w.AttnW }},
	{"gru_cell_0.w_0", true, func(w *TableWeights) *[]float32 { return &w.GRUInT }},
	{"gru_cell_0.b_0", false, func(w *TableWeights) *[]float32 { return &w.GRUInB }},
	{"gru_cell_0.w_1", true, func(w *TableWeights) *[]float32 { return &w.GRUHhT }},
	{"gru_cell_0.b_1", false, func(w *TableWeights) *[]float32 { return &w.GRUHhB }},
	{"linear_3.w_0", false, func(w *TableWeights) *[]float32 { return &w.TokenMidW }},
	{"linear_3.b_0", false, func(w *TableWeights) *[]float32 { return &w.TokenMidB }},
	{"linear_4.w_0", false, func(w *TableWeights) *[]float32 { return &w.TokenOutW }},
	{"linear_4.b_0", false, func(w *TableWeights) *[]float32 { return &w.TokenOutB }},
	{"linear_5.w_0", false, func(w *TableWeights) *[]float32 { return &w.BBoxMidW }},
	{"linear_5.b_0", false, func(w *TableWeights) *[]float32 { return &w.BBoxMidB }},
	{"linear_6.w_0", false, func(w *TableWeights) *[]float32 { return &w.BBoxOutW }},
	{"linear_6.b_0", false, func(w *TableWeights) *[]float32 { return &w.BBoxOutB }},
}

// NewTableWeights 从模型提取解码头权重。词表在模型 metadata 的 character
// 键（48 行），加 BOS/EOS 共 50 类。
func NewTableWeights(m *onnx.Model) (*TableWeights, error) {
	w := &TableWeights{}
	for _, spec := range tableWeightSpec {
		t := m.Graph.Initializer(spec.name)
		if t == nil {
			return nil, fmt.Errorf("ocr: 表格模型缺权重 %s", spec.name)
		}
		vals := t.Floats()
		rows := int(t.Dims[0])
		if spec.transpose {
			cols := int(t.Dims[1])
			if len(vals) != rows*cols {
				return nil, fmt.Errorf("ocr: 权重 %s 形状不符 %v", spec.name, t.Dims)
			}
			tv := make([]float32, len(vals))
			for r := 0; r < rows; r++ {
				for c := 0; c < cols; c++ {
					tv[c*rows+r] = vals[r*cols+c]
				}
			}
			vals = tv
		}
		*spec.dst(w) = vals
	}
	w.Classes = int(m.Graph.Initializer("linear_4.w_0").Dims[1])
	w.EOS = w.Classes - 1 // [BOS, 词表…, EOS]
	return w, nil
}

// TablePreprocess 前处理：等比缩放到上限边内（双线性）、ImageNet 归一化、
// 右/下补零到方形，返回 NHWC 数据（建图器输入布局）与有效宽高。
// 语义对齐 RapidTable TablePreprocess（resize_image + normalize + pad_img）。
func TablePreprocess(im *imops.Image) (data []float32, rw, rh int) {
	return TablePreprocessSide(im, TableSideLen)
}

// TablePreprocessSide 同 TablePreprocess,输入上限边长显式指定。
func TablePreprocessSide(im *imops.Image, side int) (data []float32, rw, rh int) {
	ratio := float64(side) / math.Max(float64(im.W), float64(im.H))
	rw, rh = int(float64(im.W)*ratio), int(float64(im.H)*ratio)
	if rw < 1 {
		rw = 1
	}
	if rh < 1 {
		rh = 1
	}
	f := imops.ResizeF32(im, rw, rh)
	data = make([]float32, side*side*3)
	for y := 0; y < rh; y++ {
		for x := 0; x < rw; x++ {
			src := (y*rw + x) * 3
			dst := (y*side + x) * 3
			for c := 0; c < 3; c++ {
				data[dst+c] = (f[src+c]/255 - DET_MEAN[c]) / DET_STD[c]
			}
		}
	}
	return data, rw, rh
}

// TableSeq 为一次解码的完整输出。
type TableSeq struct {
	Tokens []int        // 每步 argmax token id
	Logits [][]float32  // 每步 50 类原始 logits（调用方按需 softmax）
	Boxes  [][8]float32 // 每步 cell bbox（sigmoid 后 [0,1] 归一，x1y1x2y2x3y3x4y4）
}

// TableDecode 自回归解码。encProj 为 [HW,256] 的投影特征、encFeat 为
// [HW,96] 的原始特征（encoder 前向输出的两段），hw 为序列长度。
// 语义对齐 Loop 子图：注意力 → GRU 门（[r,z,n]）→ 双头；EOS（含首步）
// 终止；初始 token = BOS(0)、隐状态零。
func TableDecode(w *TableWeights, encProj, encFeat []float32, hw int) *TableSeq {
	cls := w.Classes
	nIn := len(w.GRUInT) / 768 // 146
	h := make([]float32, 256)
	hg := make([]float32, 768)
	xg := make([]float32, 768)
	hp := make([]float32, 256)
	score := make([]float32, hw)
	ctx := make([]float32, 96)
	input := make([]float32, nIn) // [ctx(96) | onehot(50)]
	copy(input[:96], ctx)
	onehot := input[96:]
	mid := make([]float32, 256)

	seq := &TableSeq{}
	prev := 0 // BOS
	for step := 0; step < tableMaxSteps; step++ {
		// 注意力
		for c := range hp {
			hp[c] = w.HiddenProjB[c]
		}
		matVecAcc(hp, h, w.HiddenProjW, 256)
		for i := 0; i < hw; i++ {
			var s float32
			row := encProj[i*256 : (i+1)*256]
			for c := 0; c < 256; c++ {
				s += tanhf(row[c]+hp[c]) * w.AttnW[c]
			}
			score[i] = s
		}
		softmaxF32(score)
		for c := range ctx {
			ctx[c] = 0
		}
		for i := 0; i < hw; i++ {
			if p := score[i]; p != 0 {
				row := encFeat[i*96 : (i+1)*96]
				for c := 0; c < 96; c++ {
					ctx[c] += p * row[c]
				}
			}
		}
		// GRU 输入 = [ctx(96), onehot(prev)(50)]
		copy(input[:96], ctx)
		for i := 0; i < cls; i++ {
			if i == prev {
				onehot[i] = 1
			} else {
				onehot[i] = 0
			}
		}
		for c := range xg {
			xg[c] = w.GRUInB[c]
		}
		matVecAcc(xg, input, w.GRUInT, 768)
		for c := range hg {
			hg[c] = w.GRUHhB[c]
		}
		matVecAcc(hg, h, w.GRUHhT, 768)
		for c := 0; c < 256; c++ {
			r := sigmoidf(xg[c] + hg[c])
			n := tanhf(xg[512+c] + r*hg[512+c])
			z := sigmoidf(xg[256+c] + hg[256+c])
			h[c] = z*h[c] + (1-z)*n
		}
		// token 头
		for c := range mid {
			mid[c] = w.TokenMidB[c]
		}
		matVecAcc(mid, h, w.TokenMidW, 256)
		logits := make([]float32, cls)
		copy(logits, w.TokenOutB)
		matVecAcc(logits, mid, w.TokenOutW, cls)
		// bbox 头
		for c := range mid {
			mid[c] = w.BBoxMidB[c]
		}
		matVecAcc(mid, h, w.BBoxMidW, 256)
		var box [8]float32
		copy(box[:], w.BBoxOutB)
		matVecAcc(box[:], mid, w.BBoxOutW, 8)
		for i := range box {
			box[i] = sigmoidf(box[i])
		}
		// argmax
		best, bi := float32(-1), 0
		for i, v := range logits {
			if v > best {
				best, bi = v, i
			}
		}
		seq.Tokens = append(seq.Tokens, bi)
		seq.Logits = append(seq.Logits, logits)
		seq.Boxes = append(seq.Boxes, box)
		if bi == w.EOS {
			break
		}
		prev = bi
	}
	return seq
}

// TableCell 为解码出的一个单元格：逻辑网格位置与几何框。
type TableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Box              [8]float64 // 裁剪图原尺寸系（x1y1…x4y4），axis-aligned 看待
	Valid            bool       // bbox 有效（<td 步产出）
}

// TableStruct 为结构解码结果：token 序列（BOS/EOS 已剥）、逻辑网格与
// 每个单元格的 bbox。
type TableStruct struct {
	Tokens []string
	Cells  []TableCell
	Rows   int
	Cols   int
}

// TableStructure 结构后处理：token 序列 → 逻辑网格（rowspan/colspan 占用
// 推进，对齐 RapidTable decode_one_logic_points）；td token 步取该步 bbox
// 并从模型输入 488 系换算回裁剪图原尺寸（x = norm×488/ratio，ratio 为前
// 处理缩放率，等价 norm×max(原高, 原宽)）。
// structure_probs 为 softmax 后的逐类概率（本文不再使用置信度投影，主表
// 需要可从 seq.Logits 取）。
func TableStructure(seq *TableSeq, chars []string, origW, origH int) *TableStruct {
	st := &TableStruct{}
	occupied := map[[2]int]bool{}
	row, col := 0, 0
	for idx, tok := range seq.Tokens {
		if idx > 0 && tok == len(chars)-1 { // EOS
			break
		}
		if tok == 0 { // BOS
			continue
		}
		text := chars[tok]
		st.Tokens = append(st.Tokens, text)
		switch text {
		case "<tr>":
			col = 0
		case "</tr>":
			row++
		}
		if text != "<td" && text != "<td></td>" {
			continue
		}
		span, rowspan := 1, 1
		// 属性 token（colspan="n"/rowspan="n"）跟随 <td 之后
		for j := idx + 1; j < len(seq.Tokens); j++ {
			t := chars[seq.Tokens[j]]
			v := parseSpanAttr(t)
			if v == 0 {
				break
			}
			if t[1] == 'c' {
				span = v
			} else {
				rowspan = v
			}
		}
		for occupied[[2]int{row, col}] {
			col++
		}
		cell := TableCell{Row: row, Col: col, RowSpan: rowspan, ColSpan: span}
		if idx < len(seq.Boxes) {
			b := seq.Boxes[idx]
			scale := math.Max(float64(origW), float64(origH))
			for k, v := range b {
				cell.Box[k] = float64(v) * scale
			}
			cell.Valid = true
		}
		for r := row; r < row+rowspan; r++ {
			for c := col; c < col+span; c++ {
				occupied[[2]int{r, c}] = true
			}
		}
		st.Cells = append(st.Cells, cell)
		if row+rowspan > st.Rows {
			st.Rows = row + rowspan
		}
		if col+span > st.Cols {
			st.Cols = col + span
		}
		col += span
	}
	return st
}

// parseSpanAttr 解析 ' colspan="n"' / ' rowspan="n"' token 的数值。
func parseSpanAttr(t string) int {
	if len(t) < 10 || t[0] != ' ' {
		return 0
	}
	kind := 0
	if t[:9] == ` colspan=` {
		kind = 1
	} else if t[:9] == ` rowspan=` {
		kind = 2
	}
	if kind == 0 {
		return 0
	}
	num := t[9:]
	if len(num) >= 2 && num[0] == '"' {
		num = num[1 : len(num)-1]
	}
	v := 0
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return 0
		}
		v = v*10 + int(num[i]-'0')
	}
	return v
}

// MatchLines 把文本行（多边形 + 文本）按 IoU 与 L1 距离匹配到 cell
// （对齐 RapidTable TableMatch.filter_ocr_result + match_result）。
// 返回 cell 下标 → 行下标列表。
func MatchLines(cells []TableCell, polys [][4][2]float64, texts []string) map[int][]int {
	if len(cells) == 0 || len(polys) == 0 {
		return nil
	}
	// 表头之上（页眉）过滤：cell 顶边的最小 y 为界
	y1 := math.Inf(1)
	for _, c := range cells {
		if !c.Valid {
			continue
		}
		if v := c.Box[1]; v < y1 {
			y1 = v
		}
	}
	matched := map[int][]int{}
	for i, poly := range polys {
		if texts[i] == "" {
			continue
		}
		maxY := math.Max(poly[0][1], math.Max(poly[1][1], math.Max(poly[2][1], poly[3][1])))
		if maxY < y1 {
			continue
		}
		x0, x3, y0, y3 := aabb(poly)
		gt := [4]float64{x0, y0, x3, y3}
		bestJ, bestKey := -1, [2]float64{1, math.Inf(1)}
		for j, c := range cells {
			if !c.Valid {
				continue
			}
			pb := cellAABB(c.Box)
			iou := iouBox(gt, pb)
			l1 := math.Abs(gt[0]-pb[0]) + math.Abs(gt[1]-pb[1]) + math.Abs(gt[2]-pb[2]) + math.Abs(gt[3]-pb[3])
			key := [2]float64{1 - iou, l1}
			if bestJ == -1 || key[0] < bestKey[0] || (key[0] == bestKey[0] && key[1] < bestKey[1]) {
				bestJ, bestKey = j, key
			}
		}
		if bestJ >= 0 && bestKey[0] < 1-1e-8 {
			matched[bestJ] = append(matched[bestJ], i)
		}
	}
	return matched
}

// CellText 按 matched 把行文本合并进各 cell（多行空格连接，对齐
// RapidTable get_pred_html 的多行合并口径）。
func CellText(matched map[int][]int, texts []string) map[int]string {
	out := map[int]string{}
	for j, idxs := range matched {
		var parts []string
		for _, i := range idxs {
			if texts[i] == "" {
				continue
			}
			parts = append(parts, texts[i])
		}
		if len(parts) > 0 {
			out[j] = joinSpaces(parts)
		}
	}
	return out
}

func joinSpaces(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 && len(out) > 0 && out[len(out)-1] != ' ' && p[0] != ' ' {
			out += " "
		}
		out += p
	}
	return out
}

func aabb(poly [4][2]float64) (x0, x1, y0, y1 float64) {
	x0, x1 = poly[0][0], poly[0][0]
	y0, y1 = poly[0][1], poly[0][1]
	for _, p := range poly[1:] {
		x0 = math.Min(x0, p[0])
		x1 = math.Max(x1, p[0])
		y0 = math.Min(y0, p[1])
		y1 = math.Max(y1, p[1])
	}
	return x0, x1, y0, y1
}

// cellAABB 取四角框的轴对齐包围盒。
func cellAABB(b [8]float64) [4]float64 {
	x0, x1, y0, y1 := b[0], b[0], b[1], b[1]
	for k := 2; k < 8; k += 2 {
		x0 = math.Min(x0, b[k])
		x1 = math.Max(x1, b[k])
		y0 = math.Min(y0, b[k+1])
		y1 = math.Max(y1, b[k+1])
	}
	return [4]float64{x0, y0, x1, y1}
}

func iouBox(a, b [4]float64) float64 {
	x0 := math.Max(a[0], b[0])
	y0 := math.Max(a[1], b[1])
	x1 := math.Min(a[2], b[2])
	y1 := math.Min(a[3], b[3])
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	inter := (x1 - x0) * (y1 - y0)
	area := func(r [4]float64) float64 { return (r[2] - r[0]) * (r[3] - r[1]) }
	union := area(a) + area(b) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}

// ---- 数值助手（float32，避免每次转 float64） ----

func tanhf(x float32) float32 { return float32(math.Tanh(float64(x))) }

func sigmoidf(x float32) float32 {
	return float32(1 / (1 + math.Exp(-float64(x))))
}

// softmaxF32 原地归一化（数值稳定）。
func softmaxF32(v []float32) {
	max := v[0]
	for _, x := range v[1:] {
		if x > max {
			max = x
		}
	}
	var sum float64
	for i := range v {
		v[i] = float32(math.Exp(float64(v[i] - max)))
		sum += float64(v[i])
	}
	if sum == 0 {
		return
	}
	s := float32(sum)
	for i := range v {
		v[i] /= s
	}
}

// matVecAcc 累加 out += vec·mat（mat 行主 [len(vec), n]，逐行点积进 out 各列）。
// 语义 out[n] += Σ_k vec[k]·mat[k*n+n]。
func matVecAcc(out, vec []float32, mat []float32, n int) {
	if vec == nil {
		return
	}
	for k, v := range vec {
		if v == 0 {
			continue
		}
		row := mat[k*n : (k+1)*n]
		for c := 0; c < n; c++ {
			out[c] += v * row[c]
		}
	}
}
