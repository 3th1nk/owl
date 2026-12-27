// Legacy XLS decryption (MS-OFFCRYPTO section 2.4): the FilePass-record
// schemes XOR obfuscation, RC4 and RC4 CryptoAPI. Record headers stay plain
// in the stream; payloads are encrypted with position-indexed XOR or a
// 1024-byte-block RC4 whose keystream spans the whole stream.
package xls

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/3th1nk/owl/internal/officecrypto"
)

// Records that MUST NOT be obfuscated or encrypted (MS-XLS via MS-OFFCRYPTO
// 2.4.2); the lbPlyPos field of BoundSheet8 stays plain too.
const (
	recInterfaceHdr = 0x00E1
	recFileLock     = 0x0195
	recUsrExcl      = 0x0194
	recRRDInfo      = 0x0196
	recRRDHead      = 0x0138
)

// ErrPasswordRequired marks a missing or wrong password for an encrypted
// workbook; the backend maps it to the public sentinel.
var ErrPasswordRequired = errors.New("xls: password required or incorrect for encrypted workbook")

var (
	errFormat      = errors.New("malformed FilePass record")
	errUnsupported = errors.New("unsupported legacy encryption scheme")
)

// encSpan is one encrypted payload run: a record payload minus the plain
// prefix (BoundSheet8 keeps its lbPlyPos field plain).
type encSpan struct {
	start, end int
	plain      int // plain bytes between the record header and the run
}

// filePassInfo carries the parsed FilePass payload for one of the three
// legacy schemes.
type filePassInfo struct {
	scheme          string // "xor", "rc4", "rc4_cryptoapi"
	key             uint16 // XOR obfuscation key
	verification    uint16 // XOR verification bytes
	salt            []byte
	keySize         int
	encVerifier     []byte
	encVerifierHash []byte
}

// findFilePass walks the record headers (plain in encrypted files) and
// returns the FilePass payload, or nil when the stream is not encrypted.
func findFilePass(workbook []byte) []byte {
	for off := 0; off+4 <= len(workbook); {
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			return nil
		}
		if typ == recFilePass {
			return workbook[off+4 : off+4+ln]
		}
		off += 4 + ln
	}
	return nil
}

// parseFilePass classifies the FilePass payload by its scheme fields.
func parseFilePass(payload []byte) (*filePassInfo, error) {
	if len(payload) < 2 {
		return nil, errFormat
	}
	info := &filePassInfo{}
	switch wType := binary.LittleEndian.Uint16(payload); wType {
	case 0: // XOR obfuscation: 16-bit key and verification bytes.
		if len(payload) < 6 {
			return nil, errFormat
		}
		info.scheme = "xor"
		info.key = binary.LittleEndian.Uint16(payload[2:])
		info.verification = binary.LittleEndian.Uint16(payload[4:])
		return info, nil
	case 1: // RC4 and RC4 CryptoAPI, by the embedded version pair.
		if len(payload) < 6 {
			return nil, errFormat
		}
		vMajor := binary.LittleEndian.Uint16(payload[2:])
		vMinor := binary.LittleEndian.Uint16(payload[4:])
		body := payload[6:]
		switch {
		case vMajor == 1 && vMinor == 1: // RC4: salt + verifier + hash, 16 bytes each.
			if len(body) < 48 {
				return nil, errFormat
			}
			info.scheme = "rc4"
			info.salt = body[0:16]
			info.encVerifier = body[16:32]
			info.encVerifierHash = body[32:48]
			return info, nil
		case vMajor >= 2 && vMajor <= 4 && vMinor == 2: // RC4 CryptoAPI.
			if len(body) < 8 {
				return nil, errFormat
			}
			headerSize := int(binary.LittleEndian.Uint32(body[4:8]))
			if headerSize < 32 || 8+headerSize > len(body) {
				return nil, errFormat
			}
			header := body[8 : 8+headerSize]
			keySize := int(binary.LittleEndian.Uint32(header[16:20]))
			if keySize == 0 {
				keySize = 40
			}
			if keySize < 8 || keySize > 512 {
				return nil, fmt.Errorf("%w: rc4 cryptoapi key size %d", errUnsupported, keySize)
			}
			ver := body[8+headerSize:]
			if len(ver) < 60 {
				return nil, errFormat
			}
			info.scheme = "rc4_cryptoapi"
			info.salt = ver[4:20]
			info.keySize = keySize
			info.encVerifier = ver[20:36]
			info.encVerifierHash = ver[40:60] // saltSize + salt + verifier, then a 4-byte hash size and the 20-byte hash
			return info, nil
		}
	}
	return nil, fmt.Errorf("%w: scheme version in FilePass", errUnsupported)
}

