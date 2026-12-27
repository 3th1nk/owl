// Package officecrypto implements the crypto primitives shared by the legacy
// Office binary format decryptors (MS-OFFCRYPTO section 2.4): the MD5 and
// SHA-1 password key derivations and the RC4 stream cipher. RC4 decrypts
// legacy protected documents only; owl never encrypts content.
package officecrypto

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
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

// CryptoAPIInfo carries the parsed RC4 CryptoAPI encryption info (MS-OFFCRYPTO
// 2.3.4.x / 2.3.5): the shared layout of the XLS FilePass body, the DOC table
// stream head and the PPT CryptSession10Container payload.
type CryptoAPIInfo struct {
	Salt                  []byte
	KeySize               int
	EncryptedVerifier     []byte
	EncryptedVerifierHash []byte
	// InfoEnd is the offset of the encrypted payload within the encryption
	// info block (the version/header/verifier bytes end here).
	InfoEnd int
}

// ParseCryptoAPIInfo parses an RC4 CryptoAPI encryption info block: version
// (2..4, 2), flags, header size, header (AES or RC4 CryptoAPI) and verifier.
// A zero header key size means the 40-bit default.
func ParseCryptoAPIInfo(info []byte) (*CryptoAPIInfo, error) {
	if len(info) < 8 {
		return nil, errors.New("malformed encryption info")
	}
	vMajor := binary.LittleEndian.Uint16(info)
	vMinor := binary.LittleEndian.Uint16(info[2:])
	if vMajor < 2 || vMajor > 4 || vMinor != 2 {
		return nil, fmt.Errorf("unsupported encryption scheme version %d.%d", vMajor, vMinor)
	}
	body := info[4:]
	headerSize := int(binary.LittleEndian.Uint32(body[4:8]))
	if headerSize < 32 || 8+headerSize > len(body) {
		return nil, errors.New("malformed encryption header")
	}
	header := body[8 : 8+headerSize]
	keySize := int(binary.LittleEndian.Uint32(header[16:20]))
	if keySize == 0 {
		keySize = 40
	}
	if keySize < 8 || keySize > 512 {
		return nil, fmt.Errorf("unsupported rc4 cryptoapi key size %d", keySize)
	}
	ver := body[8+headerSize:]
	if len(ver) < 60 {
		return nil, errors.New("malformed encryption verifier")
	}
	// saltSize (4) + salt (16) + encrypted verifier (16) + hash size (4) + hash (20).
	return &CryptoAPIInfo{
		Salt:                  ver[4:20],
		KeySize:               keySize,
		EncryptedVerifier:     ver[20:36],
		EncryptedVerifierHash: ver[40:60],
		InfoEnd:               12 + headerSize + 60,
	}, nil
}

// ParseRC4Info parses the legacy RC4 (version 1.1) encryption info block:
// version (1, 1), salt, encrypted verifier and encrypted hash, 16 bytes each.
func ParseRC4Info(info []byte) (*CryptoAPIInfo, error) {
	if len(info) < 4+48 {
		return nil, errors.New("malformed rc4 encryption info")
	}
	vMajor := binary.LittleEndian.Uint16(info)
	vMinor := binary.LittleEndian.Uint16(info[2:])
	if vMajor != 1 || vMinor != 1 {
		return nil, fmt.Errorf("unsupported rc4 scheme version %d.%d", vMajor, vMinor)
	}
	return &CryptoAPIInfo{
		Salt:                  info[4:20],
		KeySize:               16,
		EncryptedVerifier:     info[20:36],
		EncryptedVerifierHash: info[36:52],
		InfoEnd:               52,
	}, nil
}

// VerifyRC4CryptoAPI checks the password against the RC4 CryptoAPI verifier.
func VerifyRC4CryptoAPI(password string, info *CryptoAPIInfo) bool {
	c := NewRC4(MakekeySHA1(password, info.Salt, info.KeySize, 0))
	out := make([]byte, 36)
	c.XORKeyStream(out, info.EncryptedVerifier)
	c.XORKeyStream(out[16:], info.EncryptedVerifierHash)
	sum := sha1.Sum(out[:16])
	return bytes.Equal(sum[:], out[16:36])
}

// VerifyRC4 checks the password against the legacy RC4 verifier.
func VerifyRC4(password string, info *CryptoAPIInfo) bool {
	c := NewRC4(MakekeyMD5(password, info.Salt, 0))
	out := make([]byte, 32)
	c.XORKeyStream(out, info.EncryptedVerifier)
	c.XORKeyStream(out[16:], info.EncryptedVerifierHash)
	sum := md5.Sum(out[:16])
	return bytes.Equal(sum[:], out[16:32])
}

// DecryptRC4Chunks decrypts buf in fixed-size chunks, re-keying per chunk
// index starting at firstBlock (the legacy rekeying; the DOC/XLS streams use
// 1024-byte chunks over the whole stream, PPT persist objects per-object
// chunks keyed by the persist id).
func DecryptRC4Chunks(buf []byte, password string, salt []byte, keySize, firstBlock, chunkSize int) {
	for start, block := 0, firstBlock; start < len(buf); start, block = start+chunkSize, block+1 {
		var key []byte
		if keySize == 16 {
			key = MakekeyMD5(password, salt, block)
		} else {
			key = MakekeySHA1(password, salt, keySize, block)
		}
		end := start + chunkSize
		if end > len(buf) {
			end = len(buf)
		}
		NewRC4(key).XORKeyStream(buf[start:end], buf[start:end])
	}
}
