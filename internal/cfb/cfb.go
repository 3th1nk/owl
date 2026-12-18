// Package cfb reads OLE2 Compound File Binary ([MS-CFB]) containers shared by
// legacy binary Office (.doc/.xls/.ppt) backends. It implements only the minimal
// read path: FAT/DIFAT chains, directory entries, and regular/Mini stream extraction.
package cfb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

var signature = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

const (
	endOfChain = 0xFFFFFFFE
	freeSect   = 0xFFFFFFFF
	noStream   = 0xFFFFFFFF
)

// File is an opened compound document.
type File struct {
	data         []byte
	majorVersion uint16
	sectorSize   int
	miniSector   int
	miniCutoff   uint32
	fat          []uint32
	miniFAT      []uint32
	dirs         []dirEntry
	rootStream   []byte
	streamByName map[string][]byte
}

type dirEntry struct {
	name  string
	typ   byte // 1=storage, 2=stream, 5=root
	start uint32
	size  uint64
	child uint32
	left  uint32
	right uint32
}

// Kind identifies the Office application type carried by a compound document:
// "doc", "xls", "ppt", or empty.
func Kind(data []byte) string {
	f, err := Open(data)
	if err != nil {
		return ""
	}
	names := f.Names()
	for _, n := range names {
		switch strings.ToLower(n) {
		case "worddocument":
			return "doc"
		case "workbook", "book":
			return "xls"
		case "powerpoint document":
			return "ppt"
		}
	}
	return ""
}

// Open parses a compound document container and builds the stream index.
func Open(data []byte) (*File, error) {
	if len(data) < 512 || !bytes.Equal(data[:8], signature) {
		return nil, errors.New("cfb: invalid header signature")
	}
	secShift := binary.LittleEndian.Uint16(data[0x1E:])
	miniShift := binary.LittleEndian.Uint16(data[0x20:])
	if secShift < 7 || secShift > 16 {
		return nil, fmt.Errorf("cfb: invalid sector size exponent %d", secShift)
	}
	if miniShift < 3 || miniShift > secShift {
		return nil, fmt.Errorf("cfb: invalid mini sector index %d", miniShift)
	}
	f := &File{
		data:         data,
		majorVersion: binary.LittleEndian.Uint16(data[0x1A:]),
		sectorSize:   1 << secShift,
		miniSector:   1 << miniShift,
		miniCutoff:   binary.LittleEndian.Uint32(data[0x38:]),
		streamByName: map[string][]byte{},
	}
	if f.miniCutoff == 0 {
		f.miniCutoff = 4096
	}
	if err := f.readFAT(); err != nil {
		return nil, err
	}
	if err := f.readDirs(); err != nil {
		return nil, err
	}
	if err := f.readMiniFAT(); err != nil {
		return nil, err
	}
	// The root directory entry's stream is the mini stream container.
	for _, d := range f.dirs {
		if d.typ == 5 {
			b, err := f.readRegular(d.start, d.size)
			if err != nil {
				return nil, fmt.Errorf("cfb: read mini stream: %w", err)
			}
			f.rootStream = b
			break
		}
	}
	return f, nil
}

// Names returns all stream names.
func (f *File) Names() []string {
	out := make([]string, 0, len(f.dirs))
	for _, d := range f.dirs {
		if d.typ == 2 {
			out = append(out, d.name)
		}
	}
	return out
}

