package ooxml

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/cfb"
)

// DecryptOfficePackage unwraps an encrypted OOXML document container.
func DecryptOfficePackage(ctx context.Context, data []byte, password string) ([]byte, error) {
	f, err := cfb.Open(data)
	if err != nil {
		return nil, err
	}
	info, err := f.Stream("EncryptionInfo")
	if err != nil {
		return nil, errors.New("ooxml: missing EncryptionInfo stream")
	}
	packageData, err := f.Stream("EncryptedPackage")
	if err != nil {
		return nil, errors.New("ooxml: missing EncryptedPackage stream")
	}
	if len(info) < 8 {
		return nil, errors.New("ooxml: unsupported Office encryption format")
	}
	major := binary.LittleEndian.Uint16(info)
	minor := binary.LittleEndian.Uint16(info[2:])
	switch {
	case major == 4 && minor == 4:
		return decryptAgile(ctx, info[8:], packageData, password)
	case (major == 3 || major == 4) && minor == 2:
		return decryptStandard(ctx, info, packageData, password)
	default:
		return nil, errors.New("ooxml: unsupported Office encryption format")
	}
}

func decryptStandard(ctx context.Context, info, packageData []byte, password string) ([]byte, error) {
	if len(info) < 16 {
		return nil, io.ErrUnexpectedEOF
	}
	headerSize := int(binary.LittleEndian.Uint32(info[8:]))
	if headerSize < 32 || headerSize > len(info)-12 {
		return nil, errors.New("ooxml: invalid standard encryption header")
	}
	header := info[12 : 12+headerSize]
	keyBits := int(binary.LittleEndian.Uint32(header[16:]))
	algID := binary.LittleEndian.Uint32(header[8:])
	algHash := binary.LittleEndian.Uint32(header[12:])
	if (keyBits != 128 && keyBits != 192 && keyBits != 256) || algHash != 0x8004 || algID != map[int]uint32{128: 0x660e, 192: 0x660f, 256: 0x6610}[keyBits] {
		return nil, errors.New("ooxml: unsupported standard Office cipher")
	}
	off := 12 + headerSize
	if off+4 > len(info) || binary.LittleEndian.Uint32(info[off:]) != 16 || off+4+16+16+4 > len(info) {
		return nil, errors.New("ooxml: invalid standard encryption verifier")
	}
	salt := info[off+4 : off+20]
	encryptedVerifier := info[off+20 : off+36]
	hashSize := int(binary.LittleEndian.Uint32(info[off+36:]))
	if hashSize != sha1.Size || off+40+32 > len(info) {
		return nil, errors.New("ooxml: invalid standard verifier hash")
	}
	encryptedHash := info[off+40 : off+72]
	verifierInputBlock := []byte{0xa6, 0x96, 0x67, 0xf7, 0x00, 0xb3, 0x01, 0x4d}
	verifierHashBlock := []byte{0xef, 0xd2, 0x67, 0x7f, 0x41, 0x5b, 0x6f, 0x5a}
	packageBlock := []byte{0x14, 0x6e, 0x0b, 0xe7, 0xab, 0xac, 0xd0, 0xd6}
	verifierKey, err := standardKey(ctx, salt, password, keyBits/8, verifierInputBlock)
	if err != nil {
		return nil, err
	}
	verifierHashKey, err := standardKey(ctx, salt, password, keyBits/8, verifierHashBlock)
	if err != nil {
		return nil, err
	}
	verifierBlock, err := aes.NewCipher(verifierKey)
	if err != nil {
		return nil, err
	}
	verifier := make([]byte, len(encryptedVerifier))
	decryptECB(verifierBlock, verifier, encryptedVerifier)
	verifierHash := make([]byte, len(encryptedHash))
	verifierHashBlockCipher, err := aes.NewCipher(verifierHashKey)
	if err != nil {
		return nil, err
	}
	decryptECB(verifierHashBlockCipher, verifierHash, encryptedHash)
	want := sha1.Sum(verifier)
	if subtle.ConstantTimeCompare(want[:], verifierHash[:sha1.Size]) != 1 {
		return nil, errors.New("ooxml: incorrect password")
	}
	packageKey, err := standardKey(ctx, salt, password, keyBits/8, packageBlock)
	if err != nil {
		return nil, err
	}
	packageCipher, err := aes.NewCipher(packageKey)
	if err != nil {
		return nil, err
	}
	if len(packageData) < 8 {
		return nil, io.ErrUnexpectedEOF
	}
	plainSize := binary.LittleEndian.Uint64(packageData)
	if plainSize > uint64(DefaultLimits().MaxTotal) || plainSize > uint64(^uint(0)>>1) {
		return nil, errors.New("ooxml: decrypted package exceeds size cap")
	}
	ciphertext := packageData[8:]
	need := (int(plainSize) + aes.BlockSize - 1) &^ (aes.BlockSize - 1)
	if need > len(ciphertext) {
		return nil, io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]byte, need)
	decryptECB(packageCipher, out, ciphertext[:need])
	return out[:int(plainSize)], nil
}

