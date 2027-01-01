package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/3th1nk/owl/internal/sizecap"
)

// tarFixture is one entry for the stdlib-writer tar builder.
type tarFixture struct {
	name   string
	data   []byte
	dir    bool
	link   string // symlink target
	format tar.Format
}

func buildTAR(t *testing.T, entries []tarFixture) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Format: e.format, ModTime: time.Unix(1700000000, 0)}
		switch {
		case e.dir:
			hdr.Typeflag = tar.TypeDir
		case e.link != "":
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.link
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(e.data))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar write header %s: %v", e.name, err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatalf("tar write %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	return buf.Bytes()
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func openContainer(t *testing.T, data []byte, limits Limits) Container {
	t.Helper()
	c, err := Open(context.Background(), data, limits)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return c
}

// bz2Fixture returns the committed bzip2 tar (the stdlib has no bzip2
// writer): docs/, docs/data.csv, docs/readme.md and 空目录/, built once with
// `/usr/bin/tar --format=ustar -cf sample.tar docs 空目录 && bzip2 -9 sample.tar`.
func bz2Fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../testdata/tar/sample-bz2.tar.bz2")
	if err != nil {
		t.Fatalf("bzip2 fixture: %v", err)
	}
	return data
}

func entryNames(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = fmt.Sprintf("%d:%s(dir=%v,size=%d,comp=%d)", e.ID, e.Name, e.IsDir, e.Size, e.CompressedSize)
	}
	return out
}

// TestTarListingParity: the same entries listed and read identically as tar
// and tar.gz (archive order, directories, CJK name, symlink skipped); the
// bzip2 fixture reads back its committed content.
func TestTarListingParity(t *testing.T) {
	fixtures := []tarFixture{
		{name: "b.txt", data: []byte("second")},
		{name: "sub/", dir: true},
		{name: "a.txt", data: []byte("first")},
		{name: "报价单.txt", data: []byte("报价")},
		{name: "empty.txt"},
		{name: "link", link: "a.txt"},
	}
	want := []string{"1:b.txt(dir=false,size=6,comp=6)", "2:sub/(dir=true,size=0,comp=0)", "3:a.txt(dir=false,size=5,comp=5)",
		"4:报价单.txt(dir=false,size=6,comp=6)", "5:empty.txt(dir=false,size=0,comp=0)"}
	wantGZ := []string{"1:b.txt(dir=false,size=6,comp=0)", "2:sub/(dir=true,size=0,comp=0)", "3:a.txt(dir=false,size=5,comp=0)",
		"4:报价单.txt(dir=false,size=6,comp=0)", "5:empty.txt(dir=false,size=0,comp=0)"}
	plain := buildTAR(t, fixtures)
	cases := []struct {
		data []byte
		kind Kind
		want []string
	}{
		{plain, Tar, want},
		{gzipBytes(t, plain), TarGZip, wantGZ},
	}
	for _, tc := range cases {
		if kind, ok := Sniff(tc.data); !ok || kind != tc.kind {
			t.Fatalf("%s: Sniff = %v, %v", tc.kind, kind, ok)
		}
		c := openContainer(t, tc.data, Limits{})
		if c.Kind() != tc.kind {
			t.Fatalf("kind = %v, want %v", c.Kind(), tc.kind)
		}
		if got := entryNames(c.Entries()); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: entries = %v", tc.kind, got)
		}
		if len(c.Entries()) != 5 {
			t.Fatalf("%s: %d entries, want 5 (symlink skipped)", tc.kind, len(c.Entries()))
		}
		for _, tc2 := range []struct {
			id   int
			want string
		}{{1, "second"}, {3, "first"}, {4, "报价"}, {5, ""}} {
			name, payload, err := c.ReadEntry(context.Background(), tc2.id)
			if err != nil || string(payload) != tc2.want {
				t.Errorf("%s: ReadEntry(%d) = %q, %q, %v; want %q", tc.kind, tc2.id, name, payload, err, tc2.want)
			}
		}
		if _, _, err := c.ReadEntry(context.Background(), 2); err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Errorf("%s: directory error = %v", tc.kind, err)
		}
		if _, _, err := c.ReadEntry(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("%s: range error = %v", tc.kind, err)
		}
		if got := c.Entries()[0].Modified.Format("2006-01-02 15:04:05 MST"); got != "2023-11-14 22:13:20 UTC" {
			t.Errorf("%s: modified = %q, want the header mtime in UTC", tc.kind, got)
		}
	}
	// The bzip2 fixture.
	bz2 := bz2Fixture(t)
	if kind, ok := Sniff(bz2); !ok || kind != TarBZip2 {
		t.Fatalf("bzip2 fixture: Sniff = %v, %v", kind, ok)
	}
	c := openContainer(t, bz2, Limits{})
	if got := entryNames(c.Entries()); strings.Join(got, "|") != "1:docs/(dir=true,size=0,comp=0)|2:docs/data.csv(dir=false,size=8,comp=0)|3:docs/readme.md(dir=false,size=44,comp=0)|4:空目录/(dir=true,size=0,comp=0)" {
		t.Errorf("bzip2 entries = %v", got)
	}
	if name, payload, err := c.ReadEntry(context.Background(), 2); err != nil || name != "docs/data.csv" || string(payload) != "a,b\n1,2\n" {
		t.Errorf("bzip2 ReadEntry(2) = %q, %q, %v", name, payload, err)
	}
}

