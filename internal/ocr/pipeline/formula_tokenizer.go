// UniMERNet 系 BPE 词表解码（PP-FormulaNet 系列）。
//
// 词表数据从模型目录的 tokenizer.json 读取（由 tools/gen-formula-tokenizer.py
// 从 inference.yml 的 character_dict.fast_tokenizer_file 提取）：vocab 为
// token→id 映射（ByteLevel 编码形态，'Ġ' 表示空格），added_tokens 为特殊
// token 清单。解码口径对齐 MinerU 的 UniMERNetDecode.token2str：首个 EOS(2)
// 截断、skip_special_tokens、ByteLevel 反向还原为 UTF-8。
package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// FormulaTokenizer 为 BPE 词表与特殊 token 表。
type FormulaTokenizer struct {
	id2tok  []string     // id → token 字符串
	special map[int]bool // added_tokens 中 special=true 的 id
}

type formulaTokenizerFile struct {
	Vocab       map[string]int `json:"vocab"`
	AddedTokens []struct {
		ID      int    `json:"id"`
		Content string `json:"content"`
		Special bool   `json:"special"`
	} `json:"added_tokens"`
}

// LoadFormulaTokenizer 从模型目录读取 tokenizer.json。
func LoadFormulaTokenizer(dir string) (*FormulaTokenizer, error) {
	raw, err := os.ReadFile(dir + "/tokenizer.json")
	if err != nil {
		return nil, fmt.Errorf("ocr: read vocab: %w", err)
	}
	var f formulaTokenizerFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("ocr: parse tokenizer.json: %w", err)
	}
	t := &FormulaTokenizer{id2tok: make([]string, len(f.Vocab)), special: map[int]bool{}}
	for tok, id := range f.Vocab {
		if id < 0 || id >= len(t.id2tok) {
			return nil, fmt.Errorf("ocr: vocab id %d out of range (vocab %d entries)", id, len(t.id2tok))
		}
		t.id2tok[id] = tok
	}
	for _, a := range f.AddedTokens {
		if a.Special {
			t.special[a.ID] = true
		}
	}
	for i, tok := range t.id2tok {
		if tok == "" {
			return nil, fmt.Errorf("ocr: vocab id %d missing", i)
		}
	}
	return t, nil
}

// bosTokenID/eosTokenID：UniMERNet 固定（<s>=0、</s>=2）。
const (
	FormulaBOSID = 0
	FormulaEOSID = 2
)

// Decode 把 token id 序列还原为 LaTeX 文本：首个 EOS 截断（含 EOS）、跳过
// 特殊 token、ByteLevel 反向还原为 UTF-8。
func (t *FormulaTokenizer) Decode(ids []int) string {
	end := len(ids)
	for i, id := range ids {
		if id == FormulaEOSID {
			end = i + 1
			break
		}
	}
	var sb strings.Builder
	for _, id := range ids[:end] {
		if id < 0 || id >= len(t.id2tok) || t.special[id] {
			continue
		}
		sb.WriteString(t.id2tok[id])
	}
	return byteLevelDecode(sb.String())
}

// byteLevelTable 构造 GPT-2 bytes_to_unicode 的反向表：ByteLevel 字符 → 原字节。
func byteLevelTable() map[rune]byte {
	m := make(map[rune]byte, 256)
	add := func(b int, r rune) { m[r] = byte(b) }
	// byte 型循环变量在 0xFF 处 ++ 溢出回 0（死循环），一律用 int
	for b := int('!'); b <= int('~'); b++ {
		add(b, rune(b))
	}
	for b := int(0xA1); b <= int(0xAC); b++ {
		add(b, rune(b))
	}
	for b := int(0xAE); b <= int(0xFF); b++ {
		add(b, rune(b))
	}
	n := rune(0)
	for b := 0; b < 256; b++ {
		switch {
		case b >= '!' && b <= '~', b >= 0xA1 && b <= 0xAC, b >= 0xAE && b <= 0xFF:
			// 已直映射
		default:
			add(b, 256+n)
			n++
		}
	}
	return m
}

var byteLevelReverse = byteLevelTable()

// byteLevelDecode 把 ByteLevel 编码字符串还原为 UTF-8 文本；无法映射的字符
// 按 UTF-8 原样保留（防御词表外的字面内容）。
func byteLevelDecode(s string) string {
	out := make([]byte, 0, len(s))
	direct := false
	for _, r := range s {
		if b, ok := byteLevelReverse[r]; ok {
			out = append(out, b)
		} else {
			// 词表中出现非 ByteLevel 字符（特殊注入等）：整体走直通路径
			direct = true
			break
		}
	}
	if !direct {
		return string(out)
	}
	var sb strings.Builder
	for _, r := range s {
		if b, ok := byteLevelReverse[r]; ok {
			sb.WriteByte(b)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