func standardKey(ctx context.Context, salt []byte, password string, keyLen int, blockKey []byte) ([]byte, error) {
	h := sha1.New()
	h.Write(salt)
	h.Write(utf16LE(password))
	state := h.Sum(nil)
	var counter [4]byte
	for i := uint32(0); i < 50_000; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		binary.LittleEndian.PutUint32(counter[:], i)
		h.Reset()
		h.Write(counter[:])
		h.Write(state)
		state = h.Sum(nil)
	}
	binary.LittleEndian.PutUint32(counter[:], 0)
	h.Reset()
	h.Write(state)
	h.Write(blockKey)
	final := h.Sum(nil)
	var inner, outer [64]byte
	for i := range inner {
		inner[i], outer[i] = 0x36, 0x5c
	}
	for i := range final {
		inner[i] ^= final[i]
		outer[i] ^= final[i]
	}
	h.Reset()
	h.Write(inner[:])
	x1 := h.Sum(nil)
	h.Reset()
	h.Write(outer[:])
	x2 := h.Sum(nil)
	derived := append(x1, x2...)
	if keyLen > len(derived) {
		return nil, errors.New("ooxml: unsupported standard Office key size")
	}
	return derived[:keyLen], nil
}

func decryptECB(block cipher.Block, dst, src []byte) {
	for i := 0; i < len(src); i += block.BlockSize() {
		block.Decrypt(dst[i:i+block.BlockSize()], src[i:i+block.BlockSize()])
	}
}

type agileEncryption struct {
	KeyData struct {
		SaltValue       string `xml:"saltValue,attr"`
		HashAlgorithm   string `xml:"hashAlgorithm,attr"`
		CipherAlgorithm string `xml:"cipherAlgorithm,attr"`
		CipherChaining  string `xml:"cipherChaining,attr"`
		KeyBits         int    `xml:"keyBits,attr"`
		BlockSize       int    `xml:"blockSize,attr"`
	} `xml:"keyData"`
	KeyEncryptors []struct {
		Password struct {
			SpinCount                  int    `xml:"spinCount,attr"`
			SaltValue                  string `xml:"saltValue,attr"`
			HashAlgorithm              string `xml:"hashAlgorithm,attr"`
			CipherAlgorithm            string `xml:"cipherAlgorithm,attr"`
			CipherChaining             string `xml:"cipherChaining,attr"`
			KeyBits                    int    `xml:"keyBits,attr"`
			BlockSize                  int    `xml:"blockSize,attr"`
			EncryptedVerifierHashInput string `xml:"encryptedVerifierHashInput"`
			EncryptedVerifierHashValue string `xml:"encryptedVerifierHashValue"`
			EncryptedKeyValue          string `xml:"encryptedKeyValue"`
		} `xml:"encryptedKey"`
	} `xml:"keyEncryptors>keyEncryptor"`
}