// TestTarWalk: one pass in archive order with the same payloads ReadEntry
// returns; directories are not visited; an over-cap entry is reported through
// fn and the walk continues.
func TestTarWalk(t *testing.T) {
	fixtures := []tarFixture{
		{name: "d/", dir: true},
		{name: "a.txt", data: []byte("alpha")},
		{name: "big.bin", data: bytes.Repeat([]byte("x"), 1000)},
		{name: "b.txt", data: []byte("beta")},
	}
	plain := buildTAR(t, fixtures)
	for _, data := range [][]byte{plain, gzipBytes(t, plain)} {
		c := openContainer(t, data, Limits{MaxEntry: 100})
		var names, failed []string
		err := c.Walk(context.Background(), func(e Entry, payload []byte, err error) error {
			names = append(names, e.Name)
			if err != nil {
				failed = append(failed, e.Name)
			} else if int64(len(payload)) != e.Size {
				t.Errorf("%s: %s payload = %d bytes, want %d", c.Kind(), e.Name, len(payload), e.Size)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s: Walk: %v", c.Kind(), err)
		}
		if strings.Join(names, ",") != "a.txt,big.bin,b.txt" {
			t.Errorf("%s: walked = %v, want a.txt,big.bin,b.txt (directory skipped)", c.Kind(), names)
		}
		if len(failed) != 1 || failed[0] != "big.bin" {
			t.Errorf("%s: failed entries = %v, want [big.bin] (over cap)", c.Kind(), failed)
		}
		// A callback error stops the walk and is returned.
		err = c.Walk(context.Background(), func(e Entry, _ []byte, _ error) error {
			if e.Name == "big.bin" {
				return io.ErrClosedPipe
			}
			return nil
		})
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%s: stop error = %v, want io.ErrClosedPipe", c.Kind(), err)
		}
	}
}

// TestTarCaps: the per-entry cap rejects from the stated size without
// reading; the scan cap bounds the decompression of a pass (plain tar reads
// by offset and never scans); the entry-count cap ends the index scan.
func TestTarCaps(t *testing.T) {
	fixtures := []tarFixture{
		{name: "a.txt", data: bytes.Repeat([]byte("a"), 1000)},
		{name: "b.txt", data: bytes.Repeat([]byte("b"), 1000)},
	}
	plain := buildTAR(t, fixtures)
	tgz := gzipBytes(t, plain)
	for _, data := range [][]byte{plain, tgz} {
		c := openContainer(t, data, Limits{MaxEntry: 999})
		if _, _, err := c.ReadEntry(context.Background(), 2); !errors.Is(err, sizecap.Err) {
			t.Errorf("%s: over-cap ReadEntry = %v, want sizecap.Err", c.Kind(), err)
		}
	}
	// Scan cap: entry 2 starts after 512+1024+512 decompressed bytes.
	c := openContainer(t, tgz, Limits{})
	c.(*tarContainer).limits.MaxScan = 2047
	if _, _, err := c.ReadEntry(context.Background(), 2); !errors.Is(err, sizecap.Err) || !strings.Contains(err.Error(), "scan exceeded") {
		t.Errorf("scan-cap ReadEntry = %v, want a sizecap.Err scan message", err)
	}
	if _, _, err := c.ReadEntry(context.Background(), 1); err != nil {
		t.Errorf("ReadEntry within the scan cap = %v", err)
	}
	if err := c.Walk(context.Background(), func(Entry, []byte, error) error { return nil }); !errors.Is(err, sizecap.Err) {
		t.Errorf("scan-cap Walk = %v, want sizecap.Err", err)
	}
	// Plain tar: the same tiny scan cap does not affect offset reads.
	c = openContainer(t, plain, Limits{})
	c.(*tarContainer).limits.MaxScan = 1
	if _, payload, err := c.ReadEntry(context.Background(), 2); err != nil || len(payload) != 1000 {
		t.Errorf("plain ReadEntry(2) = %d bytes, %v; want 1000, nil (indexed, no scan)", len(payload), err)
	}
	// Entry-count cap ends the index scan (and the open fails).
	if _, err := Open(context.Background(), plain, Limits{MaxEntries: 1}); err == nil || !strings.Contains(err.Error(), "exceeds cap") {
		t.Errorf("entry cap error = %v", err)
	}
	if _, err := Open(context.Background(), tgz, Limits{MaxEntries: 1}); err == nil || !strings.Contains(err.Error(), "exceeds cap") {
		t.Errorf("entry cap error (tar.gz) = %v", err)
	}
}

func TestTarCancel(t *testing.T) {
	plain := buildTAR(t, []tarFixture{{name: "a.txt", data: []byte("alpha")}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, data := range [][]byte{plain, gzipBytes(t, plain)} {
		if _, err := Open(ctx, data, Limits{}); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled Open = %v, want context.Canceled", err)
		}
		c := openContainer(t, data, Limits{})
		if err := c.Walk(ctx, func(Entry, []byte, error) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: cancelled Walk = %v, want context.Canceled", c.Kind(), err)
		}
	}
	c := openContainer(t, gzipBytes(t, plain), Limits{})
	if _, _, err := c.ReadEntry(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled tar.gz ReadEntry = %v, want context.Canceled", err)
	}
}

// TestTarDamaged: a stream cut inside a payload fails the index scan instead
// of yielding a partial listing; a tar that simply ends after a complete
// entry (no zero blocks) is a normal EOF for the tar reader.
func TestTarDamaged(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	noisy := make([]byte, 4096)
	if _, err := rnd.Read(noisy); err != nil {
		t.Fatal(err)
	}
	plain := buildTAR(t, []tarFixture{{name: "a.bin", data: noisy}, {name: "b.txt", data: []byte("beta")}})
	tgz := gzipBytes(t, plain)
	for _, tc := range []struct {
		desc string
		data []byte
	}{
		{"tar cut inside the second payload", plain[:512+4096+512+2]},
		{"tar.gz cut", tgz[:len(tgz)/2]},
		{"garbage", []byte("%PDF-1.7\nnot an archive")},
	} {
		if _, err := Open(context.Background(), tc.data, Limits{}); err == nil {
			t.Errorf("%s: Open succeeded, want an error", tc.desc)
		}
	}
	c := openContainer(t, plain[:512+4096], Limits{})
	if len(c.Entries()) != 1 || c.Entries()[0].Name != "a.bin" {
		t.Errorf("tar without end blocks: entries = %v, want the one complete entry", entryNames(c.Entries()))
	}
}

// TestSniffTar: plain, gzip and bzip2 containers are told apart; a gzip that
// does not carry tar, text with "ustar" at offset 257 but a wrong checksum,
// and the 7z magic are not archives.
func TestSniffTar(t *testing.T) {
	plain := buildTAR(t, []tarFixture{{name: "a.txt", data: []byte("alpha")}})
	if kind, ok := Sniff(plain); !ok || kind != Tar {
		t.Errorf("plain Sniff = %v, %v", kind, ok)
	}
	if kind, ok := Sniff(gzipBytes(t, plain)); !ok || kind != TarGZip {
		t.Errorf("tar.gz Sniff = %v, %v", kind, ok)
	}
	if kind, ok := Sniff(bz2Fixture(t)); !ok || kind != TarBZip2 {
		t.Errorf("tar.bz2 Sniff = %v, %v", kind, ok)
	}
	for _, tc := range []struct {
		desc string
		data []byte
	}{
		{"gzipped single file", gzipBytes(t, []byte("hello world"))},
		{"text with ustar and a wrong checksum", bytes.Repeat([]byte("ustar\x00"), 90)},
		{"7z magic", []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c, 0, 4, 0, 0}},
		{"short", plain[:100]},
	} {
		if kind, ok := Sniff(tc.data); ok {
			t.Errorf("%s: Sniff = %v, want none", tc.desc, kind)
		}
	}
}

// craftedTar is one raw tar record (caller-controlled name bytes and
// typeflag) for legacy cases the stdlib writer cannot produce.
type craftedTar struct {
	name     []byte
	data     []byte
	typeflag byte
	linkname string
}

// craftTAR assembles raw ustar records with computed checksums and ends with
// the two zero blocks.
func craftTAR(entries []craftedTar) []byte {
	var buf bytes.Buffer
	for _, e := range entries {
		var b [blockSize]byte
		copy(b[0:100], e.name)
		copy(b[100:108], "0000644\x00")
		copy(b[108:116], "0000000\x00")
		copy(b[116:124], "0000000\x00")
		copy(b[124:136], fmt.Sprintf("%011o\x00", len(e.data)))
		copy(b[136:148], fmt.Sprintf("%011o\x00", 1700000000))
		copy(b[148:156], "        ")
		b[156] = e.typeflag
		copy(b[157:257], e.linkname)
		copy(b[257:265], "ustar\x0000")
		sum := 0
		for i, v := range b {
			if i >= 148 && i < 156 {
				v = ' '
			}
			sum += int(v)
		}
		copy(b[148:156], fmt.Sprintf("%06o\x00 ", sum))
		buf.Write(b[:])
		buf.Write(e.data)
		if pad := (blockSize - len(e.data)%blockSize) % blockSize; pad > 0 {
			buf.Write(make([]byte, pad))
		}
	}
	buf.Write(make([]byte, 2*blockSize))
	return buf.Bytes()
}

// TestTarLegacyHeaders: names stored as legacy bytes take the zip fallbacks
// (GB18030, then CP437); a pre-POSIX regular file with a trailing slash is a
// directory.
func TestTarLegacyHeaders(t *testing.T) {
	gbk, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("合同.txt"))
	if err != nil {
		t.Fatal(err)
	}
	data := craftTAR([]craftedTar{
		{name: gbk, data: []byte("gbk"), typeflag: '0'},
		{name: []byte("legacy/"), typeflag: 0},
		{name: []byte{0xFF, 'x', '.', 't', 'x', 't'}, data: []byte("cp437"), typeflag: '0'},
	})
	c := openContainer(t, data, Limits{})
	if got := entryNames(c.Entries()); strings.Join(got, "|") != "1:合同.txt(dir=false,size=3,comp=3)|2:legacy/(dir=true,size=0,comp=0)|3:\u00a0x.txt(dir=false,size=5,comp=5)" {
		t.Errorf("entries = %q", got)
	}
	if name, payload, err := c.ReadEntry(context.Background(), 3); err != nil || name != "\u00a0x.txt" || string(payload) != "cp437" {
		t.Errorf("ReadEntry(3) = %q, %q, %v", name, payload, err)
	}
}

