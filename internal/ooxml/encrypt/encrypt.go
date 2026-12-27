// Package encrypt decrypts password-protected ECMA-376 (OOXML) packages
// stored in a compound file binary container (MS-OFFCRYPTO): agile encryption
// (Office 2010 and later) and ECMA-376 standard encryption with the AES
// variants. Decryption only: the password comes from the caller, and nothing
// beyond the decrypted package's zip signature is verified.
package encrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/cfb"
)

const (
	// maxInfoSize caps the EncryptionInfo stream: the XML descriptor is parsed
	// into memory, so a hostile container must not grow it unboundedly.
	maxInfoSize = 1 << 20
	// maxSpinCount caps the agile key-derivation loop (the spec default is
	// 100000; a hostile descriptor may claim billions).
	maxSpinCount = 10_000_000
	// chunkSize is the agile per-chunk encryption block size (MS-OFFCRYPTO).
	chunkSize = 4096
	// packageOffset: the EncryptedPackage stream starts with the plain package
	// size as a 64-bit little-endian integer.
	packageOffset = 8

	// agileKeyBlockKey is the fixed block key of the password-key derivation
	// for the encrypted package key (MS-OFFCRYPTO 2.3.5.2).
	agileKeyBlockKey = "\x14\x6e\x0b\xe7\xab\xac\xd0\xd6"

	// zipMagic is the local file header of an OOXML (zip) package: the cheap
	// wrong-password check after decryption.
	zipMagic = "PK\x03\x04"

	// Standard AES algorithm identifiers (ECMA-376 standard encryption).
	algAES128 = 0x0000660E
	algAES192 = 0x0000660F
	algAES256 = 0x00006610
)

// Errors for malformed or unsupported containers; the caller wraps them with
// the sentinel that also covers a wrong password.
var (
	errFormat      = errors.New("malformed encryption info")
	errUnsupported = errors.New("unsupported encryption mechanism")
)

// Decrypt returns the plain OOXML zip package of a password-protected CFB
// container (a compound file with EncryptionInfo and EncryptedPackage
// streams). The password must be non-empty; the caller decides whether a
// missing password is an error.
func Decrypt(data []byte, password string) ([]byte, error) {
	if password == "" {
		return nil, errors.New("empty password")
	}
	f, err := cfb.Open(data)
	if err != nil {
		return nil, fmt.Errorf("container: %w", err)
	}
	info, err := f.Stream("EncryptionInfo")
	if err != nil {
		return nil, fmt.Errorf("EncryptionInfo stream: %w", err)
	}
	pkg, err := f.Stream("EncryptedPackage")
	if err != nil {
		return nil, fmt.Errorf("EncryptedPackage stream: %w", err)
	}
	if len(info) < 8 || len(info) > maxInfoSize {
		return nil, errFormat
	}
	major := binary.LittleEndian.Uint16(info)
	minor := binary.LittleEndian.Uint16(info[2:])
	var plain []byte
	switch {
	case major == 4 && minor == 4:
		plain, err = decryptAgile(info[8:], pkg, password)
	case major >= 2 && major <= 4 && minor == 2:
		plain, err = decryptStandard(info, pkg, password)
	default:
		return nil, fmt.Errorf("%w (version %d.%d)", errUnsupported, major, minor)
	}
	if err != nil {
		return nil, err
	}
	if len(plain) < 4 || string(plain[:4]) != zipMagic {
		return nil, errors.New("wrong password (decrypted package is not an OOXML zip)")
	}
	return plain, nil
}

