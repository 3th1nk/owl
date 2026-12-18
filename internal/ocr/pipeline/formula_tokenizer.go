// UniMERNet-style BPE vocabulary decoding (PP-FormulaNet series).
//
// Vocabulary data is read from tokenizer.json in the model directory (extracted by
// tools/gen-formula-tokenizer.py from inference.yml's character_dict.fast_tokenizer_file):
// vocab is the token->id map (ByteLevel encoded form, 'Ġ' represents space),
// added_tokens is the special token list. Decoding follows MinerU's
// UniMERNetDecode.token2str: truncate at the first EOS (2), skip_special_tokens,
// ByteLevel reverse decode to UTF-8.
package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// FormulaTokenizer is the BPE vocabulary and special token table.
type FormulaTokenizer struct {
	id2tok  []string     // id -> token string
	special map[int]bool // ids with special=true in added_tokens
}

type formulaTokenizerFile struct {
	Vocab       map[string]int `json:"vocab"`
	AddedTokens []struct {
		ID      int    `json:"id"`
		Content string `json:"content"`
		Special bool   `json:"special"`
	} `json:"added_tokens"`
}

// LoadFormulaTokenizer reads tokenizer.json from the model directory.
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

// bosTokenID/eosTokenID are fixed for UniMERNet (<s>=0, </s>=2).
const (
	FormulaBOSID = 0
	FormulaEOSID = 2
)

// Decode converts a token id sequence back to LaTeX text: truncate at the first
// EOS (inclusive), skip special tokens, ByteLevel reverse decode to UTF-8.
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

// byteLevelTable builds the reverse table of GPT-2 bytes_to_unicode:
// ByteLevel character -> original byte.
func byteLevelTable() map[rune]byte {
	m := make(map[rune]byte, 256)
	add := func(b int, r rune) { m[r] = byte(b) }
	// byte-typed loop variables overflow at 0xFF and wrap to 0 (infinite loop); always use int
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
			// already mapped directly
		default:
			add(b, 256+n)
			n++
		}
	}
	return m
}

var byteLevelReverse = byteLevelTable()

// byteLevelDecode restores a ByteLevel-encoded string to UTF-8 text; unmappable
// characters are kept as-is (defensive against literal content outside the vocab).
func byteLevelDecode(s string) string {
	out := make([]byte, 0, len(s))
	direct := false
	for _, r := range s {
		if b, ok := byteLevelReverse[r]; ok {
			out = append(out, b)
		} else {
			// non-ByteLevel characters appear in vocab (special injection etc.): take the pass-through path for the whole string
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
