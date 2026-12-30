package owl

// MSG/ZIP container tests: fixtures are built programmatically — a minimal
// CFB writer produces MSG samples (property streams + attachment storages),
// and archive/zip builds ZIP samples. Recursive cases reuse testdata/xlsx as
// the attachment payload.

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/msg"
)

// cfbNode is one directory tree node for the minimal CFB writer.
type cfbNode struct {
	name     string
	data     []byte // stream payload (nil for storages)
	children []cfbNode
}

// writeCFB serializes nodes as a minimal v3 compound file: no mini stream
// (miniCutoff=1 keeps every stream on regular sectors), sibling chains via
// right links, first child via the child ID. Streams are contiguous sector
// runs, which keeps the FAT rebuild exact. The reader accepts the result;
// format rules this writer skips (red-black balancing, mini streams) are not
// exercised by the reader.
func writeCFB(t *testing.T, rootChildren []cfbNode) []byte {
	t.Helper()
	const sec = 512
	type entry struct {
		name    string
		typ     byte
		data    []byte
		childID int
		rightID int
		start   uint32
	}
	var entries []entry
	var flatten func(nodes []cfbNode) int
	flatten = func(nodes []cfbNode) int {
		first, prev := -1, -1
		for _, n := range nodes {
			id := len(entries)
			e := entry{name: n.name, data: n.data, childID: -1, rightID: -1}
			if len(n.children) > 0 {
				e.typ = 1
			} else {
				e.typ = 2
			}
			entries = append(entries, e)
			if prev >= 0 {
				entries[prev].rightID = id
			} else {
				first = id
			}
			prev = id
			if len(n.children) > 0 {
				entries[id].childID = flatten(n.children)
			}
		}
		return first
	}
	rootChild := flatten(rootChildren)
	entries = append([]entry{{name: "Root Entry", typ: 5, childID: rootChild + 1}}, entries...)
	for i := 1; i < len(entries); i++ {
		if entries[i].childID >= 0 {
			entries[i].childID++
		}
		if entries[i].rightID >= 0 {
			entries[i].rightID++
		}
	}

	var sectors [][]byte
	var runs [][2]uint32
	nextSector := uint32(0) // sector ids occupy the contiguous run space
	alloc := func(data []byte) uint32 {
		if len(data) == 0 {
			return 0xFFFFFFFE
		}
		count := uint32((len(data) + sec - 1) / sec)
		padded := make([]byte, count*sec)
		copy(padded, data)
		id := nextSector
		nextSector += count
		sectors = append(sectors, padded)
		runs = append(runs, [2]uint32{id, count})
		return id
	}
	var dirData []byte
	for i := range entries {
		e := &entries[i]
		var b [128]byte
		for j, r := range e.name { // directory names are UTF-16LE ([MS-CFB] 2.6.1)
			binary.LittleEndian.PutUint16(b[j*2:], uint16(r))
		}
		binary.LittleEndian.PutUint16(b[0x40:], uint16(2*len(e.name)+2))
		b[0x42] = e.typ
		binary.LittleEndian.PutUint32(b[0x44:], 0xFFFFFFFF) // left: flat sibling chain only
		binary.LittleEndian.PutUint32(b[0x48:], uint32(e.rightID))
		binary.LittleEndian.PutUint32(b[0x4C:], uint32(e.childID))
		e.start = alloc(e.data)
		binary.LittleEndian.PutUint32(b[0x74:], e.start)
		binary.LittleEndian.PutUint64(b[0x78:], uint64(len(e.data)))
		dirData = append(dirData, b[:]...)
	}
	for len(dirData)%sec != 0 {
		dirData = append(dirData, 0)
	}
	dirStart := alloc(dirData)
	entries[0].start = dirStart // the root's stream is the directory chain
	if len(dirData) >= 128 {
		t.Logf("dir[0] hex: % x", dirData[:128])
	}

	D := 0 // total sectors: each run contributes its own count
	for _, r := range runs {
		D += int(r[1])
	}
	F := 1
	t.Logf("writer: dirStart=%d D=%d F=%d sectors=%d dirDataLen=%d entries=%d", dirStart, D, F, len(sectors), len(dirData), len(entries))
	t.Logf("writer: D=%d entries=%d", D, len(entries))
	for (D+F)+F > F*128 {
		F++
	}
	fat := make([]uint32, D+F)
	for _, r := range runs {
		for i := uint32(0); i < r[1]; i++ {
			next := r[0] + i + 1
			if i == r[1]-1 {
				next = 0xFFFFFFFE
			}
			fat[r[0]+i] = next
		}
	}
	for i := 0; i < F; i++ {
		fat[D+i] = 0xFFFFFFFD
	}

	var buf bytes.Buffer
	buf.Write([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	buf.Write(make([]byte, 16)) // CLSID
	u16 := func(v uint16) { buf.Write([]byte{byte(v), byte(v >> 8)}) }
	u32 := func(v uint32) { buf.Write([]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}) }
	u16(0x003E)                // minor version
	u16(0x0003)                // major version (v3)
	u16(0xFFFE)                // byte order
	u16(9)                     // sector shift = 512
	u16(6)                     // mini sector shift = 64
	buf.Write(make([]byte, 6)) // 0x22 reserved
	u32(0)                     // 0x28 num directory sectors (v3: 0)
	u32(uint32(F))             // 0x2C num FAT sectors
	u32(dirStart)              // 0x30 first directory sector
	u32(0)                     // 0x34 transaction signature
	u32(1)                     // 0x38 mini cutoff = 1: all streams on regular sectors
	u32(0xFFFFFFFE)            // 0x3C first mini FAT sector
	u32(0)                     // 0x40 num mini FAT sectors
	u32(0xFFFFFFFE)            // 0x44 first DIFAT sector (none: the single FAT sector is listed in DIFAT[0])
	u32(0)                     // 0x48 num DIFAT sectors
	for i := 0; i < 109; i++ {
		if i == 0 {
			u32(uint32(D)) // DIFAT[0]: first FAT sector follows the data sectors
		} else {
			u32(0xFFFFFFFF)
		}
	}
	if pad := buf.Len() % sec; pad != 0 {
		buf.Write(make([]byte, sec-pad))
	}
	for _, s := range sectors {
		buf.Write(s)
	}
	for i := 0; i < F; i++ {
		for j := 0; j < 128; j++ {
			idx := i*128 + j
			if idx < len(fat) {
				u32(fat[idx])
			} else {
				u32(0xFFFFFFFF)
			}
		}
	}
	return buf.Bytes()
}

// buildMSG builds a minimal MSG compound file from the given property streams
// and attachment payloads.
func buildMSG(t *testing.T, subject, sender string, body []byte, attachments map[string][]byte) []byte {
	t.Helper()
	var root []cfbNode
	root = append(root, cfbNode{name: "__name_id_version1.0", data: []byte{0x02, 0, 0, 0, 0, 0, 0, 0}})
	utf16le := func(s string) []byte {
		out := make([]byte, 0, len(s)*2+2)
		for _, r := range s {
			out = append(out, byte(r), byte(r>>8))
		}
		return out
	}
	mk := func(tag string, payload []byte) cfbNode {
		return cfbNode{name: "__substg1.0_" + tag, data: payload}
	}
	root = append(root, mk("0037001F", utf16le(subject)))
	if sender != "" {
		root = append(root, mk("0042001F", utf16le(sender)))
	}
	root = append(root, mk("3ffd0102", []byte{0xE4, 0x04, 0, 0})) // codepage 1252
	if len(body) > 0 {
		root = append(root, mk("1000001F", utf16le(string(body))))
	}
	if len(attachments) > 0 {
		attach := cfbNode{name: "__attach_version1.0_#00000000"}
		i := 0
		for name, data := range attachments {
			i++
			attach.children = append(attach.children, cfbNode{
				name: "__substg1.0_00000000",
				children: []cfbNode{
					mk("3707001F", utf16le(name)),
					mk("37010102", data),
				},
			})
			_ = i
		}
		root = append(root, attach)
	}
	return writeCFB(t, root)
}

func TestParseMSG(t *testing.T) {
	xlsx, err := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatalf("attachment payload: %v", err)
	}
	data := buildMSG(t, "季度报价单", "李四", []byte("请查收报价。"), map[string][]byte{"quotes.xlsx": xlsx})
	doc, err := Parse(t.Context(), NewSource("mail.msg", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatMSG {
		t.Fatalf("format = %v, want msg (IsMSG=%v)", doc.Format, msg.IsMSG(data))
	}
	var subject, body bool
	var attachName string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "季度报价单" {
			subject = true
		}
		if n.Type == LabelText && strings.Contains(n.Text, "请查收报价") {
			body = true
		}
		if n.Attrs != nil && n.Attrs["msg.part"] == "attachment" {
			attachName = n.Text
		}
		return true
	})
	if !subject || !body {
		t.Errorf("subject=%v body=%v; want both", subject, body)
	}
	if attachName != "quotes.xlsx" {
		t.Errorf("attachment node = %q, want quotes.xlsx", attachName)
	}
	if len(doc.Media) != 1 {
		t.Errorf("media = %d, want 1", len(doc.Media))
	}
}

func osReadFile(name string) ([]byte, error) { return os.ReadFile(name) }
