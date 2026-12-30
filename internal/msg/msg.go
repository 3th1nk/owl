// Package msg reads Outlook MSG ([MS-OXMSG]) messages: compound-file property
// streams, recipients, attachments, and the compressed-RTF ([MS-OXRTFCP])
// body. It covers the common tags written by Outlook/Exchange; named-property
// resolution and signing/encryption are out of scope.
package msg

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/cfb"
	"golang.org/x/text/encoding/charmap"
)

const (
	attachRootPath    = "__attach_version1.0_#00000000"
	recipRootPath     = "__recip_version1.0_#00000000"
	substgPrefix      = "__substg1.0_"
	streamNameid      = "__name_id_version1.0" // presence marks a MSG named-property database
	substgMagicPrefix = "__substg"             // any property-ish stream name
)

// Property type codes (low 12 bits of the stream-name suffix).
const (
	typeInt16    = 0x002
	typeInt32    = 0x003
	typeBool     = 0x00B
	typeString   = 0x01E // codepage-encoded
	typeUnicode  = 0x01F // UTF-16LE
	typeBinary   = 0x102
	typeFileTime = 0x040
	typeMask     = 0xFFF
	// Multi-value variants (101F/1102/...) keep their value type in bit 12+;
	// they are not decoded in this package.
)

// Attachment is one parsed MSG attachment.
type Attachment struct {
	Name string // long filename, falling back to the short one
	MIME string
	Data []byte
}

// Recipient is one message recipient (or the sender, when Type==1).
type Recipient struct {
	Name     string
	AddrType string
	Email    string
	Type     int // PidTagRecipientType: 1=sender, 2=to, 3=cc, 4=bcc
}

// Message is a parsed MSG payload: header fields, body (in whichever of the
// three body encodings the message carries) and attachments.
type Message struct {
	Subject     string
	SenderName  string
	To          []Recipient
	Cc          []Recipient
	SubmitTime  time.Time
	BodyText    []byte
	BodyHTML    []byte
	BodyRTF     []byte // decompressed; nil when absent or undecodable
	Attachments []Attachment
}

// Parse decodes an MSG compound file into a Message.
func Parse(data []byte) (*Message, error) {
	f, err := cfb.Open(data)
	if err != nil {
		return nil, fmt.Errorf("msg: %w", err)
	}
	m := &Message{}
	codepage := uint32(1252)
	if raw, err := f.StorageStream("", "__substg1.0_3ffd0102"); err == nil && len(raw) >= 4 {
		codepage = binary.LittleEndian.Uint32(raw[:4])
	}
	getString := func(tag uint32, path string) string {
		for _, suffix := range []uint32{0x001F, 0x001E} {
			raw, err := f.StorageStream(path, fmt.Sprintf("%s%04X%04X", substgPrefix, tag, suffix))
			if err != nil {
				continue
			}
			if suffix == 0x001F {
				return decodeUTF16(raw)
			}
			return decodeCodepage(raw, codepage)
		}
		return ""
	}
	getBinary := func(tag uint32, path string) []byte {
		raw, err := f.StorageStream(path, fmt.Sprintf("%s%04X%04X", substgPrefix, tag, 0x0102))
		if err != nil {
			return nil
		}
		return raw
	}

	m.Subject = getString(0x0037, "")
	m.SenderName = getString(0x0042, "")
	if raw := getBinary(0x0039, ""); len(raw) == 8 {
		m.SubmitTime = fileTime(raw[:8])
	}
	m.BodyText = []byte(getString(0x1000, ""))
	m.BodyHTML = getBinary(0x1013, "")
	if rtf := getBinary(0x1009, ""); len(rtf) > 0 {
		if out, err := decompressRTF(rtf); err == nil {
			m.BodyRTF = out
		}
	}
	// Recipients: one storage each, tree order. RecipientType groups To/Cc/Bcc.
	for _, e := range storageChildren(f, recipRootPath) {
		path := recipRootPath + "/" + e.Name
		r := Recipient{
			Name:     getString(0x3001, path),
			AddrType: getString(0x3002, path),
			Email:    getString(0x3003, path),
		}
		if raw := getBinary(0x0C15, path); len(raw) >= 2 {
			r.Type = int(binary.LittleEndian.Uint16(raw[:2]))
		}
		if r.Name == "" && r.Email == "" && r.Type == 0 {
			continue // empty placeholder storage
		}
		if r.Type == 0 {
			r.Type = 2
		}
		switch r.Type {
		case 3:
			m.Cc = append(m.Cc, r)
		default:
			m.To = append(m.To, r)
		}
	}
	// Attachments: one storage each, tree order.
	for _, e := range storageChildren(f, attachRootPath) {
		path := attachRootPath + "/" + e.Name
		a := Attachment{
			Name: getString(0x3707, path),
			MIME: getString(0x370E, path),
		}
		if a.Name == "" {
			a.Name = getString(0x3704, path)
		}
		a.Data = getBinary(0x3701, path)
		if a.Name == "" && a.Data == nil {
			continue
		}
		if a.Name == "" {
			a.Name = fmt.Sprintf("attachment-%d.bin", len(m.Attachments)+1)
		}
		m.Attachments = append(m.Attachments, a)
	}
	return m, nil
}