// TestTarLongNames: PAX and GNU long-name extension headers precede the real
// header, so the payload offset counted for the entry must skip them.
func TestTarLongNames(t *testing.T) {
	long := strings.Repeat("deep/", 20) + "file.txt"
	for _, format := range []tar.Format{tar.FormatPAX, tar.FormatGNU} {
		data := buildTAR(t, []tarFixture{
			{name: "first.txt", data: []byte("one")},
			{name: long, data: []byte("payload"), format: format},
			{name: "last.txt", data: []byte("three")},
		})
		for _, d := range [][]byte{data, gzipBytes(t, data)} {
			c := openContainer(t, d, Limits{})
			if got := len(c.Entries()); got != 3 || c.Entries()[1].Name != long {
				t.Fatalf("%s/%s: entries = %v", format, c.Kind(), entryNames(c.Entries()))
			}
			if name, payload, err := c.ReadEntry(context.Background(), 2); err != nil || name != long || string(payload) != "payload" {
				t.Errorf("%s/%s: ReadEntry(2) = %q, %q, %v", format, c.Kind(), name, payload, err)
			}
			if name, payload, err := c.ReadEntry(context.Background(), 3); err != nil || name != "last.txt" || string(payload) != "three" {
				t.Errorf("%s/%s: ReadEntry(3) = %q, %q, %v", format, c.Kind(), name, payload, err)
			}
		}
	}
}