// verifyPassword checks the password against the scheme's verifier.
func verifyPassword(info *filePassInfo, password string) bool {
	switch info.scheme {
	case "xor":
		return xorVerifyPassword(password, info.verification)
	case "rc4":
		c := officecrypto.NewRC4(officecrypto.MakekeyMD5(password, info.salt, 0))
		out := make([]byte, 32)
		c.XORKeyStream(out, info.encVerifier)
		c.XORKeyStream(out[16:], info.encVerifierHash)
		sum := md5.Sum(out[:16])
		return bytes.Equal(sum[:], out[16:32])
	case "rc4_cryptoapi":
		c := officecrypto.NewRC4(officecrypto.MakekeySHA1(password, info.salt, info.keySize, 0))
		out := make([]byte, 36)
		c.XORKeyStream(out, info.encVerifier)
		c.XORKeyStream(out[16:], info.encVerifierHash)
		sum := sha1.Sum(out[:16])
		return bytes.Equal(sum[:], out[16:36])
	}
	return false
}

// plainPayload returns the plain byte count at the start of a record's
// payload (-1: fully encrypted).
func plainPayload(typ uint16) int {
	switch typ {
	case recFilePass, recInterfaceHdr, recFileLock, recUsrExcl, recRRDInfo, recRRDHead, recBOF:
		return 0
	case recBoundSheet:
		return 4
	}
	return -1
}

// decryptWorkbook returns the plain Workbook stream of an encrypted XLS file.
// Plain positions consume the RC4 keystream but are spliced back unchanged
// afterwards; XOR obfuscation is per-span position-indexed instead.
func decryptWorkbook(workbook []byte, password string) ([]byte, error) {
	info, err := parseFilePass(findFilePass(workbook))
	if err != nil {
		return nil, err
	}
	if !verifyPassword(info, password) {
		return nil, fmt.Errorf("%w: wrong password", ErrPasswordRequired)
	}
	var spans []encSpan
	plain := make([]bool, len(workbook))
	for i := range plain {
		plain[i] = true
	}
	fpStart, fpEnd := -1, -1
	for off := 0; off+4 <= len(workbook); {
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		if typ == recFilePass {
			// The FilePass record is neutralized in the decrypted stream: the
			// record type is zeroed (so a re-parse never demands a password)
			// but the size field stays intact to keep the record walk aligned
			// (the reference decryptors do the same).
			fpStart, fpEnd = off, off+4+ln
			plain[off] = false
			plain[off+1] = false
			for i := off + 4; i < fpEnd && i < len(plain); i++ {
				plain[i] = false
			}
			off += 4 + ln
			continue
		}
		switch pp := plainPayload(typ); {
		case pp == 0:
			// Fully plain record (skip list): nothing to decrypt.
		case pp > 0:
			if ln > pp {
				spans = append(spans, encSpan{off + 4 + pp, off + 4 + ln, pp})
			}
			for i := off + 4 + pp; i < off+4+ln && i < len(plain); i++ {
				plain[i] = false
			}
		default:
			for i := off + 4; i < off+4+ln && i < len(plain); i++ {
				plain[i] = false
			}
			if ln > 0 {
				spans = append(spans, encSpan{off + 4, off + 4 + ln, 0})
			}
		}
		off += 4 + ln
	}
	cipher := make([]byte, len(workbook))
	for _, s := range spans {
		copy(cipher[s.start:s.end], workbook[s.start:s.end])
	}
	switch info.scheme {
	case "rc4":
		decryptRC4Blocks(cipher, password, info.salt, 16)
	case "rc4_cryptoapi":
		decryptRC4Blocks(cipher, password, info.salt, info.keySize)
	case "xor":
		decryptXOR(cipher, spans, password)
	}
	// Splice the plain positions back over the decrypted bytes, then
	// neutralize the FilePass record (type bytes and payload zeroed, size
	// kept for alignment).
	for i, p := range plain {
		if p {
			cipher[i] = workbook[i]
		}
	}
	if fpStart >= 0 {
		cipher[fpStart], cipher[fpStart+1] = 0, 0
		for i := fpStart + 4; i < fpEnd; i++ {
			cipher[i] = 0
		}
	}
	return cipher, nil
}

// decryptRC4Blocks decrypts buf in 1024-byte blocks, re-keying per block
// index (the legacy rekeying; the first block uses key 0). A key size of 16
// selects the legacy RC4 (v1.1) MD5 key derivation.
func decryptRC4Blocks(buf []byte, password string, salt []byte, keySize int) {
	for start, block := 0, 0; start < len(buf); start, block = start+1024, block+1 {
		var key []byte
		if keySize == 16 {
			key = officecrypto.MakekeyMD5(password, salt, block)
		} else {
			key = officecrypto.MakekeySHA1(password, salt, keySize, block)
		}
		end := start + 1024
		if end > len(buf) {
			end = len(buf)
		}
		officecrypto.NewRC4(key).XORKeyStream(buf[start:end], buf[start:end])
	}
}

// decryptXOR decrypts the encrypted spans with the position-indexed
// obfuscation array (MS-OFFCRYPTO DecryptData_Method1); a run's array index
// derives from its end offset (plus its plain prefix for BoundSheet8).
func decryptXOR(buf []byte, spans []encSpan, password string) {
	xorArray := xorArrayMethod1(password)
	for _, s := range spans {
		index := (s.end + s.plain) % 16
		for i := s.start; i < s.end; i++ {
			buf[i] = ror8(buf[i]^xorArray[index], 5)
			index++
			if index == 16 {
				index = 0
			}
		}
	}
}

