package owl

// Incremental delimited-table streaming: reads CSV or TSV records one at a
// time without building the padded IR table (Parse pads short rows to the
// maximum column count and marks the first row as a header). Input bytes are
// still read in full (Source contract).

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"

	"github.com/3th1nk/owl/internal/detect"
)

// CSVRow is one record emitted by StreamCSV / StreamTSV: the 1-based record
// number and its field values in column order (not padded to a table-wide
// width; the first record is not marked as a header).
type CSVRow struct {
	Row   int      `json:"row"`
	Cells []string `json:"cells"`
}

// StreamCSV reads a CSV input record by record, calling yield for each record
// in order. Returning a non-nil error from yield stops the stream and is
// returned unchanged. Only CSV input is supported; other formats return
// ErrUnsupported. Empty input returns ErrEmptySource. Fields keep the
// encoding/csv parsing rules of Parse (variable field counts allowed, quoted
// fields and embedded newlines supported).
func StreamCSV(ctx context.Context, src *Source, yield func(CSVRow) error, opts ...Option) error {
	return streamDelimited(ctx, src, yield, ',')
}

// StreamTSV reads a TSV input record by record (tab-delimited); behavior
// matches StreamCSV.
func StreamTSV(ctx context.Context, src *Source, yield func(CSVRow) error, opts ...Option) error {
	return streamDelimited(ctx, src, yield, '\t')
}

func streamDelimited(ctx context.Context, src *Source, yield func(CSVRow) error, comma rune) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: stream delimited: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	want := FormatCSV
	if comma == '\t' {
		want = FormatTSV
	}
	if Format(detect.Sniff(src.Name, data)) != want {
		return fmt.Errorf("%w: stream supports %s input only", ErrUnsupported, want)
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = comma
	r.FieldsPerRecord = -1
	rowNum := 0
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rowNum++
		if err := yield(CSVRow{Row: rowNum, Cells: rec}); err != nil {
			return err
		}
	}
	if rowNum == 0 {
		return ErrEmptySource
	}
	return nil
}
