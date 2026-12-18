package ocr

// 表格结构识别（SLANet-plus，O4 四件套之 table）：给定一张表格区域的
// 裁剪图与该区域内的文本行（扫描件来自 OCR，数字版来自 PDF 文本层），
// 输出逻辑网格（行/列/跨度）与逐格文本。
//
// 模型分两段：encoder（CNN）由 build.CompileTableEncoder 截断编译为
// gomlx 前向；解码头是 ONNX Loop 自回归 GRU，静态图不可表达，由
// pipeline.TableDecode 按权重手写。后处理（结构 token → 逻辑网格、
// 文本行 → cell 匹配）语义对齐 RapidTable。
//
// 输入边长固定 488（官方口径）。非 488 输入属模型分布外——2026-12-14
// 以同一份预处理数据对拍 onnxruntime 严格验证：ort 与本引擎在 768 下
// 同样输出全 sos（501 步无 EOS），488 是唯一可靠档（见台账）。

import (
	"fmt"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

// TableCell 为一个单元格：逻辑网格位置与合并跨度，Text 为匹配到的文本。
type TableCell struct {
	Row, Col         int        // 逻辑起点（0 基）
	RowSpan, ColSpan int        // 跨度，≥1（与 1 同义省略）
	Text             string     // 匹配文本（未匹配为空）
	Box              [8]float64 // 单元格四角（x1y1…x4y4，输入图像素系）
}

// TableResult 为一张表格图的识别结果。
type TableResult struct {
	Rows  int // 逻辑行数
	Cols  int // 逻辑列数
	Cells []TableCell
}

// tableEncoderOut 为表格模型 encoder 输出张量名（Paddle 导出固定名）；
// tableProjName 为解码头注意力的公共线性投影权重名（[96,256]）。
const (
	tableEncoderOut = "transpose_0.tmp_0.0"
	tableProjName   = "linear_0.w_0"
	tableModelFile  = "table.onnx"
)

// loadTable 惰性加载：解析权重与词表、编译 encoder（输入固定 488×488，
// 编译一次终身复用）。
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
	// 词表：BOS + metadata character（逐行）+ EOS，共 Classes 项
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

// RecognizeTable 识别一张表格区域图。lines 为该区域内已有的文本行
// （坐标为 im 的像素系）；nil 时只出结构不出文本。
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
	shape := out.Shape().Dimensions // [1, HW, 352]：前 256 投影特征，后 96 原始特征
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

	// 兜底：SLANet 退化（整表塌成 1~2 行）时用 OCR 框几何重建网格——
	// wire-less 表（无格线、点线/空白分列，报纸行情表典型）SLANet 只给
	// 得下列、切不出行，行信息散在检测框的几何里。详见 table_geo.go。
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

// closeTable 释放表格编译产物（由 Close 调用）。
func (e *Engine) closeTable() {
	if e.tableExec != nil {
		e.tableExec.Finalize()
	}
	e.tableExec = nil
	e.tableW = nil
}
