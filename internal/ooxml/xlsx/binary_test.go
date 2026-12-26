package xlsx

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

func TestBinaryValues(t *testing.T) {
	for _, tc := range []struct {
		id   int
		b    []byte
		want string
	}{
		{2, little.AppendUint32(nil, 12345<<2|3), "123.45"},
		{2, little.AppendUint32(nil, uint32(math.Float64bits(1.5)>>32)), "1.5"},
		{6, []byte{2, 0, 0, 0, ' ', 0, 'A', 0}, " A"},
		{8, []byte{1, 0, 0, 0, 'Z', 0, 0, 0}, "Z"},
		{9, little.AppendUint64(nil, math.Float64bits(9.5)), "9.5"},
		{10, []byte{0}, "false"}, {11, []byte{7}, "#DIV/0!"},
		{0x3e, []byte{1, 1, 0, 0, 0, 'A', 0}, "A"},
	} {
		var c Cell
		if err := binaryValue(&c, tc.id, tc.b, nil, nil); err != nil || c.Text != tc.want {
			t.Errorf("record %d: %q (%v), want %q", tc.id, c.Text, err, tc.want)
		}
	}
	st := &Styles{Date1904: true, xfFmtIDs: []uint64{14}}
	st.indexFormats()
	var c Cell
	if err := binaryValue(&c, 2, []byte{6, 0, 0, 0}, nil, st); err != nil || c.Text != "1904-01-02" {
		t.Fatalf("1904 date: %+v %v", c, err)
	}
}

func TestBinaryRejectsInvalidData(t *testing.T) {
	visit := func(int, []byte) error { return nil }
	for _, b := range [][]byte{nil, {0x83, 1, 0}, {0x83, 1, 0x80}, {0x83, 1, 0xff, 0xff, 0xff, 0xff, 0}, {0x83, 1, 3, 0}, {0x83, 0x81, 0, 0}} {
		if records(t.Context(), b, 0x83, 0x84, visit) == nil {
			t.Errorf("accepted %x", b)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := records(ctx, []byte{0x83, 1, 0, 0x84, 1, 0}, 0x83, 0x84, visit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, id := range []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 0x3e} {
		if binaryValue(&Cell{}, id, nil, nil, nil) == nil {
			t.Errorf("accepted truncated cell %d", id)
		}
	}
	if _, _, err := wide([]byte{0xfe, 0xff, 0xff, 0xff}); err == nil {
		t.Fatal("oversized string")
	}
}

func TestBinarySparseLimit(t *testing.T) {
	// Two rows implied by one cell at B2; the projection needs four slots.
	data := []byte{0x81, 1, 0, 0x91, 1, 0, 0, 4, 1, 0, 0, 0, 4, 9, 1, 0, 0, 0, 0, 0, 0, 0, 1, 0x92, 1, 0, 0x82, 1, 0}
	pkg, err := ooxml.Open(buildXlsx(t, map[string]string{"sheet.bin": string(data)}), ooxml.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	entry := &SheetEntry{Path: "sheet.bin"}
	budget := 3
	if _, err := ReadBinarySheet(t.Context(), pkg, entry, nil, nil, &budget); err == nil {
		t.Fatal("ignored budget")
	}
	budget = 4
	sh, err := ReadBinarySheet(t.Context(), pkg, entry, nil, nil, &budget)
	if err != nil {
		t.Fatal(err)
	}
	if budget != 0 || len(sh.Rows) != 2 || sh.Rows[1].Cells[1].Text != "true" {
		t.Fatalf("bad projection: %+v", sh)
	}
}
