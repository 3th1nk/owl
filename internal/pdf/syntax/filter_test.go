package syntax

import (
	"bytes"
	"compress/zlib"
	"testing"
)

// TestDecompressionBomb 解压上限：小体积高膨胀流被截断而非撑爆内存
// （设计十二章强制项；Limits.MaxStream 注释即此意，本测试锁定滤镜层执行）。
func TestDecompressionBomb(t *testing.T) {
	var raw bytes.Buffer
	zw := zlib.NewWriter(&raw)
	if _, err := zw.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	const cap = 64 << 10
	dict := NewDict()
	dict.Set("Filter", Name("FlateDecode"))
	got := decodeFilters(raw.Bytes(), dict, nil, Limits{MaxStream: cap})
	if int64(len(got)) != cap {
		t.Errorf("炸弹输出应截断到上限 %d, 得到 %d", cap, len(got))
	}
	for _, b := range got {
		if b != 0 {
			t.Fatal("截断输出应为压缩前的零字节前缀")
		}
	}

	// RunLength：0xFE 重复后一字节 3 次，两对 6 字节未超上限；
	// 四对 12 字节超上限 10 则截断。字面量长度字节表示后随长度+1 字节。
	if got := runLengthDecode([]byte{0xFE, 0x00, 0xFE, 0x00}, 10); len(got) != 6 {
		t.Errorf("RunLength 未超限不应截断: %d", len(got))
	}
	if got := runLengthDecode([]byte{0xFE, 0x00, 0xFE, 0x00, 0xFE, 0x00, 0xFE, 0x00}, 10); len(got) != 10 {
		t.Errorf("RunLength 超限应截断: %d", len(got))
	}
	if got := runLengthDecode([]byte{2, 'a', 'b', 'c'}, 100); string(got) != "abc" {
		t.Errorf("RunLength 字面量长度+1 = %q", got)
	}

	// LZW 分支（本批顺带接回 decodeFilters——实现自欠账清扫批就在，
	// 但 switch 里一直没有 LZWDecode 分支，LZW 流此前按未知滤镜
	// 原样返回）。
	lzwDict := NewDict()
	lzwDict.Set("Filter", Name("LZWDecode"))
	if got := decodeFilters(lzwBomb(), lzwDict, nil, Limits{MaxStream: 16}); len(got) > 16 {
		t.Errorf("decodeFilters 的 LZW 分支超限应截断: %d", len(got))
	}
	if got := lzwDecode([]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80}, true, 16); len(got) > 16 {
		t.Errorf("LZW 超限应截断: %d", len(got))
	}
}

// lzwBomb 构造高膨胀 LZW 流：重复引用同一码位。
func lzwBomb() []byte {
	// LZW 9 位码流，全部为字面 'a'（0x61）的重复，膨胀数百倍。
	out := make([]byte, 64)
	for i := range out {
		out[i] = 0x86
	}
	return out
}