// decryptAgile implements MS-OFFCRYPTO agile decryption.
func decryptAgile(info []byte, pkg []byte, password string) ([]byte, error) {
	var desc agileDescriptor
	if err := xml.Unmarshal(info, &desc); err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	kd := desc.KeyData
	if kd.CipherAlgorithm != "AES" || kd.CipherChaining != "ChainingModeCBC" || kd.BlockSize != aes.BlockSize {
		return nil, fmt.Errorf("%w: agile cipher %q %q block %d", errUnsupported, kd.CipherAlgorithm, kd.CipherChaining, kd.BlockSize)
	}
	if kd.KeyBits != 128 && kd.KeyBits != 192 && kd.KeyBits != 256 {
		return nil, fmt.Errorf("%w: agile key bits %d", errUnsupported, kd.KeyBits)
	}
	newHash, err := hashByName(kd.HashAlgorithm)
	if err != nil {
		return nil, err
	}
	dataSalt, err := decodeB64(kd.SaltValue)
	if err != nil {
		return nil, fmt.Errorf("%w: keyData salt: %v", errFormat, err)
	}
	enc := desc.KeyEncryptors.KeyEncryptor
	if len(enc) == 0 {
		return nil, fmt.Errorf("%w: no key encryptor", errFormat)
	}
	ek := enc[0].EncryptedKey
	if ek.KeyBits != 128 && ek.KeyBits != 192 && ek.KeyBits != 256 {
		return nil, fmt.Errorf("%w: encryptor key bits %d", errUnsupported, ek.KeyBits)
	}
	if ek.SpinCount < 1 || ek.SpinCount > maxSpinCount {
		return nil, fmt.Errorf("%w: spin count %d", errFormat, ek.SpinCount)
	}
	encSalt, err := decodeB64(ek.SaltValue)
	if err != nil {
		return nil, fmt.Errorf("%w: encryptor salt: %v", errFormat, err)
	}
	encKeyValue, err := decodeB64(ek.EncryptedKeyValue)
	if err != nil {
		return nil, fmt.Errorf("%w: encrypted key value: %v", errFormat, err)
	}
	// Password key: H(salt+password), spin, H(key+blockKey), fit to key bits
	// (MS-OFFCRYPTO 2.3.5.1-2.3.5.2).
	key := digest(newHash, encSalt, utf16LE(password))
	for i := 0; i < ek.SpinCount; i++ {
		key = digest(newHash, le32(i), key)
	}
	key = fit(digest(newHash, key, []byte(agileKeyBlockKey)), ek.KeyBits/8)
	// The package key sits in the descriptor, encrypted with the password key
	// and the encryptor salt as IV (MS-OFFCRYPTO 2.3.5.3).
	packageKey, err := cbcDecrypt(key, encSalt, encKeyValue)
	if err != nil {
		return nil, err
	}
	return decryptPackage(packageKey, pkg, newHash, dataSalt)
}

