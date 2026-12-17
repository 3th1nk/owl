package ppt

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/xls"
)

func buildChartSlide(shapeID uint32, exObjID uint32) []byte {
	anchor := make([]byte, 8)
	binary.LittleEndian.PutUint16(anchor[0:], 100)
	binary.LittleEndian.PutUint16(anchor[2:], 100)
	binary.LittleEndian.PutUint16(anchor[4:], 2000)
	binary.LittleEndian.PutUint16(anchor[6:], 1500)
	fsp := u32Bytes(shapeID)
	fsp = append(fsp, 0, 0, 0, 0)
	exRef := putRec(0, 0, recExternalObjectRefAtom, u32Bytes(exObjID))
	clientData := putRec(0xF, 0, 0xF011, exRef)
	shapePayload := catBytes(
		putRec(2, 1, 0xF00A, fsp),
		putRec(3, 0, 0xF00B, nil),
		putRec(0, 0, 0xF010, anchor),
		putRec(0xF, 0, 0xF00D, putRec(0, 0, 0x0FA0, utf16Payload(""))),
		clientData,
	)
	shape := putRec(0xF, 0, 0xF004, shapePayload)
	group := putRec(0xF, 0, 0xF004, catBytes(
		putRec(1, 0, 0xF009, make([]byte, 16)),
		putRec(2, 0, 0xF00A, make([]byte, 8)),
	))
	spgr := putRec(0xF, 0, 0xF003, catBytes(group, shape))
	dg := putRec(0xF, 0, 0xF002, spgr)
	ppdrawing := putRec(0xF, 0, 0x040C, dg)
	slideAtom := putRec(0, 0, 0x03EF, make([]byte, 16))
	return catBytes(slideAtom, ppdrawing)
}

// TestSlideElementsChart 验证形状 ClientData ExObjRefAtom 绑定 chartMap
// 后产出 ElementChart（不再当普通文本/图片处理）。
func TestSlideElementsChart(t *testing.T) {
	data := buildChartSlide(2, 7)
	ct := &xls.ChartTable{
		NumRows: 1, NumCols: 2,
		Cells: [][]xls.Cell{{{Text: "X"}, {Text: "Y"}}},
	}
	elems := slideElements(data, nil, 5760, 4320, nil, nil, map[uint32]*xls.ChartTable{7: ct})
	if len(elems) != 1 || elems[0].Kind != ElementChart || elems[0].Chart != ct {
		t.Fatalf("图表元素不符: %+v", elems)
	}
	// 无 chartMap 时不应产出图表元素。
	if elems := slideElements(data, nil, 5760, 4320, nil, nil, nil); len(elems) != 0 {
		t.Errorf("无图表映射时不应产出元素: %+v", elems)
	}
}

// TestPPTChartMap 验证 ExOleObjStg zlib 解压 + 独立 CFB Workbook 流 +
// Excel 图表工作簿数据表提取（objectType=0 且 subtype=ExcelChart）。
func TestPPTChartMap(t *testing.T) {
	storage, err := os.ReadFile("../../testdata/xls/sample-xls-chart.xls")
	if err != nil {
		t.Fatalf("读夹具: %v", err)
	}
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(storage); err != nil {
		t.Fatalf("zlib: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	payload := append(u32Bytes(uint32(len(storage))), zbuf.Bytes()...)
	stream := putRec(0, 1, recExternalOleObjectStg, payload)

	atom := make([]byte, 24)
	binary.LittleEndian.PutUint32(atom[4:], 0) // objectType embedded
	binary.LittleEndian.PutUint32(atom[8:], 7) // objectID
	binary.LittleEndian.PutUint32(atom[12:], oleSubtypeExcelChart)
	binary.LittleEndian.PutUint32(atom[16:], 5) // persistIdRef
	docData := putRec(0, 0, recExternalOleObjectAtom, atom)

	charts := pptChartMap(stream, map[uint32]int{5: 0}, docData)
	ct := charts[7]
	if ct == nil || ct.NumRows != 3 || ct.NumCols != 2 {
		t.Fatalf("PPT 图表数据表不符: %+v", charts)
	}
	want := [][]string{{"Name", "Value"}, {"A", "10"}, {"B", "20"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := ct.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("图表数据[%d][%d] = %q, 期望 %q", r, c, got, want[r][c])
			}
		}
	}
	// 公式对象 subtype（6）不应当作图表处理。
	binary.LittleEndian.PutUint32(atom[12:], 6)
	docData2 := putRec(0, 0, recExternalOleObjectAtom, atom)
	if got := pptChartMap(stream, map[uint32]int{5: 0}, docData2); len(got) != 0 {
		t.Errorf("非图表 subtype 不应解析: %+v", got)
	}
}
