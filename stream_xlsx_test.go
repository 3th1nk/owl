package owl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func compareStreamedToFull(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	full := fullSheetRows(doc)
	streamed := map[string][][]Cell{}
	var order []string
	err = StreamXLSX(context.Background(), NewSource(name, bytes.NewReader(raw)), func(r XLSXRow) error {
		if _, ok := streamed[r.Sheet]; !ok {
			order = append(order, r.Sheet)
		}
		// Map worksheet row numbers back to dense sequence by appending; the
		// full parse drops empty rows exactly as the stream does.
		streamed[r.Sheet] = append(streamed[r.Sheet], r.Cells)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamXLSX(%s): %v", name, err)
	}
	nonEmpty := 0
	for _, frows := range full {
		if len(frows) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty != len(streamed) {
		t.Fatalf("%s: non-empty sheets full=%d stream=%d", name, nonEmpty, len(streamed))
	}
	for sheet, frows := range full {
		if len(frows) == 0 {
			continue // streaming has no sheet-start marker: empty sheets emit no rows
		}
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
	xlsbFiles, _ := filepath.Glob("testdata/xlsb/*.xlsb")
	for _, path := range xlsbFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var opts []Option
		if strings.Contains(filepath.Base(path), "protected") {
			opts = append(opts, WithPassword("tika"))
		}
		compareStreamedToFull(t, filepath.Base(path), raw, opts...)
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

	// XLSB: callback stop error preserved, cancellation propagated, password gate.
	xlsb, err := os.ReadFile("testdata/xlsb/sample-sales.xlsb")
	if err != nil {
		t.Fatal(err)
	}
	rows = 0
	err = StreamXLSX(context.Background(), NewSource("sample-sales.xlsb", bytes.NewReader(xlsb)), func(XLSXRow) error {
		rows++
		return stop
	})
	if !errors.Is(err, stop) || rows != 1 {
		t.Fatalf("XLSB callback error = %v rows=%d, want stop preserved after 1 row", err, rows)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if err := StreamXLSX(ctx2, NewSource("sample-sales.xlsb", bytes.NewReader(xlsb)), func(XLSXRow) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("XLSB canceled error = %v, want context.Canceled", err)
	}
	protected, err := os.ReadFile("testdata/xlsb/poi-protected_passtika.xlsb")
	if err != nil {
		t.Fatal(err)
	}
	if err := StreamXLSX(context.Background(), NewSource("protected.xlsb", bytes.NewReader(protected)), func(XLSXRow) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("protected XLSB error = %v, want ErrPasswordRequired", err)
	}
	got := 0
	if err := StreamXLSX(context.Background(), NewSource("protected.xlsb", bytes.NewReader(protected)), func(XLSXRow) error {
		got++
		return nil
	}, WithPassword("tika")); err != nil || got == 0 {
		t.Fatalf("protected XLSB with password: err=%v rows=%d", err, got)
	}
}
