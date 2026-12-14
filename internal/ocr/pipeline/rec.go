package pipeline

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// 识别与方向分类的参数(官方缺省)。
const (
	REC_C, REC_H, REC_W = 3, 48, 320

	// recWidthBucket 为 rec 输入宽度的量化粒度（recCache 每桶一个编译实例）。
	recWidthBucket = 256

	// recWidthBudget 为单批「宽度×条数」预算，界住 rec 中间激活峰值
	// （峰值 ≈ 预算 × REC_H × 最大通道数 × 4B）。
	recWidthBudget = 4800
	REC_MAX_W      = 3200
	REC_BATCH      = 6
	CLS_W, CLS_H   = 160, 80
	CLS_BATCH      = 6
)

// ClsPreprocess 方向分类前处理:拉伸到 80×160 + ImageNet 归一化(NHWC)。
// 语义对齐 ResizeImage(160,80) + NormalizeImage(scale=1/255, ImageNet)。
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

// RecLine 为一个待识别文本行。
type RecLine struct {
	Img   *imops.Image
	Width int
}

// RecBatch 组织识别批:按宽升序排序后逐批切分;批内按最大宽高比统一宽度
// (右侧补零)。返回每批的输入数据与批内行索引(按原顺序恢复用)。
// 语义对齐 rec_predictor(process)+ OCRReisizeNormImg.resize_norm_img。
// recBatchWidth 按最大宽高比算批统一宽度（64 量化、封顶 REC_MAX_W）。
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
	// 批切分受双重约束：批内条数 ≤ batchSize，批宽 × 条数 ≤ recWidthBudget
	// ——rec 中间激活张量与批宽×条数成正比（宽行大批在报纸类密排页上单层
	// 中间张量达 GB 级），预算约束把激活峰值压到常量级；批内按最大宽高比
	// 统一宽度右侧补零，CTC 语义不变。宽度按 64 量化分桶：recCache 以宽度
	// 为键缓存编译实例（含权重副本），连续宽度会让密排页膨胀到数百实例。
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

// RecBatchItem 为批内一项。
type RecBatchItem struct {
	Index int
	Data  []float32
	W     int
}

// CTCDecode 贪心解码:argmax + 去相邻重复 + 去 blank(0),分数取选中概率均值。
// chars 为 ["blank", 字典…, " "] 全表。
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
