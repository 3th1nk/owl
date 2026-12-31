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
// ImageNet normalization (NHWC). Semantics aligned with ResizeImage(160,80) +
// NormalizeImage(scale=1/255, ImageNet).
func ClsPreprocess(imgs []*imops.Image) []float32 {
	bh := len(imgs) * CLS_H
	data := make([]float32, bh*CLS_W*3)
	for i, im := range imgs {
		oy := i * CLS_H * CLS_W * 3
		item := data[oy : oy+CLS_H*CLS_W*3]
		imops.ResizeF32Into(im, item, CLS_W, CLS_W, CLS_H)
		for p := 0; p < len(item); p += 3 {
			item[p] = (item[p]/255 - float32(DET_MEAN[0])) / float32(DET_STD[0])
			item[p+1] = (item[p+1]/255 - float32(DET_MEAN[1])) / float32(DET_STD[1])
			item[p+2] = (item[p+2]/255 - float32(DET_MEAN[2])) / float32(DET_STD[2])
		}
	}
	return data
}

// RecLine is one text line to recognize.
type RecLine struct {
	Img   *imops.Image
	Width int
}

// recBatchWidth computes the batch tensor width from max aspect ratio: the
// effective content width is capped at REC_MAX_W, then rounded up to a
// recWidthBucket multiple (so the tensor width can exceed REC_MAX_W up to the
// next bucket, e.g. 3200 -> 3328).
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

// RecBatchGroup is one recognition batch plan: source line indices in batch
// order plus the unified input width W. It carries no pixel data; RecBatchData
// materializes the normalized input for one group on demand.
type RecBatchGroup struct {
	Indices []int
	W       int
}

// PlanRecBatches sorts lines by ascending width and splits them into batches
// for recognition: at most batchSize lines per batch, and width * count <=
// recWidthBudget using the recBatchWidth-quantized tensor width. A candidate
// line is accepted only when the batch including it (and any width growth it
// causes) fits the budget; a rejected candidate neither changes the current
// batch width nor joins it. The first line of a batch is always accepted.
// Semantics of the input normalization align with
// rec_predictor(process) + OCRReisizeNormImg.resize_norm_img.
func PlanRecBatches(imgs []*imops.Image, batchSize int) []RecBatchGroup {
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
	// batch tensor width * count <= recWidthBudget -- rec intermediate
	// activation tensors are proportional to width * count (large batches of
	// wide lines on dense newspaper pages reach GB-scale single-layer
	// intermediates); the budget keeps activation peaks constant-order. Within
	// a batch, width is unified by max aspect ratio with right zero padding;
	// CTC semantics are unchanged. Width is quantized into recWidthBucket-wide
	// buckets: recCache caches compiled instances by width (including weight
	// copies), so continuous widths would inflate dense pages to hundreds of
	// instances.
	var groups []RecBatchGroup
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
			ratio := float64(imgs[i].W) / float64(imgs[i].H)
			candRatio := maxRatio
			if ratio > candRatio {
				candRatio = ratio
			}
			if (len(idxs)+1)*recBatchWidth(candRatio) > recWidthBudget {
				break
			}
			maxRatio = candRatio
			idxs = append(idxs, i)
			e++
		}
		groups = append(groups, RecBatchGroup{Indices: idxs, W: recBatchWidth(maxRatio)})
		s = e
	}
	return groups
}

// RecBatchData materializes one batch's normalized NHWC float32 input into a
// new slice (len = len(group.Indices)*REC_H*group.W*3).
func RecBatchData(imgs []*imops.Image, group RecBatchGroup) []float32 {
	data := make([]float32, len(group.Indices)*REC_H*group.W*3)
	FillRecBatchData(data, imgs, group)
	return data
}

// FillRecBatchData materializes one batch's normalized NHWC float32 input into
// dst (len must be len(group.Indices)*REC_H*group.W*3): each line is resized
// to REC_H directly into the destination, normalized, and right-padded with
// zeros to group.W.
func FillRecBatchData(dst []float32, imgs []*imops.Image, group RecBatchGroup) {
	w := group.W
	clear(dst)
	for k, i := range group.Indices {
		im := imgs[i]
		ratio := float64(im.W) / float64(im.H)
		resizedW := int(math.Ceil(float64(REC_H) * ratio))
		if resizedW > w {
			resizedW = w
		}
		item := dst[k*REC_H*w*3 : (k+1)*REC_H*w*3]
		imops.ResizeF32Into(im, item, w, resizedW, REC_H)
		for y := 0; y < REC_H; y++ {
			row := item[y*w*3 : (y*w+resizedW)*3]
			for p := 0; p < len(row); p += 3 {
				row[p] = (row[p]/255 - 0.5) / 0.5
				row[p+1] = (row[p+1]/255 - 0.5) / 0.5
				row[p+2] = (row[p+2]/255 - 0.5) / 0.5
			}
		}
	}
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
