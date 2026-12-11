package font

import "testing"

// FuzzCMap CMap 解析模糊测试（设计十二章强制项：CMap 解析启用原生
// fuzz）。覆盖 bfchar/bfrange/codespace 与代理对处理。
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
