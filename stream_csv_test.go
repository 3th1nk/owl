package owl

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func collectDelimited(t *testing.T, stream func(context.Context, *Source, func(CSVRow) error, ...Option) error, name string, raw []byte) []CSVRow {
	t.Helper()
	var rows []CSVRow
	err := stream(t.Context(), NewSource(name, bytes.NewReader(raw)), func(r CSVRow) error {
		rows = append(rows, r)
		return nil
	})
	if err != nil {
		t.Fatalf("stream %s: %v", name, err)
	}
	return rows
}

func compareDelimitedToParse(t *testing.T, stream func(context.Context, *Source, func(CSVRow) error, ...Option) error, name string, raw []byte) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	tables := Tables(full)
	if len(tables) != 1 {
		t.Fatalf("%s: parse tables = %d, want 1", name, len(tables))
	}
	rows := collectDelimited(t, stream, name, raw)
	if len(rows) != len(tables[0].Cells) {
		t.Fatalf("%s: stream rows = %d, parse rows = %d", name, len(rows), len(tables[0].Cells))
	}
	for i, r := range rows {
		if r.Row != i+1 {
			t.Errorf("%s: row %d has Row=%d", name, i, r.Row)
		}
		fullRow := tables[0].Cells[i]
		// Parse pads rows to max width; streaming does not.
		for len(fullRow) > 0 && fullRow[len(fullRow)-1].Text == "" {
			fullRow = fullRow[:len(fullRow)-1]
		}
		if len(fullRow) < len(r.Cells) {
			t.Fatalf("%s row %d: stream cells %v wider than parse %v", name, i+1, r.Cells, fullRow)
		}
		for j, cell := range r.Cells {
			if fullRow[j].Text != cell {
				t.Errorf("%s row %d cell %d = %q, parse = %q", name, i+1, j, cell, fullRow[j].Text)
			}
		}
		for j := len(r.Cells); j < len(fullRow); j++ {
			if fullRow[j].Text != "" {
				t.Errorf("%s row %d missing stream cell %d = %q", name, i+1, j, fullRow[j].Text)
			}
		}
	}
}

func TestStreamCSVMatchesParse(t *testing.T) {
	csvData := []byte("name,amount,note\n\"Smith, Ann\",12.50,\"line one\nline two\"\nBob,3\n\n\"\",7,plain\n")
	tsvData := []byte("name\tamount\tnote\nAnn\t12.50\thello\nBob\t3\n")
	compareDelimitedToParse(t, StreamCSV, "data.csv", csvData)
	compareDelimitedToParse(t, StreamTSV, "data.tsv", tsvData)
}

func TestStreamCSVCallbackAndErrors(t *testing.T) {
	raw := []byte("a,b\n1,2\n3,4\n")
	stop := errors.New("stop after first record")
	calls := 0
	err := StreamCSV(t.Context(), NewSource("x.csv", bytes.NewReader(raw)), func(CSVRow) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 record", err, calls)
	}
	if err := StreamCSV(t.Context(), NewSource("x.tsv", bytes.NewReader(raw)), func(CSVRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("CSV on TSV error = %v, want ErrUnsupported", err)
	}
	if err := StreamTSV(t.Context(), NewSource("x.csv", bytes.NewReader(raw)), func(CSVRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("TSV on CSV error = %v, want ErrUnsupported", err)
	}
	if err := StreamCSV(t.Context(), NewSource("x.txt", bytes.NewReader(raw)), func(CSVRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-delimited error = %v, want ErrUnsupported", err)
	}
	if err := StreamCSV(t.Context(), NewSource("x.csv", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamCSV(t.Context(), nil, func(CSVRow) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	if err := StreamCSV(t.Context(), NewSource("empty.csv", bytes.NewReader(nil)), func(CSVRow) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("empty input error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamCSV(ctx, NewSource("x.csv", bytes.NewReader(raw)), func(CSVRow) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamCSV(ctx2, NewSource("x.csv", bytes.NewReader(raw)), func(CSVRow) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 record", err, calls)
	}
	// Ragged rows keep their actual field counts (no trailing padding).
	rows := collectDelimited(t, StreamCSV, "x.csv", raw)
	want := []CSVRow{{Row: 1, Cells: []string{"a", "b"}}, {Row: 2, Cells: []string{"1", "2"}}, {Row: 3, Cells: []string{"3", "4"}}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v, want %+v", rows, want)
	}
}
