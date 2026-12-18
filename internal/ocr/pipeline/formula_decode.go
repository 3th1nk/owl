// PP-FormulaNet（MBart decoder）的 Go 手写自回归解码。
//
// ONNX 图的 decoder 是单个 Loop 子图（KV cache 内建，cache 长度每步 +1，
// 静态图不可表达），按 SLANet GRU 解码先例从子图提取权重、宿主端手写单步
// 前向与循环。结构与子图逐段对齐：
//
//	hidden = LN_emb(tok_emb[token]×√512 + pos_emb[pos])   （MBart 嵌入缩放）
//	每层：LN→QKV→self-attn（KV cache 追加）→残差→LN→Q→cross-attn（encoder
//	     预计算 K/V）→残差→fc1→GELU→fc2→残差
//	尾部：LN→lm_head→argmax→EOS/active 处理
//
// 权重谱系（torch 导出）：带语义名的 bias/LayerNorm 与无语义名的 MatMul_N
// 权重并存，全部在顶层 initializer（子图捕获引用）；MatMul 权重按子图节点
// 连线解析（节点 Inputs[1] 指向图级 initializer）。
package pipeline

import (
	"fmt"
	"math"
	"runtime"
	"sync"

	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// 维度（plus-M：hidden 512、16 头×32 维、6 层、词表 50k）。
const (
	formulaHidden  = 512
	formulaHeads   = 16
	formulaHeadDim = 32
	formulaLayers  = 6
)

// FormulaDecoderWeights 为提取好的 decoder 权重（矩阵 [in][out] 行主）。
type FormulaDecoderWeights struct {
	embTokens []float32 // [50000×512]
	embPos    []float32 // [2562×512]
	embScale  float32   // √512（MBart 嵌入缩放，子图常量实测 22.627417）
	posOffset int       // 位置嵌入起始偏移（子图常量实测 2）

	lnEmbW, lnEmbB     []float32 // layernorm_embedding
	lnFinalW, lnFinalB []float32 // decoder.layer_norm
	lmHead             []float32 // [512×50000]

	layers []formulaLayerWeights
}

type formulaLayerWeights struct {
	selfQW, selfQB   []float32
	selfKW, selfKB   []float32
	selfVW, selfVB   []float32
	selfOW, selfOB   []float32
	selfLNW, selfLNB []float32

	encQW, encQB   []float32 // cross-attention（K/V 由 encoder 预计算，无权重）
	encOW, encOB   []float32
	encLNW, encLNB []float32

	fc1W, fc1B []float32
	fc2W, fc2B []float32

	finalLNW, finalLNB []float32
}

// ExtractFormulaDecoderWeights 从模型顶层提取 decoder 权重。
// body 为 Loop 子图（onnx.Attribute 的 G）。
func ExtractFormulaDecoderWeights(m *onnx.Model, body *onnx.Graph) (*FormulaDecoderWeights, error) {
	body.CollectConstants() // 子图的 Constant 节点拉平（embed scale 等常量链）
	g := m.Graph
	w := &FormulaDecoderWeights{embScale: 1, posOffset: 2}
	// 常量在两级：顶层捕获 initializer 与子图拉平后的 body initializer
	init := func(name string) *onnx.Tensor {
		if t := g.Initializer(name); t != nil {
			return t
		}
		return body.Initializer(name)
	}
	mat := func(t *onnx.Tensor) ([]float32, error) {
		// torch 导出的 MatMul 权重已是 [in,out] 行主（实测 q_proj (512,512)，
		// ln_out@W 直匹配参照），原样取用
		if t == nil || len(t.Dims) != 2 {
			return nil, fmt.Errorf("ocr: decoder weight missing or not 2D")
		}
		return t.Floats(), nil
	}
	// 子图节点名形如 decoder//decoder/decoder/layers.N/<module>/<Op>，
	// 按子串分派：MatMul 的 Inputs[1] 为图级权重，Add 的标量 init 输入为 bias。
	grab := func(key string) (matW []float32, bias []float32) {
		for _, n := range body.Nodes {
			if !containsStr(n.Name, key) {
				continue
			}
			if n.OpType == "MatMul" && len(n.Inputs) >= 2 {
				if t := init(n.Inputs[1]); t != nil && len(t.Dims) == 2 {
					if o, err := mat(t); err == nil {
						matW = o
					}
				}
			}
			if n.OpType == "Add" {
				for _, in := range n.Inputs {
					if t := init(in); t != nil && len(t.Dims) == 1 {
						bias = t.Floats()
					}
				}
			}
		}
		return matW, bias
	}
	lnByName := func(key string) (w8, b []float32, err error) {
		for _, n := range body.Nodes {
			if n.OpType == "LayerNormalization" && containsStr(n.Name, key) {
				wt := init(n.Inputs[1])
				bt := init(n.Inputs[2])
				if wt != nil && bt != nil {
					return wt.Floats(), bt.Floats(), nil
				}
			}
		}
		return nil, nil, fmt.Errorf("ocr: LayerNormalization %s missing", key)
	}
	// 嵌入与常量（从子图连线取图级 initializer）
	for _, n := range body.Nodes {
		switch {
		case n.OpType == "Gather" && containsStr(n.Name, "embed_tokens/Gather"):
			if t := init(n.Inputs[0]); t != nil {
				w.embTokens = t.Floats()
			}
		case n.OpType == "Gather" && containsStr(n.Name, "embed_positions/Gather_1"):
			if t := init(n.Inputs[0]); t != nil {
				w.embPos = t.Floats()
			}
		case n.OpType == "Mul" && containsStr(n.Name, "/decoder/Mul"):
			if t := init(n.Inputs[1]); t != nil && len(t.Floats()) > 0 {
				w.embScale = t.Floats()[0]
			}
		case n.OpType == "Add" && containsStr(n.Name, "embed_positions/Add_1"):
			if t := init(n.Inputs[1]); t != nil && len(t.Int64s()) > 0 {
				w.posOffset = int(t.Int64s()[0])
			}
		case n.OpType == "MatMul" && containsStr(n.Name, "lm_head/MatMul"):
			if t := init(n.Inputs[1]); t != nil {
				if o, err := mat(t); err == nil {
					w.lmHead = o
				}
			}
		}
	}
	if w.embTokens == nil || w.embPos == nil || w.lmHead == nil {
		return nil, fmt.Errorf("ocr: decoder embedding/lm_head weight missing (emb=%v pos=%v head=%v)",
			w.embTokens != nil, w.embPos != nil, w.lmHead != nil)
	}
	var err error
	for li := 0; li < formulaLayers; li++ {
		lw := formulaLayerWeights{}
		lw.selfQW, lw.selfQB = grab(fmt.Sprintf("layers.%d/self_attn/q_proj", li))
		lw.selfKW, lw.selfKB = grab(fmt.Sprintf("layers.%d/self_attn/k_proj", li))
		lw.selfVW, lw.selfVB = grab(fmt.Sprintf("layers.%d/self_attn/v_proj", li))
		lw.selfOW, lw.selfOB = grab(fmt.Sprintf("layers.%d/self_attn/out_proj", li))
		lw.encQW, lw.encQB = grab(fmt.Sprintf("layers.%d/encoder_attn/q_proj", li))
		lw.encOW, lw.encOB = grab(fmt.Sprintf("layers.%d/encoder_attn/out_proj", li))
		lw.fc1W, lw.fc1B = grab(fmt.Sprintf("layers.%d/fc1/", li))
		lw.fc2W, lw.fc2B = grab(fmt.Sprintf("layers.%d/fc2/", li))
		if lw.selfLNW, lw.selfLNB, err = lnByName(fmt.Sprintf("layers.%d/self_attn_layer_norm/LayerNormalization", li)); err != nil {
			return nil, err
		}
		if lw.encLNW, lw.encLNB, err = lnByName(fmt.Sprintf("layers.%d/encoder_attn_layer_norm/LayerNormalization", li)); err != nil {
			return nil, err
		}
		if lw.finalLNW, lw.finalLNB, err = lnByName(fmt.Sprintf("layers.%d/final_layer_norm/LayerNormalization", li)); err != nil {
			return nil, err
		}
		for _, v := range [][]float32{lw.selfQW, lw.selfKW, lw.selfVW, lw.selfOW,
			lw.encQW, lw.encOW, lw.fc1W, lw.fc2W} {
			if v == nil {
				return nil, fmt.Errorf("ocr: layers.%d weight missing", li)
			}
		}
		w.layers = append(w.layers, lw)
	}
	if w.lnEmbW, w.lnEmbB, err = lnByName("layernorm_embedding/LayerNormalization"); err != nil {
		return nil, err
	}
	if w.lnFinalW, w.lnFinalB, err = lnByName("decoder/layer_norm/LayerNormalization"); err != nil {
		return nil, err
	}
	return w, nil
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// formulaLayerCache 为一层 self-attention 的 KV cache（[head][pos][headDim] 摊平）。
type formulaLayerCache struct {
	k, v []float32
	pos  int
}

// formulaCrossKV 为一层 cross-attention 的预计算 K/V（encoder 编译输出摊平）。
type formulaCrossKV struct {
	k, v []float32 // [heads×encT×headDim]
}

// FormulaDecoder 为单公式（batch=1）的自回归解码器。
type FormulaDecoder struct {
	w     *FormulaDecoderWeights
	cross []formulaCrossKV
	encT  int
	cache []formulaLayerCache
	// 复用缓冲
	hid, tmp1, tmp2 []float32
	logits          []float32
	q               []float32 // [heads×headDim]
	attn            []float32 // [heads×encT 或 cache pos]
	attOut          []float32
	ffn             []float32
	// 单步内的临时缓冲：残差快照 / 投影输出 / 本步 K/V（避免每步堆分配）
	resid []float32 // [hidden]
	proj  []float32 // [hidden]
	kNew  []float32 // [heads×headDim]
	vNew  []float32 // [heads×headDim]
	// 对拍快照（Step 内留痕，测试用）
	snapSelfLN, snapQ []float32
}

// NewFormulaDecoder 以 encoder 编译输出的 cross K/V 初始化。cross 按捕获序
// （cross_0_0..cross_5_1），每个 [1,16,encT,32] 摊平 float32，encT 为 encoder
// token 数。
func NewFormulaDecoder(w *FormulaDecoderWeights, encT int, cross []float32) (*FormulaDecoder, error) {
	if len(cross) != formulaLayers*2*formulaHeads*encT*formulaHeadDim {
		return nil, fmt.Errorf("ocr: cross K/V data size %d != 6 layers × 2 × 16 × %d × 32", len(cross), encT)
	}
	d := &FormulaDecoder{
		w:      w,
		encT:   encT,
		cross:  make([]formulaCrossKV, formulaLayers),
		cache:  make([]formulaLayerCache, formulaLayers),
		hid:    make([]float32, formulaHidden),
		tmp1:   make([]float32, 2048),
		tmp2:   make([]float32, formulaHidden),
		logits: make([]float32, 50000),
		q:      make([]float32, formulaHeads*formulaHeadDim),
		resid:  make([]float32, formulaHidden),
		proj:   make([]float32, formulaHidden),
		kNew:   make([]float32, formulaHeads*formulaHeadDim),
		vNew:   make([]float32, formulaHeads*formulaHeadDim),
	}
	per := formulaHeads * encT * formulaHeadDim
	// 输入布局 [head][token][dim](head 主序)重排为 [token][head][dim](token 主序,
	// 逐 token 取 K/V 向量)
	reorder := func(seg []float32) []float32 {
		out := make([]float32, len(seg))
		for h := 0; h < formulaHeads; h++ {
			for t := 0; t < encT; t++ {
				src := (h*encT + t) * formulaHeadDim
				dst := (t*formulaHeads + h) * formulaHeadDim
				copy(out[dst:dst+formulaHeadDim], seg[src:src+formulaHeadDim])
			}
		}
		return out
	}
	for l := 0; l < formulaLayers; l++ {
		base := l * 2 * per
		d.cross[l] = formulaCrossKV{k: reorder(cross[base : base+per]), v: reorder(cross[base+per : base+2*per])}
		d.cache[l] = formulaLayerCache{k: make([]float32, 0, formulaHeads*1024*formulaHeadDim), v: make([]float32, 0, formulaHeads*1024*formulaHeadDim)}
	}
	return d, nil
}

// Reset 清空 cache（下一公式）。
func (d *FormulaDecoder) Reset() {
	for l := range d.cache {
		d.cache[l].k = d.cache[l].k[:0]
		d.cache[l].v = d.cache[l].v[:0]
		d.cache[l].pos = 0
	}
}

// vecMat 计算 [in]×W[in][out] + bias → out。输出按 8 列分块驻留寄存器，
// 内层连续内存访问（朴素逐行累加对大 outN 的 cache 命中差，实测约 2 倍差）。
func vecMat(x, w, bias, out []float32) {
	in := len(x)
	outN := len(out)
	for o := range out {
		out[o] = 0
	}
	const blk = 8
	for o0 := 0; o0 < outN; o0 += blk {
		oEnd := o0 + blk
		if oEnd > outN {
			oEnd = outN
		}
		var acc [blk]float32
		for o := o0; o < oEnd; o++ {
			acc[o-o0] = out[o]
		}
		for i := 0; i < in; i++ {
			xi := x[i]
			if xi == 0 {
				continue
			}
			row := w[i*outN+o0 : i*outN+oEnd]
			for k, wv := range row {
				acc[k] += xi * wv
			}
		}
		for o := o0; o < oEnd; o++ {
			out[o] = acc[o-o0]
		}
	}
	if bias != nil {
		for o := range out {
			out[o] += bias[o]
		}
	}
}

// vecMatRange 计算 [in]×W[in][outN] 的输出列区间 [lo,hi) + bias 区间 → out 区间。
// 与 vecMat 数学等价（列子块），供多核分片：各 worker 独占输出区间互不竞争。
func vecMatRange(x, w []float32, outN, lo, hi int, bias, out []float32) {
	for o := lo; o < hi; o++ {
		out[o] = 0
	}
	for i := 0; i < len(x); i++ {
		xi := x[i]
		if xi == 0 {
			continue
		}
		row := w[i*outN+lo : i*outN+hi]
		for k, wv := range row {
			out[lo+k] += xi * wv
		}
	}
	if bias != nil {
		for o := lo; o < hi; o++ {
			out[o] += bias[o]
		}
	}
}

// vecMatWorkers 为大输出矩阵乘的多核分片阈值（输出元素数）。
// lm_head 输出 50000 元素——阈值须 ≤50000 才分片（旧阈值 1<<16=65536 使
// 分片路径永不触发，实测 lm_head 串行占单步耗时的绝大部分）。实测阈值降到
// 1024 让 FFN 的 fc1/fc2（输出 2048）也分片并无收益（分片开销抵消），故
// 只让 lm_head 分片。
const vecMatWorkersThreshold = 1 << 13

// vecMatParallel 输出 ≥阈值元素时按列分片多 goroutine（lm_head 级）。
// 各 worker 独占输出列区间，每个输出元素的累加顺序与串行一致（逐输入维
// 递增），结果与 vecMat 逐位相同。
func vecMatParallel(x, w, bias, out []float32) {
	n := runtime.GOMAXPROCS(0)
	if n > 8 {
		n = 8
	}
	if n <= 1 || len(out) < vecMatWorkersThreshold {
		vecMat(x, w, bias, out)
		return
	}
	chunk := (len(out) + n - 1) / n
	var wg sync.WaitGroup
	for c := 0; c < n; c++ {
		lo, hi := c*chunk, (c+1)*chunk
		if lo >= len(out) {
			break
		}
		if hi > len(out) {
			hi = len(out)
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			vecMatRange(x, w, len(out), lo, hi, bias, out)
		}(lo, hi)
	}
	wg.Wait()
}

// layerNorm 在末轴归一化。
func layerNorm(x, w, b []float32) {
	var mean, varr float64
	for _, v := range x {
		mean += float64(v)
	}
	mean /= float64(len(x))
	for _, v := range x {
		d := float64(v) - mean
		varr += d * d
	}
	varr /= float64(len(x))
	std := float32(1 / math.Sqrt(varr+1e-5))
	for i := range x {
		x[i] = (x[i]-float32(mean))*std*w[i] + b[i]
	}
}

// Step 执行单步：token（上一 token id）与位置 pos → logits（写 d.logits），
// hidden 更新为层后值。返回 logits 供 argmax。
func (d *FormulaDecoder) Step(token, pos int) []float32 {
	w := d.w
	// 嵌入：tok_emb×scale + pos_emb（位置偏移 posOffset）
	emb := d.hid
	tokRow := w.embTokens[token*formulaHidden : (token+1)*formulaHidden]
	posRow := w.embPos[(pos+w.posOffset)*formulaHidden : (pos+w.posOffset+1)*formulaHidden]
	for i := 0; i < formulaHidden; i++ {
		emb[i] = tokRow[i]*w.embScale + posRow[i]
	}
	layerNorm(emb, w.lnEmbW, w.lnEmbB)

	h := emb
	for l := 0; l < formulaLayers; l++ {
		lw := &w.layers[l]
		// --- self-attention ---
		x := d.resid
		copy(x, h)
		layerNorm(h, lw.selfLNW, lw.selfLNB)
		if l == 0 {
			d.snapSelfLN = append([]float32(nil), h...)
		}
		vecMat(h, lw.selfQW, lw.selfQB, d.q)
		if l == 0 {
			d.snapQ = append([]float32(nil), d.q...)
		}
		var kk, vv []float32
		knew := d.kNew
		vnew := d.vNew
		vecMat(h, lw.selfKW, lw.selfKB, knew)
		vecMat(h, lw.selfVW, lw.selfVB, vnew)
		c := &d.cache[l]
		c.k = append(c.k, knew...)
		c.v = append(c.v, vnew...)
		c.pos++
		kk, vv = c.k, c.v
		// attention：Q[16,32]×K^T per head（单 token 无 causal mask）
		att := d.attOut[:0]
		for hd := 0; hd < formulaHeads; hd++ {
			qo := d.q[hd*formulaHeadDim : (hd+1)*formulaHeadDim]
			for t := 0; t < c.pos; t++ {
				ko := kk[t*formulaHidden+hd*formulaHeadDim : t*formulaHidden+(hd+1)*formulaHeadDim]
				var s float32
				for k := 0; k < formulaHeadDim; k++ {
					s += qo[k] * ko[k]
				}
				att = append(att, s)
			}
		}
		// scale + softmax（逐头）
		scale := float32(1 / math.Sqrt(formulaHeadDim))
		for hd := 0; hd < formulaHeads; hd++ {
			seg := att[hd*c.pos : (hd+1)*c.pos]
			var mx float32 = -1e30
			for _, v := range seg {
				if v*scale > mx {
					mx = v * scale
				}
			}
			var sum float64
			for i := range seg {
				seg[i] = float32(math.Exp(float64(seg[i])*float64(scale) - float64(mx)))
				sum += float64(seg[i])
			}
			inv := float32(1 / sum)
			for i := range seg {
				seg[i] *= inv
			}
		}
		// attn×V → 合并头
		ctx := d.tmp2
		for o := range ctx {
			ctx[o] = 0
		}
		for hd := 0; hd < formulaHeads; hd++ {
			seg := att[hd*c.pos : (hd+1)*c.pos]
			for t := 0; t < c.pos; t++ {
				a := seg[t]
				if a == 0 {
					continue
				}
				vo := vv[t*formulaHidden+hd*formulaHeadDim : t*formulaHidden+(hd+1)*formulaHeadDim]
				for k, v := range vo {
					ctx[hd*formulaHeadDim+k] += a * v
				}
			}
		}
		o := d.proj
		vecMat(ctx, lw.selfOW, lw.selfOB, o)
		for i := range h {
			h[i] = x[i] + o[i]
		}
		// --- cross-attention ---
		x = d.resid
		copy(x, h)
		layerNorm(h, lw.encLNW, lw.encLNB)
		vecMat(h, lw.encQW, lw.encQB, d.q)
		ck := d.cross[l].k
		cv := d.cross[l].v
		att = att[:0]
		for hd := 0; hd < formulaHeads; hd++ {
			qo := d.q[hd*formulaHeadDim : (hd+1)*formulaHeadDim]
			for t := 0; t < d.encT; t++ {
				ko := ck[t*formulaHidden+hd*formulaHeadDim : t*formulaHidden+(hd+1)*formulaHeadDim]
				var s float32
				for k := 0; k < formulaHeadDim; k++ {
					s += qo[k] * ko[k]
				}
				att = append(att, s)
			}
		}
		for hd := 0; hd < formulaHeads; hd++ {
			seg := att[hd*d.encT : (hd+1)*d.encT]
			var mx float32 = -1e30
			for _, v := range seg {
				if v*scale > mx {
					mx = v * scale
				}
			}
			var sum float64
			for i := range seg {
				seg[i] = float32(math.Exp(float64(seg[i])*float64(scale) - float64(mx)))
				sum += float64(seg[i])
			}
			inv := float32(1 / sum)
			for i := range seg {
				seg[i] *= inv
			}
		}
		for o := range ctx {
			ctx[o] = 0
		}
		for hd := 0; hd < formulaHeads; hd++ {
			seg := att[hd*d.encT : (hd+1)*d.encT]
			for t := 0; t < d.encT; t++ {
				a := seg[t]
				if a == 0 {
					continue
				}
				vo := cv[t*formulaHidden+hd*formulaHeadDim : t*formulaHidden+(hd+1)*formulaHeadDim]
				for k, v := range vo {
					ctx[hd*formulaHeadDim+k] += a * v
				}
			}
		}
		o = d.proj
		vecMat(ctx, lw.encOW, lw.encOB, o)
		for i := range h {
			h[i] = x[i] + o[i]
		}
		// --- FFN ---
		x = d.resid
		copy(x, h)
		layerNorm(h, lw.finalLNW, lw.finalLNB)
		f := d.tmp1[:2048]
		vecMat(h, lw.fc1W, lw.fc1B, f)
		for i := range f {
			// GELU（erf 形，torch 缺省）
			f[i] = 0.5 * f[i] * (1 + float32(math.Erf(float64(f[i])/math.Sqrt2)))
		}
		o = d.tmp2
		vecMat(f, lw.fc2W, lw.fc2B, o)
		for i := range h {
			h[i] = x[i] + o[i]
		}
	}
	// 尾部 LN + lm_head（[512]×[512,50000]，多核分片）
	layerNorm(h, w.lnFinalW, w.lnFinalB)
	vecMatParallel(h, w.lmHead, nil, d.logits)
	return d.logits
}

// layers0LN 返回第 0 层 self-attn LN 后的快照（对拍用）。
func (d *FormulaDecoder) layers0LN() []float32 { return d.snapSelfLN }

// debugQ 返回第 0 层 q_proj+bias 的快照（对拍用）。
func (d *FormulaDecoder) debugQ() []float32 { return d.snapQ }

// ArgMax 返回 logits 的最大值下标。
func ArgMax(logits []float32) int {
	best, bi := float32(-1e30), 0
	for i, v := range logits {
		if v > best {
			best, bi = v, i
		}
	}
	return bi
}
