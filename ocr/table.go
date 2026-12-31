package ocr

// Table structure recognition (SLANet-plus, table in the O4 four-model set):
// given a cropped table-region image and the text lines inside it (from OCR
// for scans, from the PDF text layer for digital PDFs), outputs the logical
// grid (rows/cols/spans) and per-cell text.
//
// The model runs end-to-end through onnx-gomlx (encoder CNN + autoregressive
// Loop decode head, formerly a truncated compile plus a hand-written GRU
// decoder). Post-processing (structure tokens -> logical grid, text lines ->
// cell matching) aligns with RapidTable semantics.
//
// Input side length is fixed at 488 (official criterion). Non-488 input is out
// of model distribution -- on 2026-12-14, cross-checked against onnxruntime on
// identical preprocessed data: ort and this engine both output all sos at 768
// (501 steps without EOS); 488 is the only reliable setting (see ledger).

import (
	"fmt"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/infer"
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

const tableModelFile = "table.onnx"

// loadTable lazily loads the full table model: parses weights and vocabulary,
// compiles once (input fixed 488x488, reused for the engine lifetime).
func (e *Engine) loadTable() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tableExec != nil {
		return nil
	}
	data, err := readModel(e.opts.ModelDir, tableModelFile)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	m, err := infer.Load(data)
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	// Token class count from the declared logits output width (static even
	// though the step count is dynamic).
	classes := 0
	for i := 0; i < m.NumOutputs(); i++ {
		d := m.OutputDims(i)
		if len(d) == 3 && d[2] > classes {
			classes = d[2]
		}
	}
	if classes == 0 {
		return fmt.Errorf("ocr: table model token output not found")
	}
	// Vocabulary: sos + metadata character (line by line) + eos.
	chars := []string{"sos"}
	if line := m.Metadata("character"); line != "" {
		for start, i := 0, 0; i <= len(line) && len(chars) < classes; i++ {
			if i == len(line) || line[i] == '\n' {
				if i > start {
					chars = append(chars, line[start:i])
				}
				start = i + 1
			}
		}
	}
	chars = append(chars, "eos")
	if len(chars) != classes {
		return fmt.Errorf("ocr: table vocab %d entries != class count %d", len(chars), classes)
	}
	exec, err := m.Compile(e.backend, []int{1, pipeline.TableSideLen, pipeline.TableSideLen, 3})
	if err != nil {
		return fmt.Errorf("ocr: table model: %w", err)
	}
	e.tableModel, e.tableChars, e.tableExec = m, chars, exec
	return nil
}

// tableOutputOf picks the [.,.,width] output by last-dimension width.
func tableOutputOf(outs []*tensors.Tensor, width int) *tensors.Tensor {
	for _, o := range outs {
		dims := o.Shape().Dimensions
		if len(dims) == 3 && dims[len(dims)-1] == width {
			return o
		}
	}
	return nil
}

// RecognizeTable recognizes one table-region image. lines are existing text
// lines in the region (coordinates in im's pixel system); when nil, only
// structure is returned without text.
func (e *Engine) RecognizeTable(w, h int, rgb []uint8, lines []Line) (*TableResult, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	im := &imops.Image{W: w, H: h, RGB: rgb}
	if err := e.loadTable(); err != nil {
		return nil, err
	}
	data, _, _ := pipeline.TablePreprocess(im)
	e.mu.Lock()
	exec := e.tableExec
	e.mu.Unlock()
	inT := tensors.FromFlatDataAndDimensions(data, 1, pipeline.TableSideLen, pipeline.TableSideLen, 3)
	outs := exec.MustRun(inT)
	finalizeTensors(inT)
	defer finalizeTensors(outs...)
	logitsT := tableOutputOf(outs, 50)
	boxesT := tableOutputOf(outs, 8)
	if logitsT == nil || boxesT == nil {
		return nil, fmt.Errorf("ocr: table model outputs mismatch")
	}
	logits, err := flatF32(logitsT)
	if err != nil {
		return nil, err
	}
	boxes, err := flatF32(boxesT)
	if err != nil {
		return nil, err
	}
	steps := logitsT.Shape().Dimensions[1]
	classes := logitsT.Shape().Dimensions[2]
	seq := &pipeline.TableSeq{
		Tokens: make([]int, steps),
		Logits: make([][]float32, steps),
		Boxes:  make([][8]float32, steps),
	}
	for t := 0; t < steps; t++ {
		row := logits[t*classes : (t+1)*classes]
		best, bi := float32(-1), 0
		for i, v := range row {
			if v > best {
				best, bi = v, i
			}
		}
		seq.Tokens[t] = bi
		seq.Logits[t] = append([]float32(nil), row...)
		copy(seq.Boxes[t][:], boxes[t*8:(t+1)*8])
	}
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
	e.tableModel = nil
}