func ror8(v byte, n int) byte {
	return v>>n | v<<(8-n)
}

// xorVerifyPassword checks the 16-bit XOR verifier of a password
// (MS-OFFCRYPTO 2.4.1 password verification; ANSI characters).
func xorVerifyPassword(password string, verification uint16) bool {
	verifier := 0
	seq := make([]int, 0, len(password)+1)
	seq = append(seq, len(password))
	for i := 0; i < len(password); i++ {
		seq = append(seq, int(password[i]))
	}
	for n := len(seq) - 1; n >= 0; n-- {
		var bit int
		if verifier&0x4000 != 0 {
			bit = 1
		}
		intermediate := (verifier * 2) & 0x7FFF
		verifier = (bit ^ intermediate) ^ seq[n]
	}
	return uint16(verifier^0xCE4B) == verification
}

// xorArrayMethod1 builds the 16-byte obfuscation array of a password
// (MS-OFFCRYPTO 2.4.1 XOR array creation; ANSI characters).
func xorArrayMethod1(password string) [16]byte {
	xorKey := xorInitialCode[len(password)-1]
	current := 0x68
	for i := len(password) - 1; i >= 0; i-- {
		ch := int(password[i])
		for k := 0; k < 7; k++ {
			if ch&0x40 != 0 {
				xorKey = (xorKey ^ xorMatrix[current]) & 0xFFFF
			}
			ch = (ch << 1) & 0xFF
			current--
		}
	}
	var obfuscation [16]byte
	index := len(password)
	if index%2 == 1 {
		temp := (xorKey & 0xFF00) >> 8
		obfuscation[index] = ror8(xorPadArray[0]^byte(temp), 1)
		index--
		temp = xorKey & 0x00FF
		obfuscation[index] = ror8(password[len(password)-1]^byte(temp), 1)
	}
	for index > 0 {
		index--
		temp := (xorKey & 0xFF00) >> 8
		obfuscation[index] = ror8(password[index]^byte(temp), 1)
		if index == 0 {
			break
		}
		index--
		temp = xorKey & 0x00FF
		obfuscation[index] = ror8(password[index]^byte(temp), 1)
	}
	index = 15
	for padIndex := 15 - len(password); padIndex > 0; padIndex -= 2 {
		temp := (xorKey & 0xFF00) >> 8
		obfuscation[index] = ror8(xorPadArray[padIndex]^byte(temp), 1)
		index--
		temp = xorKey & 0x00FF
		obfuscation[index] = ror8(xorPadArray[padIndex]^byte(temp), 1)
		index--
	}
	return obfuscation
}

var xorPadArray = [15]byte{0xBB, 0xFF, 0xFF, 0xBA, 0xFF, 0xFF, 0xB9, 0x80, 0x00, 0xBE, 0x0F, 0x00, 0xBF, 0x0F, 0x00}

var xorInitialCode = [15]int{0xE1F0, 0x1D0F, 0xCC9C, 0x84C0, 0x110C, 0x0E10, 0xF1CE, 0x313E, 0x1872, 0xE139, 0xD40F, 0x84F9, 0x280C, 0xA96A, 0x4EC3}

var xorMatrix = [105]int{
	0xAEFC, 0x4DD9, 0x9BB2, 0x2745, 0x4E8A,
	0x9D14, 0x2A09, 0x7B61, 0xF6C2, 0xFDA5,
	0xEB6B, 0xC6F7, 0x9DCF, 0x2BBF, 0x4563,
	0x8AC6, 0x05AD, 0x0B5A, 0x16B4, 0x2D68,
	0x5AD0, 0x0375, 0x06EA, 0x0DD4, 0x1BA8,
	0x3750, 0x6EA0, 0xDD40, 0xD849, 0xA0B3,
	0x5147, 0xA28E, 0x553D, 0xAA7A, 0x44D5,
	0x6F45, 0xDE8A, 0xAD35, 0x4A4B, 0x9496,
	0x390D, 0x721A, 0xEB23, 0xC667, 0x9CEF,
	0x29FF, 0x53FE, 0xA7FC, 0x5FD9, 0x47D3,
	0x8FA6, 0x0F6D, 0x1EDA, 0x3DB4, 0x7B68,
	0xF6D0, 0xB861, 0x60E3, 0xC1C6, 0x93AD,
	0x377B, 0x6EF6, 0xDDEC, 0x45A0, 0x8B40,
	0x06A1, 0x0D42, 0x1A84, 0x3508, 0x6A10,
	0xAA51, 0x4483, 0x8906, 0x022D, 0x045A,
	0x08B4, 0x1168, 0x76B4, 0xED68, 0xCAF1,
	0x85C3, 0x1BA7, 0x374E, 0x6E9C, 0x3730,
	0x6E60, 0xDCC0, 0xA9A1, 0x4363, 0x86C6,
	0x1DAD, 0x3331, 0x6662, 0xCCC4, 0x89A9,
	0x0373, 0x06E6, 0x0DCC, 0x1021, 0x2042,
	0x4084, 0x8108, 0x1231, 0x2462, 0x48C4,
}
