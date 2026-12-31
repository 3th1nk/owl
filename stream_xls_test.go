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

func collectStreamXLS(t *testing.T, name string, raw []byte, opts ...Option) []XLSRow {
	t.Helper()
	var rows []XLSRow
	err := StreamXLS(t.Context(), NewSource(name, bytes.NewReader(raw)), func(r XLSRow) error {
		rows = append(rows, r)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamXLS(%s): %v", name, err)
	}
	return rows
}

func xlsFullRows(doc *Document) map[string]map[int][]Cell {
	out := map[string]map[int][]Cell{}
	root := doc.Node(doc.Root)
	for _, gid := range root.Children {
		g := doc.Node(gid)
		if g == nil || g.Group == nil || g.Group.Kind != GroupSheet {
			continue
		}
		rows := map[int][]Cell{}
		for _, cid := range g.Children {
			n := doc.Node(cid)
			if n == nil || n.Type != LabelTable || n.Table == nil {
				continue
			}
			if n.Attrs != nil && n.Attrs["xls.part"] == "chart" {
				continue
			}
			for i, row := range n.Table.Cells {
				trimmed := trimTrailingEmptyCells(row)
				if len(trimmed) > 0 {
					rows[i+1] = trimmed
				}
			}
			break
		}
		out[g.Group.Label] = rows
	}
	return out
}

func compareXLSStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	fullRows := xlsFullRows(full)
	rows := collectStreamXLS(t, name, raw, opts...)
	streamRows := map[string]map[int][]Cell{}
	lastSheet, lastRow := "", 0
	for _, r := range rows {
		if r.Sheet != lastSheet {
			lastSheet, lastRow = r.Sheet, 0
		}
		if r.Row <= lastRow {
			t.Errorf("%s sheet %s: row order %d after %d", name, r.Sheet, r.Row, lastRow)
		}
		lastRow = r.Row
		if streamRows[r.Sheet] == nil {
			streamRows[r.Sheet] = map[int][]Cell{}
		}
		streamRows[r.Sheet][r.Row] = r.Cells
	}
	for sheet, frows := range fullRows {
		srows := streamRows[sheet]
		if len(frows) != len(srows) {
			t.Errorf("%s sheet %s: non-empty rows full=%d stream=%d", name, sheet, len(frows), len(srows))
			continue
		}
		for rowNo, fcells := range frows {
			scells, ok := srows[rowNo]
			if !ok {
				t.Errorf("%s sheet %s row %d missing from stream", name, sheet, rowNo)
				continue
			}
			if !reflect.DeepEqual(fcells, scells) {
				t.Errorf("%s sheet %s row %d mismatch:\n full=%+v\nstream=%+v", name, sheet, rowNo, fcells, scells)
				break
			}
		}
	}
	for sheet := range streamRows {
		if len(fullRows[sheet]) == 0 {
			t.Errorf("%s: stream emitted rows for sheet %q not present in Parse", name, sheet)
		}
	}
}

func TestStreamXLSMatchesParse(t *testing.T) {
	files, _ := filepath.Glob("testdata/xls/*.xls")
	if len(files) == 0 {
		t.Skip("no XLS fixtures present")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareXLSStreamToParse(t, filepath.Base(path), raw)
	}
	enc, err := os.ReadFile("internal/xls/testdata/rc4cryptoapi_password.xls")
	if err != nil {
		t.Fatal(err)
	}
	compareXLSStreamToParse(t, "rc4cryptoapi_password.xls", enc, WithPassword(legacyPassword))
}

func TestStreamXLSCallbackAndErrors(t *testing.T) {
	raw, err := os.ReadFile("testdata/xls/sample-xls.xls")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	stop := errors.New("stop after first row")
	calls := 0
	err = StreamXLS(t.Context(), NewSource("book.xls", bytes.NewReader(raw)), func(XLSRow) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 row", err, calls)
	}
	if err := StreamXLS(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(XLSRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-XLS error = %v, want ErrUnsupported", err)
	}
	if err := StreamXLS(t.Context(), NewSource("x.xls", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamXLS(t.Context(), nil, func(XLSRow) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamXLS(ctx, NewSource("book.xls", bytes.NewReader(raw)), func(XLSRow) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamXLS(ctx2, NewSource("book.xls", bytes.NewReader(raw)), func(XLSRow) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 row", err, calls)
	}
	enc, err := os.ReadFile("internal/xls/testdata/rc4cryptoapi_password.xls")
	if err != nil {
		t.Fatal(err)
	}
	if err := StreamXLS(t.Context(), NewSource("enc.xls", bytes.NewReader(enc)), func(XLSRow) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("encrypted XLS without password = %v, want ErrPasswordRequired", err)
	}
	if err := StreamXLS(t.Context(), NewSource("enc.xls", bytes.NewReader(enc)), func(XLSRow) error { return nil }, WithPassword("wrong")); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("encrypted XLS wrong password = %v, want ErrPasswordRequired", err)
	}
}
