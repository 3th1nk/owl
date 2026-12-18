package doc

import (
	"encoding/binary"
	"testing"
)

// buildSPA builds a 26-byte SPA item (lid + Rca + flags + cTxbx).
func buildSPA(lid, left, top, right, bottom int32, flags uint16) []byte {
	item := make([]byte, 26)
	binary.LittleEndian.PutUint32(item[0:], uint32(lid))
	binary.LittleEndian.PutUint32(item[4:], uint32(left))
	binary.LittleEndian.PutUint32(item[8:], uint32(top))
	binary.LittleEndian.PutUint32(item[12:], uint32(right))
	binary.LittleEndian.PutUint32(item[16:], uint32(bottom))
	binary.LittleEndian.PutUint16(item[20:], flags)
	return item
}

// TestSpaBoxOrigins verifies SPA rectangle origin resolution: page edges use
// rca directly; margin/column-first and page-top/paragraph-top approximate with
// the containing section's margins; empty rectangles produce no BBox.
func TestSpaBoxOrigins(t *testing.T) {
	secs := []sectionMargin{{cp: 0, left: 1134, top: 567}, {cp: 100, left: 2000, top: 800}}
	flags := func(bx, by int) uint16 { return uint16(bx<<1) | uint16(by<<3) }
	cases := []struct {
		name   string
		bx, by int
		cp     int
		want   Box
	}{
		{"page-edge", 1, 1, 0, Box{10, 5, 20, 15}},
		{"margin-first-section", 0, 0, 0, Box{66.7, 33.35, 76.7, 43.35}},
		{"column-para-second-section", 2, 2, 100, Box{110, 45, 120, 55}},
	}
	for _, tc := range cases {
		got := spaBox(buildSPA(1, 200, 100, 400, 300, flags(tc.bx, tc.by)), tc.cp, secs)
		if got == nil {
			t.Errorf("%s: want non-nil rect", tc.name)
			continue
		}
		near := func(a, b float64) bool {
			d := a - b
			return d > -1e-6 && d < 1e-6
		}
		if !near(got.X0, tc.want.X0) || !near(got.Y0, tc.want.Y0) ||
			!near(got.X1, tc.want.X1) || !near(got.Y1, tc.want.Y1) {
			t.Errorf("%s: got %+v, want %+v", tc.name, *got, tc.want)
		}
	}
	if got := spaBox(buildSPA(1, 200, 100, 200, 300, 0), 0, secs); got != nil {
		t.Errorf("empty rect should return nil: %+v", got)
	}
}
