package ocr

// Table structure recognition (SLANet-plus, table in the O4 four-model set):
// given a cropped table-region image and the text lines inside it (from OCR
// for scans, from the PDF text layer for digital PDFs), outputs the logical
// grid (rows/cols/spans) and per-cell text.
//
// The model has two parts: the encoder (CNN) is truncated by
// build.CompileTableEncoder and compiled as a gomlx forward; the decoder head
// is an ONNX Loop autoregressive GRU, inexpressible as a static graph, so it
// is hand-written over weights by pipeline.TableDecode. Post-processing
// (structure tokens -> logical grid, text lines -> cell matching) aligns with
// RapidTable semantics.
//
// Input side length is fixed at 488 (official criterion). Non-488 input is out
// of model distribution -- on 2026-12-14, cross-checked against onnxruntime on
// identical preprocessed data: ort and this engine both output all sos at 768
// (501 steps without EOS); 488 is the only reliable setting (see ledger).

import (
	"fmt"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

// TableCell is one cell: logical grid position and merge spans; Text is the matched text.
type TableCell struct {
	Row, Col         int        // logical start (0-based)
	RowSpan, ColSpan int        // span, >= 1 (omitted means 1)
	Text             string     // matched text (empty if unmatched)
	Box              [8]float64 // cell four corners (x1y1...x4y4, input image pixel system)
}

// TableResult is the recognition result for one table image.
type TableResult struct {
	Rows  int // number of logical rows
	Cols  int // number of logical columns
	Cells []TableCell
}

// tableEncoderOut is the table model encoder output tensor name (fixed Paddle
// export name); tableProjName is the decoder-head attention shared linear
// projection weight name ([96,256]).
const (
	tableEncoderOut = "transpose_0.tmp_0.0"
	tableProjName   = "linear_0.w_0"
	tableModelFile  = "table.onnx"
)

// loadTable lazily loads: parses weights and vocabulary, compiles the encoder
// (input fixed 488x488, compiled once and reused for the engine lifetime).
func (e *Engine) loadTable() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tableW != nil {
		return nil
	}
	data, err := readModel(e.opts.ModelDir, tableModelFile)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	w, err := pipeline.NewTableWeights(m)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	// Vocabulary: BOS + metadata character (line by line) + EOS, Classes entries total
	chars := make([]string, 0, w.Classes+2)
	chars = append(chars, "sos")
	if line := m.Metadata["character"]; line != "" {
		for start, i := 0, 0; i <= len(line) && len(chars) < w.Classes; i++ {
			if i == len(line) || line[i] == '\n' {
				if i > start {
					chars = append(chars, line[start:i])
				}
				start = i + 1
			}
		}
	}
	chars = append(chars, "eos")
	if len(chars) != w.Classes {
		return fmt.Errorf("ocr: table vocab %d entries != class count %d", len(chars), w.Classes)
	}
	exec, err := build.CompileTableEncoder(e.backend, m, build.Options{
		BatchSize: 1,
		InputNCHW: []int{1, 3, pipeline.TableSideLen, pipeline.TableSideLen},
		DwGrouped: e.dwGrouped,
	}, tableEncoderOut, tableProjName)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	e.tableW, e.tableChars, e.tableExec = w, chars, exec
	return nil
}

// RecognizeTable recognizes one table-region image. lines are existing text
// lines in the region (coordinates in im's pixel system); when nil, only
// structure is returned without text.
func (e *Engine) RecognizeTable(w, h int, rgb []uint8, lines []Line) (*TableResult, error) {
	im := &imops.Image{W: w, H: h, RGB: rgb}
	if err := e.loadTable(); err != nil {
		return nil, err
	}
	data, _, _ := pipeline.TablePreprocess(im)
	e.mu.Lock()
	exec := e.tableExec
	e.mu.Unlock()
	out := exec.MustRun(tensors.FromFlatDataAndDimensions(data, 1, pipeline.TableSideLen, pipeline.TableSideLen, 3))
	f, err := flatF32(out)
	if err != nil {
		return nil, err
	}
	shape := out.Shape().Dimensions // [1, HW, 352]: first 256 projected features, last 96 raw features
	if len(shape) != 3 || shape[2] != 256+96 {
		return nil, fmt.Errorf("ocr: table encoder output shape %v mismatch", shape)
	}
	hw := shape[1]
	encProj := make([]float32, hw*256)
	encFeat := make([]float32, hw*96)
	for i := 0; i < hw; i++ {
		copy(encProj[i*256:(i+1)*256], f[i*(256+96):i*(256+96)+256])
		copy(encFeat[i*96:(i+1)*96], f[i*(256+96)+256:(i+1)*(256+96)])
	}
	seq := pipeline.TableDecode(e.tableW, encProj, encFeat, hw)
	st := pipeline.TableStructure(seq, e.tableChars, im.W, im.H)

	// Fallback: when SLANet degrades (whole table collapses to 1-2 rows), rebuild
	// the grid from OCR box geometry -- for wire-less tables (no grid lines;
	// dotted lines or whitespace columns, typical of newspaper quote tables)
	// SLANet only yields columns and cannot split rows, while row information is
	// scattered in detection-box geometry. See table_geo.go.
	if len(lines) > 0 && st.Rows <= 2 {
		if g := geoFallback(lines); g != nil {
			return g, nil
		}
	}

	res := &TableResult{Rows: st.Rows, Cols: st.Cols, Cells: make([]TableCell, len(st.Cells))}
	var cellTexts map[int]string
	if len(lines) > 0 {
		polys := make([][4][2]float64, len(lines))
		texts := make([]string, len(lines))
		for i, ln := range lines {
			polys[i] = ln.Poly
			texts[i] = ln.Text
		}
		cellTexts = pipeline.CellText(pipeline.MatchLines(st.Cells, polys, texts), texts)
	}
	for j, cell := range st.Cells {
		res.Cells[j] = TableCell{
			Row: cell.Row, Col: cell.Col, RowSpan: cell.RowSpan, ColSpan: cell.ColSpan,
			Text: cellTexts[j], Box: cell.Box,
		}
	}
	return res, nil
}

// closeTable releases table compilation artifacts (called by Close).
func (e *Engine) closeTable() {
	if e.tableExec != nil {
		e.tableExec.Finalize()
	}
	e.tableExec = nil
	e.tableW = nil
}
