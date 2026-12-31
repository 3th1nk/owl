package owl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func trimTrailingEmptyCells(row []Cell) []Cell {
	for len(row) > 0 && reflect.DeepEqual(row[len(row)-1], Cell{}) {
		row = row[:len(row)-1]
	}
	return row
}

func fullSheetRows(doc *Document) map[string][][]Cell {
	out := map[string][][]Cell{}
	root := doc.Node(doc.Root)
	for _, gid := range root.Children {
		g := doc.Node(gid)
		if g == nil || g.Group == nil || g.Group.Kind != GroupSheet {
			continue
		}
		for _, cid := range g.Children {
			n := doc.Node(cid)
			if n != nil && n.Type == LabelTable && n.Table != nil {
				out[g.Group.Label] = n.Table.Cells
			}
		}
	}
	return out
}

func compareStreamedToFull(t *testing.T, name string, raw []byte) {
	t.Helper()
	doc := parseSourceBytes(t, name, raw)
	full := fullSheetRows(doc)
	streamed := map[string][][]Cell{}
	var order []string
	err := StreamXLSX(context.Background(), NewSource(name, bytes.NewReader(raw)), func(r XLSXRow) error {
		if _, ok := streamed[r.Sheet]; !ok {
			order = append(order, r.Sheet)
		}
		// Map worksheet row numbers back to dense sequence by appending; the
		// full parse drops empty rows exactly as the stream does.
		streamed[r.Sheet] = append(streamed[r.Sheet], r.Cells)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamXLSX(%s): %v", name, err)
	}
	if len(full) != len(streamed) {
		t.Fatalf("%s: sheets full=%d stream=%d", name, len(full), len(streamed))
	}
	for sheet, frows := range full {
		srows := streamed[sheet]
		if len(frows) != len(srows) {
			t.Errorf("%s sheet %s: rows full=%d stream=%d", name, sheet, len(frows), len(srows))
			continue
		}
		for i := range frows {
			f := trimTrailingEmptyCells(frows[i])
			s := trimTrailingEmptyCells(srows[i])
			if !reflect.DeepEqual(f, s) {
				t.Errorf("%s sheet %s row %d mismatch:\n full=%+v\nstream=%+v", name, sheet, i, f, s)
				break
			}
		}
	}
}

func TestStreamXLSXMatchesParse(t *testing.T) {
	compareStreamedToFull(t, "sales.xlsx", buildTestXlsx(t))
	files, _ := filepath.Glob("testdata/xlsx/*.xlsx")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareStreamedToFull(t, filepath.Base(path), raw)
	}
}

func TestStreamXLSXCallbackAndErrors(t *testing.T) {
	raw := buildTestXlsx(t)
	stop := errors.New("stop after first row")
	rows := 0
	err := StreamXLSX(context.Background(), NewSource("sales.xlsx", bytes.NewReader(raw)), func(r XLSXRow) error {
		rows++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("callback error = %v, want stop error preserved", err)
	}
	if rows != 1 {
		t.Fatalf("callback calls = %d, want 1", rows)
	}
	if err := StreamXLSX(context.Background(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(XLSXRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-XLSX error = %v, want ErrUnsupported", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := StreamXLSX(ctx, NewSource("sales.xlsx", bytes.NewReader(raw)), func(XLSXRow) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v, want context.Canceled", err)
	}
}
