// Package ooxml provides a minimal reader for OOXML packages (OPC, ECMA-376
// Part 2): zip container, part naming conventions, relationships, and
// [Content_Types].xml parsing. Ported semantics reference craft-libs/craft-opc
// (MIT OR Apache-2.0), see NOTICE.
package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/sizecap"
)

// ErrSizeCap marks reads rejected because a part exceeded MaxPart or the
// remaining MaxTotal budget. Streaming callers must propagate this error
// instead of treating it as XML truncation.
var ErrSizeCap = fmt.Errorf("%w (ooxml part)", sizecap.Err)

// Limits caps resource usage to prevent exhaustion.
type Limits struct {
	MaxEntries int   // max zip entry count
	MaxPart    int64 // max uncompressed bytes per part
	MaxTotal   int64 // max total bytes of all parts read
}

// DefaultLimits returns the default caps (aligned with craft-xlsx's magnitude, slightly conservative).
func DefaultLimits() Limits {
	return Limits{MaxEntries: 20_000, MaxPart: 256 << 20, MaxTotal: 512 << 20}
}

// Package is an opened OPC package. Part names are compared per the OPC
// convention: `\` treated as `/`, leading `/` stripped, ASCII case-insensitive.
// It is not safe for concurrent use: the cumulative read budget fields
// (read, streamCharged) are updated without synchronization.
type Package struct {
	files         map[string]*zip.File
	names         []string // actual spellings in the package, in files insertion order
	rootRels      Rels
	ct            *ContentTypes
	rels          map[string]Rels // part relationships cache, keyed by normalized part name
	streamCharged map[string]bool // parts already charged to MaxTotal via OpenPart
	read          int64
	limits        Limits
}

// Open parses OPC package bytes. Rejects immediately if entry count exceeds the cap.
func Open(data []byte, limits Limits) (*Package, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("ooxml: open zip: %w", err)
	}
	if len(zr.File) > limits.MaxEntries {
		return nil, fmt.Errorf("ooxml: zip entry count %d exceeds cap %d", len(zr.File), limits.MaxEntries)
	}
	p := &Package{
		files:  make(map[string]*zip.File, len(zr.File)),
		rels:   map[string]Rels{},
		limits: limits,
	}
	for _, f := range zr.File {
		key := NormalizeName(f.Name)
		if _, dup := p.files[key]; dup {
			continue // duplicate entries: keep the first
		}
		p.files[key] = f
		p.names = append(p.names, f.Name)
	}

	// Root relationships and content types: treat missing as empty; the package remains readable.
	if root, err := p.Part(RelsPackagePath); err == nil {
		p.rootRels = parseRels(root, "", p.has)
	}
	if ct, err := p.Part("[Content_Types].xml"); err == nil {
		p.ct = parseContentTypes(ct)
	}
	return p, nil
}

// NormalizeName normalizes a part name into a comparison key.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "/"))
}

// has reports whether the part exists in the package (normalized comparison).
func (p *Package) has(name string) bool {
	_, ok := p.files[NormalizeName(name)]
	return ok
}

// Has reports whether the part exists in the package.
func (p *Package) Has(name string) bool { return p.has(name) }

// Names returns the actual spellings of parts in the package.
func (p *Package) Names() []string { return p.names }

// PartSize reports a part's uncompressed size from the zip directory without
// reading its payload.
func (p *Package) PartSize(name string) (int64, bool) {
	f, ok := p.files[NormalizeName(name)]
	if !ok {
		return 0, false
	}
	return int64(f.UncompressedSize64), true
}

// ContentTypeOf returns the declared content type of a part from
// [Content_Types].xml (Override first, Default extension fallback), or "" when
// undeclared.
func (p *Package) ContentTypeOf(part string) string {
	if p.ct == nil {
		return ""
	}
	return p.ct.Of(part)
}

