// Hand-written Go autoregressive decoding for PP-FormulaNet (MBart decoder).
//
// The ONNX graph's decoder is a single Loop subgraph (KV cache is internal and the
// cache length grows by 1 per step, not expressible as a static graph); following
// the SLANet GRU decoding precedent, weights are extracted from the subgraph and
// the single-step forward and loop are hand-written on the host. The structure
// aligns with the subgraph segment by segment:
//
//	hidden = LN_emb(tok_emb[token]*sqrt(512) + pos_emb[pos])   (MBart embedding scale)
//	per layer: LN->QKV->self-attn (KV cache append)->residual->LN->Q->cross-attn
//	           (encoder precomputed K/V)->residual->fc1->GELU->fc2->residual
//	tail: LN->lm_head->argmax->EOS/active handling
//
// Weight lineage (torch export): semantically named bias/LayerNorm coexist with
// unnamed MatMul_N weights, all in top-level initializers (captured by reference
// in the subgraph); MatMul weights are resolved from subgraph node wiring (node
// Inputs[1] points to a graph-level initializer).
package pipeline

import (
	"fmt"
	"math"
	"runtime"
	"sync"

	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// Dimensions (plus-M: hidden 512, 16 heads x 32 dim, 6 layers, vocab 50k).
const (
	formulaHidden  = 512
	formulaHeads   = 16
	formulaHeadDim = 32
	formulaLayers  = 6
)

// FormulaDecoderWeights holds extracted decoder weights (matrices [in][out] row-major).
type FormulaDecoderWeights struct {
	embTokens []float32 // [50000x512]
	embPos    []float32 // [2562x512]
	embScale  float32   // sqrt(512) (MBart embedding scale, subgraph constant measured 22.627417)
	posOffset int       // position embedding start offset (subgraph constant measured 2)

	lnEmbW, lnEmbB     []float32 // layernorm_embedding
	lnFinalW, lnFinalB []float32 // decoder.layer_norm
	lmHead             []float32 // [512x50000]

	layers []formulaLayerWeights
}

type formulaLayerWeights struct {
	selfQW, selfQB   []float32
	selfKW, selfKB   []float32
	selfVW, selfVB   []float32
	selfOW, selfOB   []float32
	selfLNW, selfLNB []float32

	encQW, encQB   []float32 // cross-attention (K/V precomputed by encoder, no weights)
	encOW, encOB   []float32
	encLNW, encLNB []float32

	fc1W, fc1B []float32
	fc2W, fc2B []float32

	finalLNW, finalLNB []float32
}

// ExtractFormulaDecoderWeights extracts decoder weights from the model top level.
// body is the Loop subgraph (onnx.Attribute G).
func ExtractFormulaDecoderWeights(m *onnx.Model, body *onnx.Graph) (*FormulaDecoderWeights, error) {
	body.CollectConstants() // flatten subgraph Constant nodes (constant chains such as embed scale)
	g := m.Graph
	w := &FormulaDecoderWeights{embScale: 1, posOffset: 2}
	// constants live at two levels: top-level captured initializers and flattened subgraph body initializers
	init := func(name string) *onnx.Tensor {
		if t := g.Initializer(name); t != nil {
			return t
		}
		return body.Initializer(name)
	}
	mat := func(t *onnx.Tensor) ([]float32, error) {
		// torch-exported MatMul weights are already [in,out] row-major (measured
		// q_proj (512,512), ln_out@W matches reference directly); take as-is
		if t == nil || len(t.Dims) != 2 {
			return nil, fmt.Errorf("ocr: decoder weight missing or not 2D")
		}
		return t.Floats(), nil
	}
	// subgraph node names look like decoder//decoder/decoder/layers.N/<module>/<Op>;
	// dispatch by substring: MatMul Inputs[1] is the graph-level weight, Add scalar
	// initializer inputs are bias.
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
	// embeddings and constants (graph-level initializers taken from subgraph wiring)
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

// formulaLayerCache is one layer's self-attention KV cache (flattened [head][pos][headDim]).
type formulaLayerCache struct {
	k, v []float32
	pos  int
}

// formulaCrossKV is one layer's precomputed cross-attention K/V (flattened encoder compile output).
type formulaCrossKV struct {
	k, v []float32 // [heads x encT x headDim]
}

// FormulaDecoder is the autoregressive decoder for a single formula (batch=1).
type FormulaDecoder struct {
	w     *FormulaDecoderWeights
	cross []formulaCrossKV
	encT  int
	cache []formulaLayerCache
	// reused buffers
	hid, tmp1, tmp2 []float32
	logits          []float32
	q               []float32 // [heads x headDim]
	attn            []float32 // [heads x encT or cache pos]
	attOut          []float32
	ffn             []float32
	// per-step temporary buffers: residual snapshot / projection output / this step's K/V (avoid per-step heap allocation)
	resid []float32 // [hidden]
	proj  []float32 // [hidden]
	kNew  []float32 // [heads x headDim]
	vNew  []float32 // [heads x headDim]
	// cross-check snapshots (traced inside Step, for tests)
	snapSelfLN, snapQ []float32
}

// NewFormulaDecoder initializes with encoder compile output cross K/V. cross is
// in capture order (cross_0_0..cross_5_1), each [1,16,encT,32] flattened float32,
// encT is the encoder token count.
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
	// reorder input layout [head][token][dim] (head-major) to [token][head][dim]
	// (token-major, taking K/V vectors per token)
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

// Reset clears the cache (for the next formula).
func (d *FormulaDecoder) Reset() {
	for l := range d.cache {
		d.cache[l].k = d.cache[l].k[:0]
		d.cache[l].v = d.cache[l].v[:0]
		d.cache[l].pos = 0
	}
}

// vecMat computes [in] x W[in][out] + bias -> out. The output is blocked by 8
// columns held in registers with contiguous inner memory access (naive row-wise
// accumulation has poor cache hits for large outN, measured about 2x difference).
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

// vecMatRange computes the output column range [lo,hi) + bias range of
// [in] x W[in][outN] -> out range. Mathematically equivalent to vecMat (column
// sub-block), for multi-core sharding: each worker owns its output range without contention.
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

// vecMatWorkersThreshold is the multi-core sharding threshold (output element
// count) for large-output matmuls.
// lm_head outputs 50000 elements -- the threshold must be <=50000 to shard (the
// old threshold 1<<16=65536 never triggered the sharded path; measured lm_head
// serial takes most of single-step time). Measured: lowering the threshold to 1024
// also shards FFN fc1/fc2 (output 2048) with no gain (sharding overhead cancels),
// so only lm_head is sharded.
const vecMatWorkersThreshold = 1 << 13

// vecMatParallel shards by columns across goroutines when output has >= threshold
// elements (lm_head scale). Each worker owns its output column range; the
// accumulation order of each output element matches serial (increasing input
// dimension), so results are bit-identical to vecMat.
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

// layerNorm normalizes along the last axis.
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

// Step performs one step: token (previous token id) and position pos -> logits
// (written to d.logits), hidden is updated to the post-layer value.
// Returns logits for argmax.
func (d *FormulaDecoder) Step(token, pos int) []float32 {
	w := d.w
	// embedding: tok_emb*scale + pos_emb (position offset posOffset)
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
		// attention: Q[16,32] x K^T per head (single token, no causal mask)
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
		// scale + softmax (per head)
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
		// attn x V -> merge heads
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
			// GELU (erf form, torch default)
			f[i] = 0.5 * f[i] * (1 + float32(math.Erf(float64(f[i])/math.Sqrt2)))
		}
		o = d.tmp2
		vecMat(f, lw.fc2W, lw.fc2B, o)
		for i := range h {
			h[i] = x[i] + o[i]
		}
	}
	// tail LN + lm_head ([512] x [512,50000], multi-core sharded)
	layerNorm(h, w.lnFinalW, w.lnFinalB)
	vecMatParallel(h, w.lmHead, nil, d.logits)
	return d.logits
}

// layers0LN returns the layer-0 self-attn LN snapshot (for cross-check).
func (d *FormulaDecoder) layers0LN() []float32 { return d.snapSelfLN }

// debugQ returns the layer-0 q_proj+bias snapshot (for cross-check).
func (d *FormulaDecoder) debugQ() []float32 { return d.snapQ }

// ArgMax returns the index of the maximum logits value.
func ArgMax(logits []float32) int {
	best, bi := float32(-1e30), 0
	for i, v := range logits {
		if v > best {
			best, bi = v, i
		}
	}
	return bi
}
