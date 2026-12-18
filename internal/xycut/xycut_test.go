package xycut

import (
	"math"
	"reflect"
	"testing"
)

func TestSortTwoColumnsWithFullWidthTitle(t *testing.T) {
	entries := []Entry{
		{BBox: [4]float64{0, 40, 80, 60}},     // left column 1
		{BBox: [4]float64{0, 80, 80, 100}},    // left column 2
		{BBox: [4]float64{120, 40, 200, 60}},  // right column 1
		{BBox: [4]float64{120, 80, 200, 100}}, // right column 2
		{BBox: [4]float64{0, 0, 200, 20}},     // spanning title
	}
	got := Sort(entries)
	want := []int{4, 0, 1, 2, 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("two-column order = %v, want %v", got, want)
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
		t.Errorf("single-column order = %v, want %v", got, want)
	}
}

func TestSortInvalidEntriesTrailing(t *testing.T) {
	entries := []Entry{
		{BBox: [4]float64{0, math.NaN(), 10, 10}},
		{BBox: [4]float64{10, 20, 50, 30}},
		{BBox: [4]float64{10, 0, 50, 10}},
		{BBox: [4]float64{10, 0, 10, 10}}, // degenerate width
	}
	got := Sort(entries)
	want := []int{2, 1, 0, 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("invalid entry order = %v, want %v", got, want)
	}
}

func TestSortRowWiseWithinColumn(t *testing.T) {
	// Two columns with multiple rows: two rows on the left, two on the right,
	// top to bottom within each column.
	entries := []Entry{
		{BBox: [4]float64{110, 60, 200, 80}},
		{BBox: [4]float64{0, 60, 90, 80}},
		{BBox: [4]float64{110, 10, 200, 30}},
		{BBox: [4]float64{0, 10, 90, 30}},
	}
	got := Sort(entries)
	want := []int{3, 1, 2, 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("multi-row two-column order = %v, want %v", got, want)
	}
}
