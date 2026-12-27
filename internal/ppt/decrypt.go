// Password-protected PowerPoint 97-2003 decryption (MS-OFFCRYPTO section 2.4,
// RC4 CryptoAPI persist-object scheme): the CryptSession10Container persist
// object carries the encryption info and every other persist object is
// RC4-encrypted (block = persist id, chunked rekey). The UserEditAtom,
// PersistDirectoryAtom and CurrentUserAtom records stay plain and are
// neutralized in the decrypted streams. The Pictures stream is not encrypted
// by the reference decryptors and is not handled here.
package ppt

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/3th1nk/owl/internal/officecrypto"
)

const (
	recCurrentUserAtom  = 0x0FF6
	recCryptSession10   = 0x2F14
	recPersistDirectory = 0x1772
	// currentUserPlainToken marks an unencrypted presentation in the
	// CurrentUserAtom headerToken field (MS-PPT 2.3.2).
	currentUserPlainToken = 0xE391C05F
)

// ErrPasswordRequired marks a missing or wrong password for an encrypted
// presentation; the backend maps it to the public sentinel.
var ErrPasswordRequired = errors.New("ppt: password required or incorrect for encrypted presentation")

// DecryptStreams decrypts the PowerPoint Document and Current User streams of
// a password-protected presentation. Unencrypted inputs pass through
// unchanged; the Pictures stream is not handled.
func DecryptStreams(docStream, userStream []byte, password string) (doc2, user2 []byte, err error) {
	if len(userStream) < 28 {
		return docStream, userStream, nil // no CurrentUserAtom: not this scheme
	}
	r, ok := readRecordAt(userStream, 0)
	if !ok || r.typ != recCurrentUserAtom || len(r.data) < 12 {
		return docStream, userStream, nil
	}
	if binary.LittleEndian.Uint32(r.data[0:4]) != 0x14 {
		return docStream, userStream, nil // invalid CurrentUserAtom size
	}
	if binary.LittleEndian.Uint32(r.data[4:8]) == currentUserPlainToken {
		return docStream, userStream, nil // headerToken says unencrypted
	}
	editOff := int(binary.LittleEndian.Uint32(r.data[8:12]))
	u, ok := readRecordAt(docStream, editOff)
	if !ok || u.typ != recUserEditAtom {
		return docStream, userStream, errors.New("ppt: missing UserEditAtom")
	}
	if u.length != 0x20 || len(u.data) < 32 {
		return docStream, userStream, nil // plain UserEditAtom: not encrypted
	}
	if password == "" {
		return docStream, userStream, ErrPasswordRequired
	}
	encRef := binary.LittleEndian.Uint32(u.data[28:32])
	persist, _ := collectPersist(docStream, editOff)
	cryptOff, found := persist[encRef]
	if !found {
		return docStream, userStream, errors.New("ppt: missing encryption session record")
	}
	cs, ok := readRecordAt(docStream, cryptOff)
	if !ok || cs.typ != recCryptSession10 || cs.ver != 0xF {
		return docStream, userStream, errors.New("ppt: invalid CryptSession10Container")
	}
	api, err := officecrypto.ParseCryptoAPIInfo(cs.data)
	if err != nil {
		return docStream, userStream, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
	}
	if !officecrypto.VerifyRC4CryptoAPI(password, api) {
		return docStream, userStream, fmt.Errorf("%w: wrong password", ErrPasswordRequired)
	}
	// Persist objects sorted by offset: a record length follows from the next
	// object's position (persist object headers are encrypted too).
	type object struct {
		id  uint32
		off int
	}
	objects := make([]object, 0, len(persist))
	for id, off := range persist {
		objects = append(objects, object{id, off})
	}
	for i := range objects {
		for j := i + 1; j < len(objects); j++ {
			if objects[j].off < objects[i].off {
				objects[i], objects[j] = objects[j], objects[i]
			}
		}
	}
	doc2 = append([]byte(nil), docStream...)
	for i, o := range objects {
		if o.off+8 > len(doc2) {
			continue
		}
		// The persist object headers are encrypted as well: read them raw
		// (no length sanity check) and rely on the next object's offset for
		// the record bounds.
		rhType := binary.LittleEndian.Uint16(docStream[o.off+2:])
		switch rhType {
		case recCryptSession10:
			// Remove the encryption record, padded by zero to preserve the
			// stream size.
			for k := o.off; k < len(doc2) && k < o.off+8+int(binary.LittleEndian.Uint32(docStream[o.off+4:])); k++ {
				doc2[k] = 0
			}
			continue
		case recUserEditAtom, recPersistDirectory:
			continue // MUST NOT be encrypted
		}
		recLen := 0
		if i+1 < len(objects) {
			recLen = objects[i+1].off - o.off - 8
		} else {
			recLen = len(docStream) - o.off - 8
		}
		if recLen < 0 || o.off+8+recLen > len(doc2) {
			continue
		}
		// Undocumented block size: a keySize multiple that covers the record.
		blocksize := api.KeySize * ((8+recLen)/api.KeySize + 1)
		officecrypto.DecryptRC4Chunks(doc2[o.off:o.off+8+recLen], password, api.Salt, api.KeySize, int(o.id), blocksize)
	}
	// Neutralize the UserEditAtom: drop the crypt session reference (record
	// length 0x20 -> 0x1C, the stale field bytes zeroed) and the crypt session
	// directory entry.
	binary.LittleEndian.PutUint32(doc2[editOff+4:], 0x1C)
	for i := editOff + 36; i < editOff+40 && i < len(doc2); i++ {
		doc2[i] = 0
	}
	persistDir := int(binary.LittleEndian.Uint32(u.data[12:16]))
	if persistDir > 0 && persistDir+12 <= len(doc2) {
		word := binary.LittleEndian.Uint32(doc2[persistDir+8:])
		if count := (word >> 20) & 0xFFF; count > 0 {
			binary.LittleEndian.PutUint32(doc2[persistDir+8:], word&0x000FFFFF|(count-1)<<20)
		}
	}
	// Current User stream: mark the file as not encrypted.
	user2 = append([]byte(nil), userStream...)
	binary.LittleEndian.PutUint32(user2[12:16], currentUserPlainToken)
	return doc2, user2, nil
}

// CollectPersistForProbe exposes the persist directory for diagnostics.
func CollectPersistForProbe(stream []byte, editOff int) (map[uint32]int, uint32) {
	return collectPersist(stream, editOff)
}
