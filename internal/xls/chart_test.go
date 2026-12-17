package xls

import (
	"encoding/binary"
	"math"
	"testing"
)

func biffRec(typ uint16, payload []byte) []byte {
	out := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint16(out, typ)
	binary.LittleEndian.PutUint16(out[2:], uint16(len(payload)))
	copy(out[4:], payload)
	return out
}

func bofPayload(version, dt uint16) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p, version)
	binary.LittleEndian.PutUint16(p[2:], dt)
	return p
}

func boundsheetPayload(name string, offset int, sheetType byte) []byte {
	p := make([]byte, 8+len(name))
	binary.LittleEndian.PutUint32(p, uint32(offset))
	p[4] = 0
	p[5] = sheetType
	p[6] = byte(len(name))
	p[7] = 0 // 窄字符（BIFF8 flags=0）
	copy(p[8:], name)
	return p
}

func braiArea3dPayload(externIdx, rowFirst, rowLast, colFirst, colLast uint16) []byte {
	tokens := make([]byte, 11)
	tokens[0] = 0x1B
	binary.LittleEndian.PutUint16(tokens[1:], externIdx)
	binary.LittleEndian.PutUint16(tokens[3:], rowFirst)
	binary.LittleEndian.PutUint16(tokens[5:], rowLast)
	binary.LittleEndian.PutUint16(tokens[7:], colFirst)
	binary.LittleEndian.PutUint16(tokens[9:], colLast)
	p := make([]byte, 8+len(tokens))
	binary.LittleEndian.PutUint16(p[6:], uint16(len(tokens)))
	copy(p[8:], tokens)
	return p
}

func numberRec(row, col int, v float64) []byte {
	p := make([]byte, 14)
	binary.LittleEndian.PutUint16(p, uint16(row))
	binary.LittleEndian.PutUint16(p[2:], uint16(col))
	binary.LittleEndian.PutUint64(p[6:], math.Float64bits(v))
	return biffRec(0x0203, p)
}

// buildChartTestWorkbook 构造含 worksheet "Data" 与 chart sheet "Chart1" 的
// 最小 BIFF8 Workbook 流（chart BRAI 引用 Data!B1:B3）。
func buildChartTestWorkbook() []byte {
	makeGlobals := func(dataOff, chartOff int) []byte {
		var g []byte
		g = append(g, biffRec(recBOF, bofPayload(0x0600, 0x0005))...)
		g = append(g, biffRec(recBoundSheet, boundsheetPayload("Data", dataOff, 0x00))...)
		g = append(g, biffRec(recBoundSheet, boundsheetPayload("Chart1", chartOff, 0x02))...)
		g = append(g, biffRec(recSupBook, []byte{2, 0, 0x01, 0x04})...)
		ext := make([]byte, 8)
		binary.LittleEndian.PutUint16(ext, 1) // XTI count=1, supbook=0, first=last=0
		g = append(g, biffRec(recExternSheet, ext)...)
		g = append(g, biffRec(recEOF, nil)...)
		return g
	}
	globalsLen := len(makeGlobals(0, 0))
	var data []byte
	data = append(data, biffRec(recBOF, bofPayload(0x0600, 0x0010))...)
	vals := [][]float64{{1, 2}, {3, 4}, {5, 6}}
	for r, row := range vals {
		for c, v := range row {
			data = append(data, numberRec(r, c, v)...)
		}
	}
	data = append(data, biffRec(recEOF, nil)...)
	var chart []byte
	chart = append(chart, biffRec(recBOF, bofPayload(0x0600, 0x0020))...)
	chart = append(chart, biffRec(recChartBRAI, braiArea3dPayload(0, 0, 2, 1, 1))...)
	chart = append(chart, biffRec(recEOF, nil)...)
	dataOff := globalsLen
	chartOff := globalsLen + len(data)
	var out []byte
	out = append(out, makeGlobals(dataOff, chartOff)...)
	out = append(out, data...)
	out = append(out, chart...)
	return out
}

// TestChartSourceSelection 验证 BRAI PtgArea3d/PtgRef 引用解析。
func TestChartSourceSelection(t *testing.T) {
	records := []biffRecord{
		{typ: recChartBRAI, data: braiArea3dPayload(0, 0, 2, 1, 1)},
	}
	sel, ok := chartSourceSelection(records, 0, []int{0})
	if !ok {
		t.Fatal("chartSourceSelection 失败")
	}
	if sel.sheetIndex != 0 || len(sel.rows) != 3 || sel.rows[0] != 0 || sel.rows[2] != 2 || len(sel.cols) != 1 || sel.cols[0] != 1 {
		t.Errorf("选区不符: %+v", sel)
	}
	rows, cols, ok := chartSourceAxes(records, 0, []int{0})
	if !ok || len(rows) != 3 || len(cols) != 1 {
		t.Errorf("当前表 axes 不符: rows=%v cols=%v ok=%v", rows, cols, ok)
	}
	if _, _, ok := chartSourceAxes(records, 1, []int{0}); ok {
		t.Error("引用其它工作表时 chartSourceAxes 应拒绝")
	}
	// PtgRef：单格 B2（row1 col1）。
	tokens := make([]byte, 5)
	tokens[0] = 0x04
	binary.LittleEndian.PutUint16(tokens[1:], 1)
	binary.LittleEndian.PutUint16(tokens[3:], 1)
	ref := make([]byte, 8+len(tokens))
	binary.LittleEndian.PutUint16(ref[6:], uint16(len(tokens)))
	copy(ref[8:], tokens)
	sel2, ok := chartSourceSelection([]biffRecord{{typ: recChartBRAI, data: ref}}, 0, []int{0})
	if !ok || len(sel2.rows) != 1 || sel2.rows[0] != 1 || len(sel2.cols) != 1 || sel2.cols[0] != 1 {
		t.Errorf("PtgRef 选区不符: %+v ok=%v", sel2, ok)
	}
}

