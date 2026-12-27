// Package officecrypto implements the crypto primitives shared by the legacy
// Office binary format decryptors (MS-OFFCRYPTO section 2.4): the MD5 and
// SHA-1 password key derivations and the RC4 stream cipher. RC4 decrypts
// legacy protected documents only; owl never encrypts content.
package officecrypto

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"unicode/utf16"
)

// MakekeyMD5 derives the 16-byte key of the legacy RC4 and XOR schemes
// (MS-OFFCRYPTO 2.3.4.2... dd920360): MD5 of the UTF-16LE password truncated
// to 5 bytes, interleaved 16 times with the salt, re-hashed and mixed with
// the block number.
func MakekeyMD5(password string, salt []byte, block int) []byte {
	sum := md5.Sum(utf16LE(password))
	buf := make([]byte, 0, 16*(5+len(salt)))
	for i := 0; i < 16; i++ {
		buf = append(buf, sum[:5]...)
		buf = append(buf, salt...)
	}
	h1 := md5.Sum(buf)
	hfinal := md5.Sum(append(h1[:5], le32(block)...))
	return hfinal[:16]
}

// MakekeySHA1 derives the RC4 CryptoAPI key (MS-OFFCRYPTO 2.3.4.3,
// dd920677): SHA-1 over the salt and the UTF-16LE password, re-hashed with
// the block number. A key length of 40 bits takes the first 5 bytes padded
// with zero bytes to 16.
func MakekeySHA1(password string, salt []byte, keyLength, block int) []byte {
	h0 := sha1.Sum(append(append([]byte{}, salt...), utf16LE(password)...))
	hfinal := sha1.Sum(append(h0[:], le32(block)...))
	if keyLength == 40 {
		return append(hfinal[:5], make([]byte, 11)...)
	}
	return hfinal[:keyLength/8]
}

// RC4 is the stream cipher of the legacy schemes (KSA + PRGA). Decryption
// only: owl never encrypts content.
type RC4 struct {
	s   [256]byte
	i   uint8
	j   uint8
	key []byte
}

// NewRC4 initializes the cipher state with the key (KSA).
func NewRC4(key []byte) *RC4 {
	c := &RC4{key: append([]byte{}, key...)}
	for i := range c.s {
		c.s[i] = byte(i)
	}
	var j uint8
	for i := range c.s {
		j += c.s[i] + key[i%len(key)]
		c.s[i], c.s[j] = c.s[j], c.s[i]
	}
	return c
}

// Reset rewinds the cipher to the KSA state so a block can restart from the
// same key (the legacy schemes re-key per block instead of resuming).
func (c *RC4) Reset() {
	for i := range c.s {
		c.s[i] = byte(i)
	}
	var j uint8
	for i := range c.s {
		j += c.s[i] + c.key[i%len(c.key)]
		c.s[i], c.s[j] = c.s[j], c.s[i]
	}
	c.i, c.j = 0, 0
}

// XORKeyStream applies the RC4 stream to src into dst (PRGA).
func (c *RC4) XORKeyStream(dst, src []byte) {
	for k, v := range src {
		c.i++
		c.j += c.s[c.i]
		c.s[c.i], c.s[c.j] = c.s[c.j], c.s[c.i]
		dst[k] = v ^ c.s[byte(c.s[c.i]+c.s[c.j])]
	}
}

func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return b
}

func le32(v int) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(v))
	return b
}
