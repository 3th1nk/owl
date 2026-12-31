package owl

// Incremental legacy XLS (Excel 97-2003 / BIFF5) row streaming: parses one
// worksheet at a time and yields non-empty rows without building the IR
// table grid. Input bytes are still read in full (Source contract).

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/xls"
)

// XLSRow is one row emitted by StreamXLS. Sheet is the worksheet name, Row
// the 1-based worksheet row number, and Cells follow Parse's TableData cell
// projection without trailing empty-cell padding to the sheet-wide column
// count.
type XLSRow struct {
	Sheet string `json:"sheet"`
	Row   int    `json:"row"`
	Cells []Cell `json:"cells"`
}

// StreamXLS reads a legacy XLS workbook row by row without building the IR,
// calling yield for each non-empty worksheet row in sheet order. Returning a
// non-nil error from yield stops the stream and is returned unchanged. Only
// XLS input (Word 97-2003 BIFF8 and BIFF5, including password-protected files
// via WithPassword) is supported; other formats return ErrUnsupported. Cell
// values, styles, alignment, hyperlinks, comments, rich runs, merged spans
// and the leading-header heuristic match Parse; empty rows and chart/image
// sheets emit no rows and rows are not padded to the sheet-wide width. Charts
// and embedded images remain available through Parse.
func StreamXLS(ctx context.Context, src *Source, yield func(XLSRow) error, opts ...Option) error {
	return streamXLSWithHooks(ctx, src, yield, opts, nil)
}

// xlsStreamHooks lets the slice builder observe sheet starts (including empty
// sheets and hidden state) without changing StreamXLS's row callback.
type xlsStreamHooks struct {
	sheetStart func(name string, hidden bool) error
}

func streamXLSWithHooks(ctx context.Context, src *Source, yield func(XLSRow) error, opts []Option, hooks *xlsStreamHooks) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamXLS: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatXLS {
		return fmt.Errorf("%w: StreamXLS supports XLS input only", ErrUnsupported)
	}
	stream, err := openXLSStream(data)
	if err != nil {
		return err
	}
	src.MIME = mimeOf(FormatXLS)
	var onSheet func(string, bool) error
	if hooks != nil && hooks.sheetStart != nil {
		onSheet = hooks.sheetStart
	}
	err = xls.StreamSheetsCtx(ctx, stream, o.password, onSheet, func(sheet string, row int, cells []xls.Cell) error {
		if cerr := ctxErr(ctx); cerr != nil {
			return cerr
		}
		out := make([]Cell, len(cells))
		for i, c := range cells {
			out[i] = xlsCellToIR(c)
		}
		return yield(XLSRow{Sheet: sheet, Row: row, Cells: out})
	})
	if err != nil {
		if errors.Is(err, xls.ErrPasswordRequired) {
			return fmt.Errorf("%w: %v", ErrPasswordRequired, err)
		}
		return err
	}
	return nil
}
