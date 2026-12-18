package font

import "testing"

// FuzzCMap fuzzes CMap parsing (design ch. 12 mandatory item: native fuzz
// for CMap parsing). Covers bfchar/bfrange/codespace and surrogate pair
// handling.
func FuzzCMap(f *testing.F) {
	f.Add(`/CIDInit /ProcSet findresource begin
begincmap
/CMapName /A def
1 begincodespacerange
<00> <ff>
endcodespacerange
1 beginbfrange
<41> <43> [<0041> <0042> <0043>]
endbfrange
endcmap
CMapName currentdict /CMap defineresource pop end`)
	f.Add("garbage")
	f.Add("<D800> <D801> <0041>")

	f.Fuzz(func(t *testing.T, data string) {
		_ = ParseCMap(data)
	})
}