// Stream reads stream bytes by name (case-insensitive).
func (f *File) Stream(name string) ([]byte, error) {
	key := strings.ToLower(name)
	for _, d := range f.dirs {
		if d.typ != 2 || strings.ToLower(d.name) != key {
			continue
		}
		var (
			b   []byte
			err error
		)
		if int(d.size) < int(f.miniCutoff) {
			b, err = f.readMini(d.start, d.size)
		} else {
			b, err = f.readRegular(d.start, d.size)
		}
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	return nil, fmt.Errorf("cfb: stream not found: %s", name)
}

// Has reports whether a stream with the given name exists.
func (f *File) Has(name string) bool {
	key := strings.ToLower(name)
	for _, d := range f.dirs {
		if d.typ == 2 && strings.ToLower(d.name) == key {
			return true
		}
	}
	return false
}

// readFAT assembles the FAT sector table (including the DIFAT extension chain).
func (f *File) readFAT() error {
	headerEntries := 109
	difat := make([]uint32, 0, headerEntries)
	for i := 0; i < headerEntries; i++ {
		id := binary.LittleEndian.Uint32(f.data[0x4C+i*4:])
		if id != freeSect {
			difat = append(difat, id)
		}
	}
	next := binary.LittleEndian.Uint32(f.data[0x44:])
	seen := map[uint32]bool{}
	for next != endOfChain && next != freeSect && next != 0 {
		if seen[next] || len(difat) > 1<<20 {
			return errors.New("cfb: DIFAT chain cycle")
		}
		seen[next] = true
		off := f.sectorOffset(next)
		if off < 0 || off+f.sectorSize > len(f.data) {
			return errors.New("cfb: DIFAT sector out of range")
		}
		sec := f.data[off : off+f.sectorSize]
		n := f.sectorSize/4 - 1
		for i := 0; i < n; i++ {
			id := binary.LittleEndian.Uint32(sec[i*4:])
			if id != freeSect {
				difat = append(difat, id)
			}
		}
		next = binary.LittleEndian.Uint32(sec[n*4:])
	}
	per := f.sectorSize / 4
	f.fat = make([]uint32, 0, len(difat)*per)
	for _, sid := range difat {
		off := f.sectorOffset(sid)
		if off < 0 || off+f.sectorSize > len(f.data) {
			return errors.New("cfb: FAT sector out of range")
		}
		sec := f.data[off : off+f.sectorSize]
		for i := 0; i < per; i++ {
			f.fat = append(f.fat, binary.LittleEndian.Uint32(sec[i*4:]))
		}
	}
	return nil
}

// readDirs parses all 128-byte directory entries along the directory chain.
func (f *File) readDirs() error {
	start := binary.LittleEndian.Uint32(f.data[0x30:])
	raw, err := f.readRegular(start, 0)
	if err != nil {
		return fmt.Errorf("cfb: read directory stream: %w", err)
	}
	for i := 0; i+128 <= len(raw); i += 128 {
		e := raw[i : i+128]
		typ := e[0x42]
		if typ == 0 {
			continue
		}
		d := dirEntry{
			typ:   typ,
			left:  binary.LittleEndian.Uint32(e[0x44:]),
			right: binary.LittleEndian.Uint32(e[0x48:]),
			child: binary.LittleEndian.Uint32(e[0x4C:]),
			start: binary.LittleEndian.Uint32(e[0x74:]),
			size:  binary.LittleEndian.Uint64(e[0x78:]),
		}
		// In v3 directory entries the high 4 bytes of size are undefined (possibly
		// garbage); use only the low 32 bits.
		if f.majorVersion == 3 {
			d.size = uint64(binary.LittleEndian.Uint32(e[0x78:]))
		}
		nameLen := int(binary.LittleEndian.Uint16(e[0x40:]))
		if nameLen >= 2 && nameLen <= 64 {
			u := make([]uint16, 0, nameLen/2-1)
			for j := 0; j+1 < nameLen-1 && j+1 < 64; j += 2 {
				u = append(u, binary.LittleEndian.Uint16(e[j:]))
			}
			d.name = string(utf16.Decode(u))
		}
		f.dirs = append(f.dirs, d)
	}
	return nil
}

// readMiniFAT reads the Mini FAT chain.
func (f *File) readMiniFAT() error {
	start := binary.LittleEndian.Uint32(f.data[0x3C:])
	if start == endOfChain || start == freeSect || start == 0 {
		return nil
	}
	raw, err := f.readRegular(start, 0)
	if err != nil {
		return fmt.Errorf("cfb: read MiniFAT: %w", err)
	}
	for i := 0; i+4 <= len(raw); i += 4 {
		f.miniFAT = append(f.miniFAT, binary.LittleEndian.Uint32(raw[i:]))
	}
	return nil
}

func (f *File) sectorOffset(sid uint32) int {
	return int(sid+1) * f.sectorSize
}

// readChain concatenates sectors along a FAT/MiniFAT chain; size 0 means read the entire chain.
func (f *File) readChain(start uint32, size uint64, mini bool) ([]byte, error) {
	table := f.fat
	ss := f.sectorSize
	base := f.data
	if mini {
		table = f.miniFAT
		ss = f.miniSector
		base = f.rootStream
	}
	var out []byte
	seen := map[uint32]bool{}
	cur := start
	limit := len(base)
	if size > 0 && int(size) <= len(base) {
		limit = int(size)
	}
	for cur != endOfChain && cur != freeSect {
		if int(cur) >= len(table) {
			return nil, errors.New("cfb: sector chain points outside the table")
		}
		if seen[cur] {
			return nil, errors.New("cfb: sector chain cycle")
		}
		seen[cur] = true
		var off int
		if mini {
			off = int(cur) * ss
		} else {
			off = f.sectorOffset(cur)
		}
		if off < 0 || off+ss > len(base) {
			if size > 0 && off < limit && off < len(base) {
				out = append(out, base[off:minInt(off+ss, len(base))]...)
				break
			}
			return nil, errors.New("cfb: sector out of range")
		}
		out = append(out, base[off:off+ss]...)
		if size > 0 && len(out) >= limit {
			out = out[:limit]
			break
		}
		cur = table[cur]
	}
	if size > 0 {
		if uint64(len(out)) < size {
			return out, nil // tolerant: return truncated stream with available bytes
		}
		out = out[:size]
	}
	return out, nil
}

func (f *File) readRegular(start uint32, size uint64) ([]byte, error) {
	if start == endOfChain || start == freeSect {
		return nil, nil
	}
	return f.readChain(start, size, false)
}

func (f *File) readMini(start uint32, size uint64) ([]byte, error) {
	if start == endOfChain || start == freeSect || start == noStream {
		return nil, nil
	}
	if len(f.rootStream) == 0 {
		return f.readRegular(start, size)
	}
	return f.readChain(start, size, true)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
