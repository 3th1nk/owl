package pipeline_test

import (
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

func lineImg(w, h int) *imops.Image {
	return &imops.Image{W: w, H: h, RGB: make([]uint8, w*h*3)}
}

func TestPlanRecBatchesBudget(t *testing.T) {
	tests := []struct {
		name      string
		widths    []int
		batchSize int
		want      []pipeline.RecBatchGroup
	}{
		{
			name:   "six 512 fit",
			widths: []int{512, 512, 512, 512, 512, 512},
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2, 3, 4, 5}, W: 512},
			},
		},
		{
			name:   "rejected candidate does not widen current batch",
			widths: []int{512, 512, 512, 512, 512, 1024},
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2, 3, 4}, W: 512},
				{Indices: []int{5}, W: 1024},
			},
		},
		{
			name:   "near budget accepted",
			widths: []int{768, 768, 768, 768, 768, 768},
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2, 3, 4, 5}, W: 768},
			},
		},
		{
			name:   "budget cap splits wide lines",
			widths: []int{1536, 1536, 1536, 1536, 1536, 1536},
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2}, W: 1536},
				{Indices: []int{3, 4, 5}, W: 1536},
			},
		},
		{
			name:   "capped wide lines are batched singly",
			widths: []int{3200, 3200},
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0}, W: 3328},
				{Indices: []int{1}, W: 3328},
			},
		},
		{
			name:      "batch size limit",
			widths:    []int{512, 512, 512, 512, 512, 512, 512},
			batchSize: 3,
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2}, W: 512},
				{Indices: []int{3, 4, 5}, W: 512},
				{Indices: []int{6}, W: 512},
			},
		},
		{
			name:      "default batch size",
			widths:    []int{512, 512, 512, 512, 512, 512, 512},
			batchSize: 0,
			want: []pipeline.RecBatchGroup{
				{Indices: []int{0, 1, 2, 3, 4, 5}, W: 512},
				{Indices: []int{6}, W: 512},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			imgs := make([]*imops.Image, len(tt.widths))
			for i, w := range tt.widths {
				imgs[i] = lineImg(w, 48)
			}
			got := pipeline.PlanRecBatches(imgs, tt.batchSize)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d groups %+v, want %d", len(got), got, len(tt.want))
			}
			for i := range got {
				if got[i].W != tt.want[i].W || !equalInts(got[i].Indices, tt.want[i].Indices) {
					t.Errorf("group %d = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPlanRecBatchesInvariants(t *testing.T) {
	widthSets := [][]int{
		{100, 300, 512, 1024, 2048, 3200},
		{512, 512, 1024, 1024, 1024, 1536, 1536, 1536, 3072, 3200},
		{640, 640, 896, 896, 1152, 1792, 2560, 2560},
	}
	for _, widths := range widthSets {
		imgs := make([]*imops.Image, len(widths))
		for i, w := range widths {
			imgs[i] = lineImg(w, 48)
		}
		var total int
		for _, g := range pipeline.PlanRecBatches(imgs, 6) {
			if len(g.Indices) == 0 || len(g.Indices) > 6 {
				t.Fatalf("widths %v: group len %d out of range", widths, len(g.Indices))
			}
			if g.W%256 != 0 {
				t.Errorf("widths %v: group width %d not bucket-aligned", widths, g.W)
			}
			if len(g.Indices)*g.W > 4800 {
				t.Errorf("widths %v: group of %d x %d exceeds recWidthBudget", widths, len(g.Indices), g.W)
			}
			for _, i := range g.Indices {
				if i < 0 || i >= len(imgs) {
					t.Fatalf("widths %v: bad index %d", widths, i)
				}
			}
			total += len(g.Indices)
			data := pipeline.RecBatchData(imgs, g)
			if len(data) != len(g.Indices)*pipeline.REC_H*g.W*3 {
				t.Errorf("widths %v: data len %d, want %d", widths, len(data), len(g.Indices)*pipeline.REC_H*g.W*3)
			}
		}
		if total != len(imgs) {
			t.Errorf("widths %v: %d indices assigned, want %d", widths, total, len(imgs))
		}
	}
}

func TestRecBatchDataLayout(t *testing.T) {
	// Input order is reversed relative to ascending width: index 1 (512) must be
	// materialized first, index 0 (1024) second, in one 1024-wide batch.
	imgA := &imops.Image{W: 512, H: 48, RGB: make([]uint8, 512*48*3)}
	imgB := &imops.Image{W: 1024, H: 48, RGB: make([]uint8, 1024*48*3)}
	for i := 0; i < 512*48; i++ {
		imgA.RGB[i*3] = 255 // red
	}
	for i := 0; i < 1024*48; i++ {
		imgB.RGB[i*3+1] = 255 // green
	}
	groups := pipeline.PlanRecBatches([]*imops.Image{imgB, imgA}, 6)
	if len(groups) != 1 || groups[0].W != 1024 || !equalInts(groups[0].Indices, []int{1, 0}) {
		t.Fatalf("unexpected plan: %+v", groups)
	}
	data := pipeline.RecBatchData([]*imops.Image{imgB, imgA}, groups[0])
	if len(data) != 2*48*1024*3 {
		t.Fatalf("data len %d, want %d", len(data), 2*48*1024*3)
	}
	// Item 0 = imgA (red), resized to 512 and right-padded with zeros to 1024.
	for _, x := range []int{0, 319, 511} {
		o := x * 3 // y=0
		if data[o] != 1 || data[o+1] != -1 || data[o+2] != -1 {
			t.Fatalf("item 0 pixel x=%d = %v, want [1 -1 -1]", x, data[o:o+3])
		}
	}
	for _, x := range []int{512, 700, 1023} {
		o := x * 3
		if data[o] != 0 || data[o+1] != 0 || data[o+2] != 0 {
			t.Fatalf("item 0 padding x=%d = %v, want zeros", x, data[o:o+3])
		}
	}
	// Item 1 = imgB (green), fills the full 1024-wide row.
	base := 48 * 1024 * 3
	for _, x := range []int{0, 1023} {
		o := base + x*3
		if data[o] != -1 || data[o+1] != 1 || data[o+2] != -1 {
			t.Fatalf("item 1 pixel x=%d = %v, want [-1 1 -1]", x, data[o:o+3])
		}
	}
}

func TestFillRecBatchDataDirtyDestination(t *testing.T) {
	imgA := &imops.Image{W: 320, H: 48, RGB: make([]uint8, 320*48*3)}
	imgB := &imops.Image{W: 1024, H: 48, RGB: make([]uint8, 1024*48*3)}
	for i := range imgA.RGB {
		imgA.RGB[i] = uint8(i % 251)
	}
	for i := range imgB.RGB {
		imgB.RGB[i] = uint8((i * 7) % 251)
	}
	imgs := []*imops.Image{imgB, imgA}
	groups := pipeline.PlanRecBatches(imgs, 6)
	if len(groups) != 1 {
		t.Fatalf("unexpected plan: %+v", groups)
	}
	want := pipeline.RecBatchData(imgs, groups[0])
	dst := make([]float32, len(want))
	for i := range dst {
		dst[i] = 42
	}
	pipeline.FillRecBatchData(dst, imgs, groups[0])
	for i := range want {
		if dst[i] != want[i] {
			t.Fatalf("dirty destination differs at %d: got %v, want %v", i, dst[i], want[i])
		}
	}
	// The 320-wide line's padding past column 320..511 is zero after clearing.
	if got := dst[(48-1)*1024*3+330*3]; got != 0 {
		t.Fatalf("padding not zero: %v", got)
	}
}

func TestClsPreprocessLayout(t *testing.T) {
	imA := &imops.Image{W: 30, H: 60, RGB: make([]uint8, 30*60*3)}
	imB := &imops.Image{W: 50, H: 40, RGB: make([]uint8, 50*40*3)}
	for i := range imA.RGB {
		imA.RGB[i] = 200
	}
	for i := range imB.RGB {
		imB.RGB[i] = 100
	}
	data := pipeline.ClsPreprocess([]*imops.Image{imA, imB})
	if len(data) != 2*pipeline.CLS_H*pipeline.CLS_W*3 {
		t.Fatalf("len %d, want %d", len(data), 2*pipeline.CLS_H*pipeline.CLS_W*3)
	}
	wantA := (float32(200)/255 - pipeline.DET_MEAN[0]) / pipeline.DET_STD[0]
	wantB := (float32(100)/255 - pipeline.DET_MEAN[0]) / pipeline.DET_STD[0]
	offB := pipeline.CLS_H * pipeline.CLS_W * 3
	for _, x := range []int{0, 1, pipeline.CLS_W - 1} {
		o := (pipeline.CLS_H/2*pipeline.CLS_W + x) * 3
		if data[o] != wantA {
			t.Fatalf("imgA ch0 = %v, want %v", data[o], wantA)
		}
		if data[offB+o] != wantB {
			t.Fatalf("imgB ch0 = %v, want %v", data[offB+o], wantB)
		}
	}
}

func TestRecBatchDataPaddingToBucket(t *testing.T) {
	// A 320-wide line has a 320-wide content area, but the batch tensor width is
	// the 512 bucket: columns right of the content are zero padding.
	im := &imops.Image{W: 320, H: 48, RGB: make([]uint8, 320*48*3)}
	for i := 0; i < 320*48; i++ {
		im.RGB[i*3] = 255
	}
	groups := pipeline.PlanRecBatches([]*imops.Image{im}, 6)
	if len(groups) != 1 || groups[0].W != 512 {
		t.Fatalf("unexpected plan: %+v", groups)
	}
	data := pipeline.RecBatchData([]*imops.Image{im}, groups[0])
	if len(data) != 48*512*3 {
		t.Fatalf("data len %d, want %d", len(data), 48*512*3)
	}
	if data[0] != 1 || data[1] != -1 || data[2] != -1 {
		t.Fatalf("content pixel = %v, want [1 -1 -1]", data[:3])
	}
	o := 511 * 3
	if data[o] != 0 || data[o+1] != 0 || data[o+2] != 0 {
		t.Fatalf("padding pixel = %v, want zeros", data[o:o+3])
	}
}