// Part reads part bytes, bounded by MaxPart and MaxTotal.
func (p *Package) Part(name string) ([]byte, error) {
	f, ok := p.files[NormalizeName(name)]
	if !ok {
		return nil, fmt.Errorf("ooxml: part not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("ooxml: open part %s: %w", name, err)
	}
	defer rc.Close()

	limit := p.limits.MaxPart
	if remain := p.limits.MaxTotal - p.read; remain < limit {
		limit = remain
	}
	hint := int64(f.UncompressedSize64)
	if hint > limit { // claimed size exceeds the cap we will reject anyway: do not preallocate
		hint = 0
	}
	data, err := readAllHint(io.LimitReader(rc, limit+1), hint)
	if err != nil {
		return nil, fmt.Errorf("ooxml: read part %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s", ErrSizeCap, name)
	}
	p.read += int64(len(data))
	return data, nil
}

// OpenPart opens a named part as a bounded stream without buffering it in
// memory. MaxPart bounds the bytes delivered by one stream; MaxTotal is
// charged once per part name (repeated streams of the same part — a metadata
// pre-pass followed by the parse pass — do not charge the budget twice). The
// caller must close the returned reader; the read error reports "part exceeds
// size cap" when the stream crosses its limit.
func (p *Package) OpenPart(name string) (io.ReadCloser, error) {
	key := NormalizeName(name)
	f, ok := p.files[key]
	if !ok {
		return nil, fmt.Errorf("ooxml: part not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("ooxml: open part %s: %w", name, err)
	}
	charge := !p.streamCharged[key]
	if charge {
		if p.streamCharged == nil {
			p.streamCharged = map[string]bool{}
		}
		p.streamCharged[key] = true
	}
	limit := p.limits.MaxPart
	if charge {
		if remain := p.limits.MaxTotal - p.read; remain < limit {
			if remain < 0 {
				limit = 0
			} else {
				limit = remain
			}
		}
	}
	return &partStream{rc: rc, p: p, name: name, limit: limit, charge: charge}, nil
}

// partStream bounds a streaming part read by MaxPart (and by the remaining
// MaxTotal budget on the first open of a part), charging read bytes to the
// package on EOF or error.
type partStream struct {
	rc     io.ReadCloser
	p      *Package
	name   string
	limit  int64
	read   int64
	charge bool
}

func (s *partStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.limit >= 0 && s.read >= s.limit {
		var probe [1]byte
		for {
			n, err := s.rc.Read(probe[:])
			if n > 0 {
				return 0, fmt.Errorf("%w: %s", ErrSizeCap, s.name)
			}
			if err == io.EOF {
				return 0, io.EOF
			}
			if err != nil {
				return 0, err
			}
		}
	}
	buf := p
	if s.limit >= 0 {
		remain := s.limit - s.read
		if int64(len(buf)) > remain {
			if remain < int64(len(buf)-1) {
				buf = buf[:remain+1] // allow one byte past the limit to detect overflow
			}
		}
	}
	n, err := s.rc.Read(buf)
	if n > 0 {
		if s.limit >= 0 && s.read+int64(n) > s.limit {
			allowed := int(s.limit - s.read)
			s.read += int64(allowed)
			if s.charge {
				s.p.read += int64(allowed)
			}
			return allowed, fmt.Errorf("%w: %s", ErrSizeCap, s.name)
		}
		s.read += int64(n)
		if s.charge {
			s.p.read += int64(n)
		}
	}
	return n, err
}

func (s *partStream) Close() error { return s.rc.Close() }

// RootRels returns the package root relationships (_rels/.rels).
func (p *Package) RootRels() Rels { return p.rootRels }

// RelsOf returns a part's relationships part, cached per part.
func (p *Package) RelsOf(part string) Rels {
	key := NormalizeName(part)
	if rels, ok := p.rels[key]; ok {
		return rels
	}
	var rels Rels
	if data, err := p.Part(RelsPathFor(part)); err == nil {
		rels = parseRels(data, part, p.has)
	}
	p.rels[key] = rels
	return rels
}

// ByKind returns the internal target part name of the first relationship with the given kind (type URI tail segment).
func (p *Package) ByKind(rels Rels, kind string) (string, bool) {
	for _, r := range rels {
		if r.External || r.Kind() != kind {
			continue
		}
		return r.Target, true
	}
	return "", false
}

// XMLPart reads a named XML part for streaming scanners.
func (p *Package) XMLPart(name string) ([]byte, error) {
	return p.Part(name)
}

// DecodeXMLTokenize is shared by subpackages: feeds XML bytes to a callback
// token by token. Errors are returned; callers tolerate truncation as needed.
func DecodeXMLTokenize(data []byte, each func(*xml.Decoder, xml.Token) error) error {
	return DecodeXMLTokenizeReader(bytes.NewReader(data), each)
}

// DecodeXMLTokenizeReader is DecodeXMLTokenize over a streaming reader.
func DecodeXMLTokenizeReader(r io.Reader, each func(*xml.Decoder, xml.Token) error) error {
	dec := xml.NewDecoder(r)
	dec.Strict = false // OOXML generators commonly have malformed entities; parse leniently
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := each(dec, tok); err != nil {
			return err
		}
	}
}

// pathDir returns the directory of a part name: "xl/workbook.xml" -> "xl"; empty if no directory.
func pathDir(part string) string {
	part = strings.TrimPrefix(part, "/")
	if i := strings.LastIndex(part, "/"); i >= 0 {
		return part[:i]
	}
	return ""
}

// PathBase returns the last segment of a part name.
func PathBase(part string) string {
	if i := strings.LastIndex(part, "/"); i >= 0 {
		return part[i+1:]
	}
	return part
}

// PathJoin joins path segments with directory semantics.
func PathJoin(dir, name string) string {
	if dir == "" {
		return name
	}
	return path.Join(dir, name)
}

// readAllHint reads r until EOF (the caller has already wrapped r in its size
// limiter). hint is the central directory's stated uncompressed size: the
// buffer is preallocated from it so large parts do not go through io.ReadAll's
// doubling growth. A wrong/forged hint is harmless — the buffer still grows
// like io.ReadAll and the caller enforces the hard byte limit after the read.
func readAllHint(r io.Reader, hint int64) ([]byte, error) {
	capacity := int64(512)
	if hint > 0 {
		capacity = hint + 1 // one spare byte lets an exact-size file hit EOF without regrow
	}
	buf := make([]byte, 0, capacity)
	for {
		if len(buf) == cap(buf) {
			nb := make([]byte, len(buf), 2*cap(buf))
			copy(nb, buf)
			buf = nb
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return buf, err
		}
	}
}
