// Password-protected Word 97-2003 decryption (MS-OFFCRYPTO section 2.4): the
// 0Table/1Table stream carries the encryption info and the WordDocument,
// table and Data streams are RC4-encrypted in 1024-byte blocks. XOR
// obfuscation (fObfuscation) is unsupported.
package doc

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/3th1nk/owl/internal/officecrypto"
)

// ErrPasswordRequired marks a missing or wrong password for an encrypted
// document; the backend maps it to the public sentinel.
var ErrPasswordRequired = errors.New("doc: password required or incorrect for encrypted document")

// FIB flag bits of the FibBase flags field (WordDocument offset 0x0A).
const (
	flagFEncrypted   = 0x0100
	flagFWhichTblStm = 0x0200
	flagFObfuscation = 0x8000
)

// DecryptStreams decrypts the WordDocument, table and Data streams of a
// password-protected Word 97-2003 document (RC4 and RC4 CryptoAPI; XOR
// obfuscation is unsupported). table must be the 0Table/1Table stream selected
// by fWhichTblStm. Unencrypted inputs pass through unchanged.
func DecryptStreams(wordDoc, table, data []byte, password string) (wd2, tb2, dt2 []byte, err error) {
	if len(wordDoc) < 32 {
		return wordDoc, table, data, errors.New("doc: WordDocument stream too short")
	}
	flags := binary.LittleEndian.Uint16(wordDoc[0x0A:])
	if flags&flagFEncrypted == 0 {
		return wordDoc, table, data, nil
	}
	if password == "" {
		return wordDoc, table, data, ErrPasswordRequired
	}
	if flags&flagFObfuscation != 0 {
		return wordDoc, table, data, fmt.Errorf("%w: XOR obfuscation (fObfuscation) is not supported", ErrPasswordRequired)
	}
	// The table stream head: version, EncryptionHeader, EncryptionVerifier.
	api, err := officecrypto.ParseCryptoAPIInfo(table)
	if err != nil {
		api2, err2 := officecrypto.ParseRC4Info(table)
		if err2 != nil {
			return wordDoc, table, data, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
		}
		api = api2
	}
	if !verifyLegacyPassword(api, password) {
		return wordDoc, table, data, fmt.Errorf("%w: wrong password", ErrPasswordRequired)
	}
	keySize := api.KeySize
	if api.KeySize == 16 { // legacy RC4 (v1.1) key derivation
		keySize = 16
	}
	// The WordDocument stream: keystream over the whole stream; the plain FIB
	// head is restored and the encryption flags cleared afterwards.
	wd2 = make([]byte, len(wordDoc))
	copy(wd2, wordDoc)
	officecrypto.DecryptRC4Chunks(wd2, password, api.Salt, keySize, 0, 512)
	// The FIB head (0x44 bytes) is plain in the source: restore it and clear
	// the encryption flags and the lKey field.
	copy(wd2[:0x44], wordDoc[:0x44])
	plain := uint16(binary.LittleEndian.Uint16(wd2[0x0A:]) &^ (flagFEncrypted | flagFObfuscation))
	binary.LittleEndian.PutUint16(wd2[0x0A:], plain)
	for i := 14; i < 18 && i < len(wd2); i++ { // lKey (encryption header size) cleared
		wd2[i] = 0
	}
	// The table stream: the encryption info occupies the head, the encrypted
	// table data follows it.
	// The table stream keeps the decrypted EncryptionInfo head: the FIB's
	// fcClx/lcbClx offsets are relative to the whole stream (the reference
	// decryptors do not cut it either).
	tb2 = make([]byte, len(table))
	copy(tb2, table)
	officecrypto.DecryptRC4Chunks(tb2, password, api.Salt, keySize, 0, 512)
	// The Data stream (optional container for embedded object payloads).
	if len(data) > 0 {
		dt2 = make([]byte, len(data))
		copy(dt2, data)
		officecrypto.DecryptRC4Chunks(dt2, password, api.Salt, keySize, 0, 512)
	}
	return wd2, tb2, dt2, nil
}

// verifyLegacyPassword dispatches the verifier check by scheme.
func verifyLegacyPassword(api *officecrypto.CryptoAPIInfo, password string) bool {
	if api.KeySize == 16 {
		return officecrypto.VerifyRC4(password, api)
	}
	return officecrypto.VerifyRC4CryptoAPI(password, api)
}