// decryptPackage decrypts the chunked EncryptedPackage stream with per-chunk
// IVs and trims to the declared plain size.
func decryptPackage(packageKey, pkg []byte, newHash func() hash.Hash, salt []byte) ([]byte, error) {
	if len(pkg) < packageOffset {
		return nil, errFormat
	}
	size := binary.LittleEndian.Uint64(pkg)
	body := pkg[packageOffset:]
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return nil, errFormat
	}
	out := make([]byte, 0, len(body))
	for start, index := 0, 0; start < len(body); start, index = start+chunkSize, index+1 {
		end := start + chunkSize
		if end > len(body) {
			end = len(body)
		}
		iv := fit(digest(newHash, salt, le32(index)), aes.BlockSize)
		chunk, err := cbcDecrypt(packageKey, iv, body[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
	}
	if size > uint64(len(out)) {
		return nil, errFormat
	}
	return out[:size], nil
}

// agileDescriptor mirrors the EncryptionInfo XML of agile encryption; only
// the fields decryption needs are decoded.
type agileDescriptor struct {
	KeyData struct {
		CipherAlgorithm string `xml:"cipherAlgorithm,attr"`
		CipherChaining  string `xml:"cipherChaining,attr"`
		HashAlgorithm   string `xml:"hashAlgorithm,attr"`
		KeyBits         int    `xml:"keyBits,attr"`
		BlockSize       int    `xml:"blockSize,attr"`
		SaltValue       string `xml:"saltValue,attr"`
	} `xml:"keyData"`
	KeyEncryptors struct {
		KeyEncryptor []struct {
			EncryptedKey struct {
				SpinCount         int    `xml:"spinCount,attr"`
				SaltValue         string `xml:"saltValue,attr"`
				EncryptedKeyValue string `xml:"encryptedKeyValue,attr"`
				KeyBits           int    `xml:"keyBits,attr"`
			} `xml:"encryptedKey"`
		} `xml:"keyEncryptor"`
	} `xml:"keyEncryptors"`
}

// decryptStandard implements ECMA-376 standard decryption (AES variants; the
// RC4 variants of the same container are out of scope).
func decryptStandard(info []byte, pkg []byte, password string) ([]byte, error) {
	if len(info) < 12 || len(pkg) < packageOffset {
		return nil, errFormat
	}
	headerSize := binary.LittleEndian.Uint32(info[8:12])
	if headerSize < 32 || int(headerSize) > len(info)-12 {
		return nil, errFormat
	}
	header := info[12 : 12+headerSize]
	keySize := binary.LittleEndian.Uint32(header[16:20])
	algID := binary.LittleEndian.Uint32(header[8:12])
	if keySize != 128 && keySize != 192 && keySize != 256 {
		return nil, fmt.Errorf("%w: standard key size %d", errUnsupported, keySize)
	}
	if algID != algAES128 && algID != algAES192 && algID != algAES256 {
		return nil, fmt.Errorf("%w: standard algorithm %#x (RC4 variants are not supported)", errUnsupported, algID)
	}
	verifier := info[12+headerSize:]
	// saltSize + salt + encrypted verifier + verifier hash size + hash.
	if len(verifier) < 4+16+16+4+32 {
		return nil, errFormat
	}
	salt := verifier[4:20]
	// Password key per MS-OFFCRYPTO 2.3.4.1: 50000 SHA-1 rounds and an
	// HMAC-style 0x36/0x5c expansion to the key length.
	key := digest(sha1.New, salt, utf16LE(password))
	for i := 0; i < 50000; i++ {
		key = digest(sha1.New, le32(i), key)
	}
	key = digest(sha1.New, key, le32(0))
	low := bytes.Repeat([]byte{0x36}, 64)
	for i := range key {
		low[i] ^= key[i]
	}
	high := bytes.Repeat([]byte{0x5c}, 64)
	for i := range key {
		high[i] ^= key[i]
	}
	derived := append(digest(sha1.New, low), digest(sha1.New, high)...)[:keySize/8]
	// The standard scheme applies plain AES (ECB, no IV) to the package.
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	size := binary.LittleEndian.Uint64(pkg)
	body := pkg[packageOffset:]
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return nil, errFormat
	}
	out := make([]byte, len(body))
	for bs := 0; bs < len(body); bs += aes.BlockSize {
		block.Decrypt(out[bs:bs+aes.BlockSize], body[bs:bs+aes.BlockSize])
	}
	if size > uint64(len(out)) {
		return nil, errFormat
	}
	return out[:size], nil
}

// cbcDecrypt decrypts an AES-CBC buffer; input must be a multiple of the
// block size (both schemes keep the stream block-aligned).
func cbcDecrypt(key, iv, input []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	if len(iv) != block.BlockSize() || len(input) == 0 || len(input)%block.BlockSize() != 0 {
		return nil, errFormat
	}
	out := make([]byte, len(input))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, input)
	return out, nil
}

// hashByName maps descriptor hash names to stdlib hashes; the exotic legacy
// choices (MD4, RIPEMD-160) are not in the stdlib and unsupported.
func hashByName(name string) (func() hash.Hash, error) {
	switch stripDashLower(name) {
	case "md5":
		return md5.New, nil
	case "sha1":
		return sha1.New, nil
	case "sha256":
		return sha256.New, nil
	case "sha384":
		return sha512.New384, nil
	case "sha512":
		return sha512.New, nil
	}
	return nil, fmt.Errorf("%w: hash algorithm %q", errUnsupported, name)
}

// digest folds the parts through one hash pass.
func digest(newHash func() hash.Hash, parts ...[]byte) []byte {
	h := newHash()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// fit truncates or 0x36-pads a hash to the requested key/IV length
// (MS-OFFCRYPTO key material derivation).
func fit(b []byte, n int) []byte {
	if len(b) < n {
		return append(b, bytes.Repeat([]byte{0x36}, n-len(b))...)
	}
	return b[:n]
}

// utf16LE encodes the password as the little-endian UTF-16 the schemes use.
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

func decodeB64(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty value")
	}
	return base64.StdEncoding.DecodeString(s)
}

// stripDashLower normalizes descriptor names ("SHA-512" and "SHA512" are the
// same algorithm across writers).
func stripDashLower(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}
