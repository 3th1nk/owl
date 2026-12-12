package pipeline

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// 识别与方向分类的参数(官方缺省)。
const (
	REC_C, REC_H, REC_W = 3, 48, 320
	REC_MAX_W           = 3200
	REC_BATCH           = 6
	CLS_W, CLS_H        = 160, 80
	CLS_BATCH           = 6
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
	var batches [][]RecBatchItem
	for s := 0; s < len(order); s += batchSize {
		e := s + batchSize
		if e > len(order) {
			e = len(order)
		}
		idxs := order[s:e]
		maxRatio := float64(REC_W) / float64(REC_H)
		for _, i := range idxs {
			if r := float64(imgs[i].W) / float64(imgs[i].H); r > maxRatio {
				maxRatio = r
			}
		}
		w := int(float64(REC_H) * maxRatio)
		if w > REC_MAX_W {
			w = REC_MAX_W
		}
		data := make([]float32, len(idxs)*REC_H*w*3)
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
					} // 补零(缺省 0)
				}
			}
		}
		b := make([]RecBatchItem, len(idxs))
		for k, i := range idxs {
			b[k] = RecBatchItem{Index: i, Data: data[k*REC_H*w*3 : (k+1)*REC_H*w*3], W: w}
		}
		batches = append(batches, b)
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