// IsMSG reports whether a CFB payload is an MSG message (named-property
// database plus at least one property stream) rather than a legacy Office
// document.
func IsMSG(data []byte) bool {
	f, err := cfb.Open(data)
	if err != nil {
		return false
	}
	hasNameID := false
	hasProps := false
	for _, n := range f.Names() {
		ln := strings.ToLower(n)
		if ln == streamNameid {
			hasNameID = true
		}
		if strings.HasPrefix(ln, substgMagicPrefix) && len(n) >= len("__substg1.0_0037001F") {
			hasProps = true
		}
	}
	return hasNameID && hasProps
}

func storageChildren(f *cfb.File, path string) []cfb.Entry {
	entries, err := f.Entries(path)
	if err != nil {
		return nil
	}
	var out []cfb.Entry
	for _, e := range entries {
		if e.IsStorage {
			out = append(out, e)
		}
	}
	return out
}

func decodeUTF16(raw []byte) string {
	u := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		u = append(u, binary.LittleEndian.Uint16(raw[i:]))
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00")
}

func decodeCodepage(raw []byte, codepage uint32) string {
	if codepage == 65001 {
		return string(raw)
	}
	// Only the common Western codepage maps without a table; other codepages
	// fall back to Latin-1 approximation (best effort, flagged upstream).
	if codepage == 1252 || codepage == 0 {
		out, err := charmap.Windows1252.NewDecoder().Bytes(raw)
		if err == nil {
			return string(out)
		}
	}
	return string(raw)
}

// fileTime converts a FILETIME (100ns units since 1601-01-01) to time.Time.
func fileTime(raw []byte) time.Time {
	if len(raw) < 8 {
		return time.Time{}
	}
	ns := int64(binary.LittleEndian.Uint64(raw))
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, (ns-116444736000000000)*100).UTC()
}

// LZFu decompression state per [MS-OXRTFCP]: the initial dictionary is a
// fixed 207-byte RTF preamble padded with spaces; tokens reference it as a
// 4096-byte circular buffer.
var rtfInitDict = []byte("{\\rtf1\\ansi\\mac\\deff0\\deftab720{\\fonttbl;}{\\f0\\fnil \\froman \\fswiss \\fmodern \\fscript \\fdecor MS Sans SerifSymbolArialTimes New RomanCourier{\\colortbl\\red0\\green0\\blue0\r\n\\par \\pard\\plain\\f0\\fs20\\b\\i\\u\\tab\\tx")

const rtfMaxDict = 4096

// decompressRTF decodes a PidTagRtfCompressed stream ([MS-OXRTFCP] RTF
// Compression Algorithm). The 4-byte CRC is not verified (tolerant read).
func decompressRTF(data []byte) ([]byte, error) {
	if len(data) < 16 {
		return nil, errors.New("msg: compressed rtf stream too short")
	}
	compSize := int(binary.LittleEndian.Uint32(data[:4]))
	compType := string(data[8:12])
	body := data[16:] // header: comp/raw size (4B each) + magic (4B) + CRC (4B)
	if compSize >= 12 && compSize-12 <= len(body) {
		body = body[:compSize-12]
	}
	switch compType {
	case "MELA": // uncompressed
		return body, nil
	case "LZFu":
	default:
		return nil, fmt.Errorf("msg: unknown rtf compression type %q", compType)
	}
	dict := make([]byte, rtfMaxDict)
	copy(dict, rtfInitDict)
	for i := len(rtfInitDict); i < rtfMaxDict; i++ {
		dict[i] = ' '
	}
	write := len(rtfInitDict)
	out := make([]byte, 0, len(body)*4)
	pos := 0
	done := false
	for pos < len(body) && !done {
		flags := body[pos]
		pos++
		for bit := 0; bit < 8 && pos < len(body) && !done; bit++ {
			if flags&(1<<bit) != 0 {
				if pos+2 > len(body) {
					done = true
					break
				}
				token := uint16(body[pos])<<8 | uint16(body[pos+1])
				pos += 2
				offset := int(token >> 4)
				length := int(token&0xF) + 2
				if write == offset {
					done = true // end-of-data marker: dictionary write head meets the reference
					break
				}
				for step := 0; step < length; step++ {
					c := dict[(offset+step)%rtfMaxDict]
					out = append(out, c)
					dict[write] = c
					write = (write + 1) % rtfMaxDict
				}
			} else {
				c := body[pos]
				pos++
				out = append(out, c)
				dict[write] = c
				write = (write + 1) % rtfMaxDict
			}
		}
	}
	return out, nil
}
