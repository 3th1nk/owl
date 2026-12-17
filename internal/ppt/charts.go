package ppt

// PPT 嵌入图表 OLE 对象解析（对照 DocVortex ppt/parser.py 的
// _embedded_object_references / _decompress_ole_storage / _chart_map）：
// 从 Document 记录收集 ExternalOleObjectAtom → persist 目录定位
// ExOleObjStg → 解压独立 CFB 存储 → 读取 Workbook/Book 流 → 由
// xls.ExtractEmbeddedChartTable 恢复数据表。

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/officeart"
	"github.com/3th1nk/owl/internal/xls"
)

const (
	recExternalOleObjectAtom = 0x0FC3
	recExternalOleObjectStg  = 0x1011
	recExternalObjectRefAtom = 0x0BC1

	oleSubtypeGraph      = 0x0000_0004
	oleSubtypeExcelChart = 0x0000_000E

	maxOLEStorageBytes = 64 << 20
)

var cfbMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

type oleChartRef struct {
	subtype   uint32
	persistID uint32
}

// pptChartMap 解析幻灯片/文档级嵌入图表对象，返回 exObjId → 数据表。
func pptChartMap(stream []byte, persist map[uint32]int, documentData []byte) map[uint32]*xls.ChartTable {
	refs := map[uint32]oleChartRef{}
	officeart.Walk(documentData, func(r officeart.Record) {
		if r.Type != recExternalOleObjectAtom || len(r.Payload) < 24 {
			return
		}
		objectType := binary.LittleEndian.Uint32(r.Payload[4:])
		objectID := binary.LittleEndian.Uint32(r.Payload[8:])
		subtype := binary.LittleEndian.Uint32(r.Payload[12:])
		persistID := binary.LittleEndian.Uint32(r.Payload[16:])
		if objectType != 0 || objectID == 0 || persistID == 0 {
			return
		}
		if subtype != oleSubtypeGraph && subtype != oleSubtypeExcelChart {
			return
		}
		if _, exists := refs[objectID]; !exists {
			refs[objectID] = oleChartRef{subtype: subtype, persistID: persistID}
		}
	})
	out := map[uint32]*xls.ChartTable{}
	for objectID, ref := range refs {
		off, ok := persist[ref.persistID]
		if !ok {
			continue
		}
		r, ok := readRecordAt(stream, off)
		if !ok || r.typ != recExternalOleObjectStg {
			continue
		}
		storage, ok := decompressOLEStorage(r)
		if !ok {
			continue
		}
		f, err := cfb.Open(storage)
		if err != nil {
			continue
		}
		var wb []byte
		if b, err := f.Stream("Workbook"); err == nil {
			wb = b
		} else if b, err := f.Stream("Book"); err == nil {
			wb = b
		}
		if len(wb) == 0 {
			continue
		}
		if ct, ok := xls.ExtractEmbeddedChartTable(wb); ok {
			out[objectID] = ct
		}
	}
	return out
}

func isCFBStorage(b []byte) bool {
	return len(b) >= 8 && bytes.Equal(b[:8], cfbMagic)
}

// decompressOLEStorage 按 ExOleObjStg instance 恢复独立 CFB 字节：
// instance 0 为原始 CFB，instance 1 为 u32 声明长度 + zlib 压缩 CFB。
func decompressOLEStorage(r record) ([]byte, bool) {
	if r.typ != recExternalOleObjectStg {
		return nil, false
	}
	switch r.inst {
	case 0:
		if !isCFBStorage(r.data) {
			return nil, false
		}
		return r.data, true
	case 1:
		if len(r.data) < 4 {
			return nil, false
		}
		declared := int(binary.LittleEndian.Uint32(r.data))
		if declared <= 0 || declared > maxOLEStorageBytes {
			return nil, false
		}
		zr, err := zlib.NewReader(bytes.NewReader(r.data[4:]))
		if err != nil {
			return nil, false
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, int64(declared)+1))
		if err != nil || len(out) != declared || !isCFBStorage(out) {
			return nil, false
		}
		return out, true
	}
	return nil, false
}

// shapeExternalObjectID 从形状 ClientData 中读取 ExObjRefAtom 的 exObjId。
func shapeExternalObjectID(containerPayload []byte) uint32 {
	for _, c := range officeartChildren(containerPayload) {
		if c.Type != officeart.RecordClientData {
			continue
		}
		var recs []officeartRecord
		if c.Ver == officeart.ContainerVersion {
			flattenOfficeArt(c.Payload, &recs)
		} else {
			for _, d := range officeartChildren(c.Payload) {
				recs = append(recs, d.officeartRecord)
			}
		}
		for _, rr := range recs {
			if rr.Type == recExternalObjectRefAtom && len(rr.Payload) >= 4 {
				if id := binary.LittleEndian.Uint32(rr.Payload); id != 0 {
					return id
				}
			}
		}
	}
	return 0
}
