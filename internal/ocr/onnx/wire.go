package onnx

import "errors"

// Low-level protobuf wire format decoding. Only the forms used by ONNX files
// are implemented: varint, fixed32/64, length-delimited; group (wire type 3/4)
// is not handled.

const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

var errTruncated = errors.New("onnx: truncated input or field out of range")

// cursor is a read-only byte cursor advanced by all decoding helpers.
type cursor struct {
	b   []byte
	pos int
}

func (c *cursor) eof() bool { return c.pos >= len(c.b) }

// tag reads a field header and returns its field number and wire type.
func (c *cursor) tag() (num int, wire int, err error) {
	v, err := c.varint()
	if err != nil {
		return 0, 0, err
	}
	num = int(v >> 3)
	wire = int(v & 7)
	if num == 0 {
		return 0, 0, errors.New("onnx: invalid field number 0")
	}
	return num, wire, nil
}

func (c *cursor) varint() (uint64, error) {
	var v uint64
	for shift := uint(0); ; shift += 7 {
		if c.pos >= len(c.b) {
			return 0, errTruncated
		}
		if shift >= 64 {
			return 0, errors.New("onnx: varint exceeds 64 bits")
		}
		ch := c.b[c.pos]
		c.pos++
		v |= uint64(ch&0x7f) << shift
		if ch < 0x80 {
			return v, nil
		}
	}
}

func (c *cursor) fixed32() (uint32, error) {
	if c.pos+4 > len(c.b) {
		return 0, errTruncated
	}
	b := c.b[c.pos : c.pos+4]
	c.pos += 4
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24, nil
}

func (c *cursor) fixed64() (uint64, error) {
	if c.pos+8 > len(c.b) {
		return 0, errTruncated
	}
	b := c.b[c.pos : c.pos+8]
	c.pos += 8
	var v uint64
	for i := 0; i < 8; i++ {
		v |= uint64(b[i]) << (8 * i)
	}
	return v, nil
}

// bytes reads a length-delimited field and returns a subslice of the underlying buffer (zero-copy).
func (c *cursor) bytes() ([]byte, error) {
	n, err := c.varint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(c.b)-c.pos) {
		return nil, errTruncated
	}
	s := c.b[c.pos : c.pos+int(n)]
	c.pos += int(n)
	return s, nil
}

// skip skips an unknown field.
func (c *cursor) skip(wire int) error {
	switch wire {
	case wireVarint:
		_, err := c.varint()
		return err
	case wireFixed64:
		_, err := c.fixed64()
		return err
	case wireBytes:
		_, err := c.bytes()
		return err
	case wireFixed32:
		_, err := c.fixed32()
		return err
	default:
		return errors.New("onnx: unsupported wire type (group start/end or reserved)")
	}
}

// sub advances the cursor into a length-delimited submessage.
func (c *cursor) sub() (*cursor, error) {
	s, err := c.bytes()
	if err != nil {
		return nil, err
	}
	return &cursor{b: s}, nil
}