func decryptAgile(ctx context.Context, info, packageData []byte, password string) ([]byte, error) {
	var enc agileEncryption
	dec := xml.NewDecoder(bytes.NewReader(info))
	dec.Strict = false
	if err := dec.Decode(&enc); err != nil {
		return nil, fmt.Errorf("ooxml: parse encryption descriptor: %w", err)
	}
	if !strings.EqualFold(enc.KeyData.CipherAlgorithm, "AES") || !strings.EqualFold(enc.KeyData.CipherChaining, "ChainingModeCBC") {
		return nil, errors.New("ooxml: unsupported Office package cipher")
	}
	if len(enc.KeyEncryptors) == 0 {
		return nil, errors.New("ooxml: missing password key encryptor")
	}
	var keyEncryptor *struct {
		SpinCount                  int    `xml:"spinCount,attr"`
		SaltValue                  string `xml:"saltValue,attr"`
		HashAlgorithm              string `xml:"hashAlgorithm,attr"`
		CipherAlgorithm            string `xml:"cipherAlgorithm,attr"`
		CipherChaining             string `xml:"cipherChaining,attr"`
		KeyBits                    int    `xml:"keyBits,attr"`
		BlockSize                  int    `xml:"blockSize,attr"`
		EncryptedVerifierHashInput string `xml:"encryptedVerifierHashInput"`
		EncryptedVerifierHashValue string `xml:"encryptedVerifierHashValue"`
		EncryptedKeyValue          string `xml:"encryptedKeyValue"`
	}
	for i := range enc.KeyEncryptors {
		if enc.KeyEncryptors[i].Password.CipherAlgorithm != "" {
			keyEncryptor = &enc.KeyEncryptors[i].Password
			break
		}
	}
	if keyEncryptor == nil || !strings.EqualFold(keyEncryptor.CipherAlgorithm, "AES") || !strings.EqualFold(keyEncryptor.CipherChaining, "ChainingModeCBC") {
		return nil, errors.New("ooxml: unsupported Office password encryptor")
	}

	hashFn, err := officeHash(keyEncryptor.HashAlgorithm)
	if err != nil {
		return nil, err
	}
	passwordSalt, err := base64.StdEncoding.DecodeString(keyEncryptor.SaltValue)
	if err != nil {
		return nil, errors.New("ooxml: invalid password salt")
	}
	keyBits := keyEncryptor.KeyBits
	if keyBits != 128 && keyBits != 192 && keyBits != 256 {
		return nil, errors.New("ooxml: unsupported password key size")
	}
	if keyEncryptor.BlockSize != aes.BlockSize || enc.KeyData.BlockSize != aes.BlockSize || keyEncryptor.SpinCount < 0 || keyEncryptor.SpinCount > 10_000_000 {
		return nil, errors.New("ooxml: invalid password encryption parameters")
	}
	packageKeyBits := enc.KeyData.KeyBits
	if packageKeyBits != 128 && packageKeyBits != 192 && packageKeyBits != 256 {
		return nil, errors.New("ooxml: unsupported package key size")
	}
	baseHash := hashFn()
	baseHash.Write(passwordSalt)
	baseHash.Write(utf16LE(password))
	state := baseHash.Sum(nil)
	var counter [4]byte
	for i := 0; i < keyEncryptor.SpinCount; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		binary.LittleEndian.PutUint32(counter[:], uint32(i))
		h := hashFn()
		h.Write(counter[:])
		h.Write(state)
		state = h.Sum(nil)
	}
	passwordKey := func(block []byte) ([]byte, error) {
		h := hashFn()
		h.Write(state)
		h.Write(block)
		key := h.Sum(nil)
		if len(key) < keyBits/8 {
			key = append(key, bytes.Repeat([]byte{0x36}, keyBits/8-len(key))...)
		}
		return key[:keyBits/8], nil
	}
	verifyInput, err := decode64(keyEncryptor.EncryptedVerifierHashInput)
	if err != nil {
		return nil, err
	}
	verifyHash, err := decode64(keyEncryptor.EncryptedVerifierHashValue)
	if err != nil {
		return nil, err
	}
	keyValue, err := decode64(keyEncryptor.EncryptedKeyValue)
	if err != nil {
		return nil, err
	}
	verifierInputBlock := []byte{0xfe, 0xa7, 0xd2, 0x76, 0x3b, 0x4b, 0x9e, 0x79}
	verifierHashBlock := []byte{0xd7, 0xaa, 0x0f, 0x6d, 0x30, 0x61, 0x34, 0x4e}
	encryptedKeyBlock := []byte{0x14, 0x6e, 0x0b, 0xe7, 0xab, 0xac, 0xd0, 0xd6}
	verifierInputKey, _ := passwordKey(verifierInputBlock)
	plainVerifier, err := decryptCBCNoUnpad(verifierInputKey, passwordSalt, verifyInput)
	if err != nil {
		return nil, err
	}
	verifierHashKey, _ := passwordKey(verifierHashBlock)
	plainHash, err := decryptCBCNoUnpad(verifierHashKey, passwordSalt, verifyHash)
	if err != nil {
		return nil, err
	}
	h := hashFn()
	h.Write(plainVerifier)
	if len(plainHash) < h.Size() || subtle.ConstantTimeCompare(h.Sum(nil), plainHash[:h.Size()]) != 1 {
		return nil, errors.New("ooxml: incorrect password")
	}
	encryptedKey, _ := passwordKey(encryptedKeyBlock)
	plainKey, err := decryptCBCNoUnpad(encryptedKey, passwordSalt, keyValue)
	if err != nil || len(plainKey) < packageKeyBits/8 {
		return nil, errors.New("ooxml: invalid encrypted package key")
	}
	packageKey := plainKey[:packageKeyBits/8]
	if len(packageData) < 8 {
		return nil, io.ErrUnexpectedEOF
	}
	plainSize := binary.LittleEndian.Uint64(packageData)
	if plainSize > uint64(DefaultLimits().MaxTotal) || plainSize > uint64(^uint(0)>>1) {
		return nil, errors.New("ooxml: decrypted package exceeds size cap")
	}
	packageHash, err := officeHash(enc.KeyData.HashAlgorithm)
	if err != nil {
		return nil, err
	}
	keyDataSalt, err := base64.StdEncoding.DecodeString(enc.KeyData.SaltValue)
	if err != nil {
		return nil, errors.New("ooxml: invalid package salt")
	}
	packageData = packageData[8:]
	out := make([]byte, 0, int(plainSize))
	for block := uint32(0); len(out) < int(plainSize); block++ {
		if block%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		n := int(plainSize) - len(out)
		if n > 4096 {
			n = 4096
		}
		encryptedLen := (n + aes.BlockSize - 1) &^ (aes.BlockSize - 1)
		if encryptedLen > len(packageData) {
			return nil, io.ErrUnexpectedEOF
		}
		var index [4]byte
		binary.LittleEndian.PutUint32(index[:], block)
		iv := agileIV(packageHash, keyDataSalt, index[:])
		chunk, err := decryptCBCNoUnpad(packageKey, iv, packageData[:encryptedLen])
		if err != nil {
			return nil, err
		}
		out = append(out, chunk[:n]...)
		packageData = packageData[encryptedLen:]
	}
	return out, nil
}

func officeHash(name string) (func() hash.Hash, error) {
	switch strings.ToUpper(strings.ReplaceAll(name, "-", "")) {
	case "SHA1":
		return sha1.New, nil
	case "SHA256":
		return sha256.New, nil
	case "SHA384":
		return sha512.New384, nil
	case "SHA512":
		return sha512.New, nil
	default:
		return nil, fmt.Errorf("ooxml: unsupported Office hash %q", name)
	}
}

func agileIV(newHash func() hash.Hash, salt, block []byte) []byte {
	h := newHash()
	h.Write(salt)
	h.Write(block)
	iv := h.Sum(nil)
	if len(iv) < aes.BlockSize {
		iv = append(iv, bytes.Repeat([]byte{0x36}, aes.BlockSize-len(iv))...)
	}
	return iv[:aes.BlockSize]
}

func decryptCBCNoUnpad(key, iv, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 || len(iv) != aes.BlockSize {
		return nil, errors.New("ooxml: invalid AES-CBC data")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), data...)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, out)
	return out, nil
}

func decode64(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errors.New("ooxml: invalid encrypted value")
	}
	return b, nil
}

func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return b
}