// TestParseChartSheetSynthetic 验证独立 chart sheet 的 BRAI 选区解析与
// 图表数据表回填（源 worksheet 单元格）。
func TestParseChartSheetSynthetic(t *testing.T) {
	stream := buildChartTestWorkbook()
	sheets, err := Parse(stream)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(sheets) != 2 {
		t.Fatalf("sheet 数 = %d, 期望 2: %+v", len(sheets), sheets)
	}
	if sheets[0].Name != "Data" || sheets[1].Name != "Chart1" {
		t.Fatalf("sheet 名不符: %q %q", sheets[0].Name, sheets[1].Name)
	}
	if sheets[1].Hidden {
		t.Error("Chart1 不应隐藏")
	}
	if len(sheets[1].Charts) != 1 {
		t.Fatalf("chart sheet 数据表数 = %d, 期望 1: %+v", len(sheets[1].Charts), sheets[1].Charts)
	}
	ct := sheets[1].Charts[0]
	if ct.NumRows != 3 || ct.NumCols != 1 {
		t.Fatalf("图表数据表 = %dx%d, 期望 3x1", ct.NumRows, ct.NumCols)
	}
	want := []string{"2", "4", "6"}
	for i, w := range want {
		if got := ct.Cells[i][0].Text; got != w {
			t.Errorf("图表数据[%d] = %q, 期望 %q", i, got, w)
		}
	}
	// 嵌入图表工作簿提取接口：同一流作为独立 Excel.Chart workbook 解析。
	embedded, ok := ExtractEmbeddedChartTable(stream)
	if !ok || embedded == nil || embedded.NumRows != 3 || embedded.Cells[0][0].Text != "2" {
		t.Fatalf("ExtractEmbeddedChartTable 不符: %+v ok=%v", embedded, ok)
	}
}

func graphLabelPayload(row, col int, text string) []byte {
	p := make([]byte, 9+len(text))
	binary.LittleEndian.PutUint16(p, uint16(row))
	binary.LittleEndian.PutUint16(p[2:], uint16(col))
	p[4] = 0
	binary.LittleEndian.PutUint16(p[5:], 0)
	p[7] = byte(len(text))
	p[8] = 0
	copy(p[9:], text)
	return p
}

func graphNumberPayload(row, col int, v float64) []byte {
	p := make([]byte, 15)
	binary.LittleEndian.PutUint16(p, uint16(row))
	binary.LittleEndian.PutUint16(p[2:], uint16(col))
	p[4] = 0
	binary.LittleEndian.PutUint16(p[5:], 0)
	binary.LittleEndian.PutUint64(p[7:], math.Float64bits(v))
	return p
}

// TestExtractGraphChartTable 验证 MSGraph chart datasheet 数据表提取。
func TestExtractGraphChartTable(t *testing.T) {
	var stream []byte
	stream = append(stream, biffRec(recBOF, bofPayload(graphVersion, graphWorkbookSubstr))...)
	stream = append(stream, biffRec(recBOF, bofPayload(graphVersion, graphChartSubstr))...)
	stream = append(stream, biffRec(graphBOFDatasheet, nil)...)
	stream = append(stream, biffRec(graphLabel, graphLabelPayload(0, 0, "Name"))...)
	stream = append(stream, biffRec(graphLabel, graphLabelPayload(0, 1, "Value"))...)
	stream = append(stream, biffRec(graphLabel, graphLabelPayload(1, 0, "A"))...)
	stream = append(stream, biffRec(graphNumber, graphNumberPayload(1, 1, 10))...)
	stream = append(stream, biffRec(graphLabel, graphLabelPayload(2, 0, "B"))...)
	stream = append(stream, biffRec(graphNumber, graphNumberPayload(2, 1, 20))...)
	stream = append(stream, biffRec(recEOF, nil)...)
	ct, ok := ExtractEmbeddedChartTable(stream)
	if !ok || ct == nil {
		t.Fatal("MSGraph 图表提取失败")
	}
	if ct.NumRows != 3 || ct.NumCols != 2 {
		t.Fatalf("MSGraph 表规模 = %dx%d, 期望 3x2", ct.NumRows, ct.NumCols)
	}
	want := [][]string{{"Name", "Value"}, {"A", "10"}, {"B", "20"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := ct.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("MSGraph 数据[%d][%d] = %q, 期望 %q", r, c, got, want[r][c])
			}
		}
	}
}
