package pipeline

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// Recognition and direction classification parameters (official defaults).
const (
	REC_C, REC_H, REC_W = 3, 48, 320

	// recWidthBucket is the quantization granularity of rec input width (recCache
	// keeps one compiled instance per bucket).
	recWidthBucket = 256

	// recWidthBudget is the per-batch "width * count" budget, bounding the rec
	// intermediate activation peak (peak approx. budget * REC_H * max channels * 4B).
	recWidthBudget = 4800
	REC_MAX_W      = 3200
	REC_BATCH      = 6
	CLS_W, CLS_H   = 160, 80
	CLS_BATCH      = 6
)

// ClsPreprocess is direction classification preprocessing: stretch to 80x160 +
// ImageNet normalization (NHWC).
// Semantics aligned with ResizeImage(160,80) + NormalizeImage(scale=1/255, ImageNet).
func ClsPreprocess(imgs []*imops.Image) []float32 {
	bh := len(imgs) * CLS_H
	data := make([]float32, bh*CLS_W*3)
	for i, im := range imgs {
		f := imops.ResizeF32(im, CLS_W, CLS_H)
		oy := i * CLS_H * CLS_W * 3
		for p := 0; p < len(f); p += 3 {
			data[oy+p] = (f[p]/255 - float32(DET_MEAN[0])) / float32(DET_STD[0])
			data[oy+p+1] = (f[p+1]/255 - float32(DET_MEAN[1])) / float32(DET_STD[1])
			data[oy+p+2] = (f[p+2]/255 - float32(DET_MEAN[2])) / float32(DET_STD[2])
		}
	}
	return data
}

// RecLine is one text line to recognize.
type RecLine struct {
	Img   *imops.Image
	Width int
}

// RecBatch organizes recognition batches: sort by ascending width and split into
// batches; within a batch, unify width by max aspect ratio (zero-pad on the right).
// Returns each batch's input data and line indices (to restore original order).
// Semantics aligned with rec_predictor(process) + OCRReisizeNormImg.resize_norm_img.
// recBatchWidth computes the batch unified width from max aspect ratio (quantized
// to 64, capped at REC_MAX_W).
func recBatchWidth(maxRatio float64) int {
	w := int(float64(REC_H) * maxRatio)
	if w < REC_W {
		w = REC_W
	}
	if w > REC_MAX_W {
		w = REC_MAX_W
	}
	return (w + recWidthBucket - 1) / recWidthBucket * recWidthBucket
}

func RecBatch(imgs []*imops.Image, batchSize int) [][]RecBatchItem {
	if batchSize <= 0 {
		batchSize = REC_BATCH
	}
	order := make([]int, len(imgs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return imgs[order[a]].W < imgs[order[b]].W
	})
	// Batch splitting is bounded by two limits: items per batch <= batchSize,
	// batch width * count <= recWidthBudget -- rec intermediate activation tensors
	// are proportional to width * count (large batches of wide lines on dense
	// newspaper pages reach GB-scale single-layer intermediates); the budget keeps
	// activation peaks constant-order. Within a batch, width is unified by max
	// aspect ratio with right zero padding; CTC semantics are unchanged. Width is
	// quantized into 64-wide buckets: recCache caches compiled instances by width
	// (including weight copies), so continuous widths would inflate dense pages to
	// hundreds of instances.
	var batches [][]RecBatchItem
	s := 0
	for s < len(order) {
		idxs := []int{order[s]}
		maxRatio := float64(REC_W) / float64(REC_H)
		if r := float64(imgs[order[s]].W) / float64(imgs[order[s]].H); r > maxRatio {
			maxRatio = r
		}
		e := s + 1
		for e < len(order) && len(idxs) < batchSize {
			i := order[e]
			r := float64(imgs[i].W) / float64(imgs[i].H)
			if r > maxRatio {
				maxRatio = r
			}
			if len(idxs)*recBatchWidth(maxRatio) > recWidthBudget {
				break
			}
			idxs = append(idxs, i)
			e++
		}
		w := recBatchWidth(maxRatio)
		data := make([]float32, len(idxs)*REC_H*w*3)
		b := make([]RecBatchItem, len(idxs))
		for k, i := range idxs {
			im := imgs[i]
			ratio := float64(im.W) / float64(im.H)
			resizedW := int(math.Ceil(float64(REC_H) * ratio))
			if resizedW > w {
				resizedW = w
			}
			f := imops.ResizeF32(im, resizedW, REC_H)
			oy := k * REC_H * w * 3
			for y := 0; y < REC_H; y++ {
				for x := 0; x < w; x++ {
					d := oy + (y*w+x)*3
					if x < resizedW {
						src := (y*resizedW + x) * 3
						data[d] = (f[src]/255 - 0.5) / 0.5
						data[d+1] = (f[src+1]/255 - 0.5) / 0.5
						data[d+2] = (f[src+2]/255 - 0.5) / 0.5
					}
				}
			}
			b[k] = RecBatchItem{Index: i, Data: data[k*REC_H*w*3 : (k+1)*REC_H*w*3], W: w}
		}
		batches = append(batches, b)
		s = e
	}
	return batches
}

// RecBatchItem is one item in a batch.
type RecBatchItem struct {
	Index int
	Data  []float32
	W     int
}

// CTCDecode greedily decodes: argmax + collapse adjacent repeats + remove
// blank (0); score is the mean probability of selected tokens.
// chars is the full table ["blank", dictionary..., " "].
func CTCDecode(pred []float32, steps, classes int, chars []string) (string, float64) {
	if len(chars) < classes {
		classes = len(chars)
	}
	var sb []byte
	var sum, n float64
	last := -1
	for t := 0; t < steps; t++ {
		best, bi := float32(-1), 0
		row := pred[t*classes : (t+1)*classes]
		for c2, v := range row {
			if v > best {
				best, bi = v, c2
			}
		}
		if bi != last && bi != 0 {
			if bi < len(chars) {
				sb = append(sb, chars[bi]...)
			}
			sum += float64(best)
			n++
		}
		last = bi
	}
	return string(sb), func() float64 {
		if n == 0 {
			return 0
		}
		return sum / n
	}()
}
