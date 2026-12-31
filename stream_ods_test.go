package owl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func collectStreamODS(t *testing.T, name string, raw []byte, opts ...Option) []ODSRow {
	t.Helper()
	var rows []ODSRow
	err := StreamODS(t.Context(), NewSource(name, bytes.NewReader(raw)), func(r ODSRow) error {
		rows = append(rows, r)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamODS(%s): %v", name, err)
	}
	return rows
}

func odsFullSheets(doc *Document) map[string][][]Cell {
	out := map[string][][]Cell{}
	root := doc.Node(doc.Root)
	for _, gid := range root.Children {
		g := doc.Node(gid)
		if g == nil || g.Group == nil || g.Group.Kind != GroupSheet {
			continue
		}
		for _, cid := range g.Children {
			n := doc.Node(cid)
			if n != nil && n.Type == LabelTable && n.Table != nil {
				if n.Attrs != nil && n.Attrs["odf.part"] == "chart" {
					continue
				}
				out[g.Group.Label] = n.Table.Cells
				break
			}
		}
	}
	return out
}

func compareODSStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	sheets := odsFullSheets(full)
	rows := collectStreamODS(t, name, raw, opts...)
	streamed := map[string][][]Cell{}
	var order []string
	for _, r := range rows {
		if _, ok := streamed[r.Sheet]; !ok {
			order = append(order, r.Sheet)
		}
		streamed[r.Sheet] = append(streamed[r.Sheet], r.Cells)
	}
	nonEmpty := 0
	for _, rs := range sheets {
		if len(rs) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty != len(streamed) {
		t.Fatalf("%s: non-empty sheets full=%d stream=%d", name, nonEmpty, len(streamed))
	}
	for sheet, frows := range sheets {
		if len(frows) == 0 {
			continue
		}
		srows := streamed[sheet]
		if len(frows) != len(srows) {
			t.Errorf("%s sheet %s: rows full=%d stream=%d", name, sheet, len(frows), len(srows))
			continue
		}
		for i := range frows {
			if !reflect.DeepEqual(frows[i], srows[i]) {
				t.Errorf("%s sheet %s row %d mismatch:\n full=%+v\nstream=%+v", name, sheet, i, frows[i], srows[i])
				break
			}
		}
	}
	// Row numbers are dense 1-based per sheet.
	seen := map[string]int{}
	for _, r := range rows {
		seen[r.Sheet]++
		if r.Row != seen[r.Sheet] {
			t.Errorf("%s sheet %s: Row = %d, want %d", name, r.Sheet, r.Row, seen[r.Sheet])
			break
		}
	}
}

func TestStreamODSMatchesParse(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0">
<office:automatic-styles>
 <style:style style:name="TableHidden" style:family="table"><style:table-properties style:display="false"/></style:style>
</office:automatic-styles>
<office:body><office:spreadsheet>
 <table:table table:name="Sales">
  <table:table-row>
   <table:table-cell office:value-type="string"><text:p>Name</text:p></table:table-cell>
   <table:table-cell office:value-type="string"><text:p>Qty</text:p></table:table-cell>
   <table:table-cell table:number-columns-repeated="1000"/>
  </table:table-row>
  <table:table-row>
   <table:table-cell table:number-columns-repeated="2" office:value-type="string"><text:p>Apple</text:p></table:table-cell>
   <table:table-cell office:value-type="float" office:value="12"><text:p>12</text:p></table:table-cell>
  </table:table-row>
  <table:table-row table:number-rows-repeated="3">
   <table:table-cell><text:p>Repeated</text:p></table:table-cell>
   <table:table-cell office:value-type="float" office:value="1"><text:p>1</text:p></table:table-cell>
  </table:table-row>
  <table:table-row><table:table-cell table:number-columns-spanned="2" office:value-type="string"><text:p>Merged</text:p></table:table-cell><table:covered-table-cell/></table:table-row>
  <table:table-row><table:table-cell/></table:table-row>
 </table:table>
 <table:table table:name="Hidden Once" table:style-name="TableHidden"><table:table-row><table:table-cell><text:p>hidden</text:p></table:table-cell></table:table-row></table:table>
 <table:table table:name="Second">
  <table:table-header-rows><table:table-row><table:table-cell><text:p>H1</text:p></table:table-cell><table:table-cell><text:p>H2</text:p></table:table-cell></table:table-row></table:table-header-rows>
  <table:table-row-group>
   <table:table-row><table:table-cell><text:p>v1</text:p></table:table-cell><table:table-cell office:value-type="float" office:value="2"><text:p>2</text:p></table:table-cell></table:table-row>
  </table:table-row-group>
 </table:table>
</office:spreadsheet></office:body></office:document-content>`
	raw := buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", content)
	compareODSStreamToParse(t, "sales.ods", raw)
	sample, err := os.ReadFile("testdata/ods/sample-ods.ods")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	compareODSStreamToParse(t, "sample-ods.ods", sample)
}

func TestStreamODSCallbackAndErrors(t *testing.T) {
	raw := buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"><office:body><office:spreadsheet><table:table table:name="S"><table:table-row><table:table-cell><text:p>A</text:p></table:table-cell></table:table-row><table:table-row><table:table-cell><text:p>B</text:p></table:table-cell></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`)
	stop := errors.New("stop after first row")
	calls := 0
	err := StreamODS(t.Context(), NewSource("a.ods", bytes.NewReader(raw)), func(ODSRow) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop after 1 row", err, calls)
	}
	if err := StreamODS(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(ODSRow) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-ODS error = %v, want ErrUnsupported", err)
	}
	if err := StreamODS(t.Context(), NewSource("x.ods", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamODS(t.Context(), nil, func(ODSRow) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamODS(ctx, NewSource("a.ods", bytes.NewReader(raw)), func(ODSRow) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamODS(ctx2, NewSource("a.ods", bytes.NewReader(raw)), func(ODSRow) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 row", err, calls)
	}
}
