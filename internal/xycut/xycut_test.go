package xycut

import (
	"math"
	"reflect"
	"testing"
)

func TestSortTwoColumnsWithFullWidthTitle(t *testing.T) {
	entries := []Entry{
		{BBox: [4]float64{0, 40, 80, 60}},     // 左栏 1
		{BBox: [4]float64{0, 80, 80, 100}},    // 左栏 2
		{BBox: [4]float64{120, 40, 200, 60}},  // 右栏 1
		{BBox: [4]float64{120, 80, 200, 100}}, // 右栏 2
		{BBox: [4]float64{0, 0, 200, 20}},     // 跨栏标题
	}
	got := Sort(entries)
	want := []int{4, 0, 1, 2, 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("两栏排序 = %v, 期望 %v", got, want)
	}
}

func TestSortSingleColumnRows(t *testing.T) {
	entries := []Entry{
		{BBox: [4]float64{10, 80, 100, 100}},
		{BBox: [4]float64{10, 0, 60, 20}},
		{BBox: [4]float64{10, 40, 100, 60}},
	}
	got := Sort(entries)
	want := []int{1, 2, 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("单栏排序 = %v, 期望 %v", got, want)
	}
}

func TestSortInvalidEntriesTrailing(t *testing.T) {
	entries := []Entry{
		{BBox: [4]float64{0, math.NaN(), 10, 10}},
		{BBox: [4]float64{10, 20, 50, 30}},
		{BBox: [4]float64{10, 0, 50, 10}},
		{BBox: [4]float64{10, 0, 10, 10}}, // 退化宽度
	}
	got := Sort(entries)
	want := []int{2, 1, 0, 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("无效条目排序 = %v, 期望 %v", got, want)
	}
}

func TestSortRowWiseWithinColumn(t *testing.T) {
	// 两栏多行：左栏两行、右栏两行，同栏内从上到下。
	entries := []Entry{
		{BBox: [4]float64{110, 60, 200, 80}},
		{BBox: [4]float64{0, 60, 90, 80}},
		{BBox: [4]float64{110, 10, 200, 30}},
		{BBox: [4]float64{0, 10, 90, 30}},
	}
	got := Sort(entries)
	want := []int{3, 1, 2, 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("两栏多行排序 = %v, 期望 %v", got, want)
	}
}
