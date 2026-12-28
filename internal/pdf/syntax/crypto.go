package syntax

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
)

// ErrWrongPassword indicates password verification failed (distinct from ErrEncrypted).
var ErrWrongPassword = errors.New("pdf: incorrect password")

// padBytes is the spec-defined 32-byte password padding (ISO 32000 7.6.3.3).
var padBytes = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56,
	0xFF, 0xFA, 0x01, 0x08, 0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80,
	0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// saltConst is the extra constant appended for AESV2 object key derivation ("sAlT").
var saltConst = []byte{0x73, 0x41, 0x6C, 0x54}

// encryption holds decryption state for the standard security handler (/Filter /Standard)
// R2-R6 (R2-R4 use RC4/AESV2, R5/R6 use AES-256; the latter also has r6Fields).
type encryption struct {
	fileKey     []byte
	keyLen      int // file key size in bytes (Length/8)
	revision    int
	encryptMeta bool
	stmFilter   string    // stream crypt filter name (StmF); empty means Identity
	strFilter   string    // string crypt filter name (StrF)
	cf          *Dict     // /CF crypt filter dictionary
	r6          *r6Fields // R6 fields (non-nil only for R6)
}

// newEncryption derives the file key from the encryption dictionary and the first /ID
// item (Algorithm 2), and checks the password per Algorithm 3/4/5.
func newEncryption(encrypt *Dict, id0 []byte, password string) (*encryption, error) {
	if nameOf(encrypt.Get("Filter")) != "Standard" {
		return nil, errf("unsupported security handler: %q", nameOf(encrypt.Get("Filter")))
	}
	revision := int(toInt(encrypt.Get("R")))
	if revision == 5 || revision == 6 {
		// R5 (Acrobat X transitional, deprecated) differs from R6 only in hashing the password
		// with single-round SHA-256; salt layout, UE/OE and stream/string decryption are identical
		// (aligned with pypdf AlgV5 / pdf.js PDF17, verified 2026-12-11).
		return newEncryptionAES256(encrypt, password, revision)
	}
	if revision < 2 || revision > 4 {
		return nil, errf("unsupported security handler revision: R%d", revision)
	}
	// Key length comes from /Length (bits); when missing, V1/V2 default to 40 bits and R3+
	// to 128 bits (aligned with pdf.js: respect /Length when present, no longer force by
	// revision). MD5 derivation is capped at 16 bytes; larger values are invalid, so clamp.
	keyLen := int(toInt(encrypt.Get("Length")) / 8)
	if keyLen == 0 {
		if revision >= 3 {
			keyLen = 16
		} else {
			keyLen = 5
		}
	}
	if keyLen > 16 {
		keyLen = 16
	}
	oValue := bytesOf(encrypt.Get("O"))
	uValue := bytesOf(encrypt.Get("U"))
	pValue := int(toInt(encrypt.Get("P")))

	// Password attempt sequence (aligned with pdf.js): first verify as the user password per
	// Algorithm 5; on failure treat it as the owner password, recover the user password per
	// Algorithm 3 and retry (owner-only is common in empty-password encrypted documents).
	encryptMeta := true
	if v, ok := encrypt.Get("EncryptMetadata").(bool); ok {
		encryptMeta = v
	}
	try := func(pw string) []byte {
		if !checkUserPassword(pw, oValue, uValue, pValue, id0, revision, keyLen, encryptMeta) {
			return nil
		}
		return fileKey(pw, oValue, pValue, id0, revision, keyLen, encryptMeta)
	}
	var key []byte
	if key = try(password); key == nil {
		decoded, ok := decodeUserPassword(password, oValue, revision, keyLen)
		if !ok {
			return nil, ErrWrongPassword
		}
		if key = try(decoded); key == nil {
			return nil, ErrWrongPassword
		}
	}
	// V=4 with key shorter than 16 bytes: zero-pad to 16 (undocumented Acrobat behavior,
	// pdf.js #19555, as in issue19484_1/2 -- /U check still uses the original length;
	// padding affects only subsequent object key derivation).
	if int(toInt(encrypt.Get("V"))) == 4 && len(key) < 16 {
		key = append(append([]byte{}, key...), make([]byte, 16-len(key))...)
	}

	e := &encryption{
		fileKey:     key,
		keyLen:      keyLen,
		revision:    revision,
		encryptMeta: encryptMeta,
		stmFilter:   nameOf(encrypt.Get("StmF")),
		strFilter:   nameOf(encrypt.Get("StrF")),
	}
	e.cf, _ = encrypt.Get("CF").(*Dict)
	return e, nil
}

// padPassword pads or truncates a password to 32 bytes.
func padPassword(password string) []byte {
	b := []byte(password)
	if len(b) >= 32 {
		return b[:32]
	}
	return append(b, padBytes[:32-len(b)]...)
}

// fileKey implements Algorithm 2: file key derivation. encryptMeta is the R4
// /EncryptMetadata value (default true; appends FFFFFFFF when false).
func fileKey(password string, oValue []byte, p int, id0 []byte, revision, keyLen int, encryptMeta bool) []byte {
	h := md5.New()
	h.Write(padPassword(password))
	if len(oValue) > 0 {
		n := len(oValue)
		if n > 32 {
			n = 32
		}
		h.Write(oValue[:n])
	}
	var pBytes [4]byte
	for i := 0; i < 4; i++ {
		pBytes[i] = byte(p >> (8 * i))
	}
	h.Write(pBytes[:])
	h.Write(id0)
	if revision >= 4 && !encryptMeta {
		h.Write([]byte{0xFF, 0xFF, 0xFF, 0xFF})
	}
	sum := h.Sum(nil)

	// R3+: 50 MD5 iterations (key is the first keyLen bytes).
	if revision >= 3 {
		for round := 0; round < 50; round++ {
			h2 := md5.New()
			h2.Write(sum[:keyLen])
			sum = h2.Sum(nil)
		}
	}
	return sum[:keyLen]
}

// checkUserPassword performs the Algorithm 4/5 /U check.
func checkUserPassword(password string, oValue, uValue []byte, p int, id0 []byte, revision, keyLen int, encryptMeta bool) bool {
	if len(uValue) < 16 {
		return false
	}
	u := computeUValue(password, oValue, p, id0, revision, keyLen, encryptMeta)
	return bytes.Equal(u[:16], uValue[:16])
}

// computeUValue implements Algorithm 4 (R2) and Algorithm 5 (R3+):
// user password -> first 16 bytes of /U. R3+ starts from RC4(key, MD5(pad+ID0)).
func computeUValue(password string, oValue []byte, p int, id0 []byte, revision, keyLen int, encryptMeta bool) []byte {
	// Algorithm 5 step a is the full Algorithm 2 (/O included, with EncryptMetadata
	// handling) and must not be skipped.
	key := fileKey(password, oValue, p, id0, revision, keyLen, encryptMeta)
	if revision >= 3 {
		h := md5.New()
		h.Write(padPassword(password))
		h.Write(id0)
		val := rc4Crypt(key, h.Sum(nil))
		for i := 1; i <= 19; i++ {
			k := make([]byte, len(key))
			for j := range key {
				k[j] = key[j] ^ byte(i)
			}
			val = rc4Crypt(k, val)
		}
		return val // first 16 bytes participate in the check
	}
	return rc4Crypt(key, padPassword(password))
}

// decodeUserPassword inverts Algorithm 3 (pdf.js #decodeUserPassword):
// recover the user password from /O using the owner password. For R3+, iterate MD5
// 50 times, then RC4 for j=19->0 (key is hash XOR j).
func decodeUserPassword(password string, oValue []byte, revision, keyLen int) (string, bool) {
	if len(oValue) < 32 {
		return "", false
	}
	h := md5.New()
	h.Write(padPassword(password))
	hash := h.Sum(nil)
	if revision >= 3 {
		for i := 0; i < 50; i++ {
			h2 := md5.New()
			h2.Write(hash)
			hash = h2.Sum(nil)
		}
	}
	userPassword := make([]byte, 32)
	copy(userPassword, oValue[:32])
	if revision >= 3 {
		for j := 19; j >= 0; j-- {
			k := make([]byte, keyLen)
			for i := 0; i < keyLen; i++ {
				k[i] = hash[i] ^ byte(j)
			}
			userPassword = rc4Crypt(k, userPassword)
		}
	} else {
		userPassword = rc4Crypt(hash[:keyLen], userPassword)
	}
	return string(userPassword), true
}

// objectKey implements Algorithm 1: object-level key (capped at n+5 bytes).
// When aes is true, appends the "sAlT" constant (AESV2).
func (e *encryption) objectKey(num, gen int, aes bool) []byte {
	ext := make([]byte, 0, len(e.fileKey)+9)
	ext = append(ext, e.fileKey...)
	ext = append(ext, byte(num), byte(num>>8), byte(num>>16), byte(gen), byte(gen>>8))
	if aes {
		ext = append(ext, saltConst...)
	}
	sum := md5.Sum(ext)
	n := len(e.fileKey) + 5
	if n > 16 {
		n = 16
	}
	return sum[:n]
}

// cryptFilterFor returns the crypt filter name and CFM for the given purpose.
// For purpose Identity it returns an empty name (no encryption).
func (e *encryption) cryptFilterFor(forStream bool) (name, cfm string) {
	name = e.stmFilter
	if !forStream {
		name = e.strFilter
	}
	if name == "" || name == "Identity" || e.cf == nil {
		return "", "Identity"
	}
	if cfd, ok := e.cf.Get(name).(*Dict); ok {
		return name, nameOf(cfd.Get("CFM"))
	}
	return "", "V2" // without a CF dict, default to R2/R3 RC4
}

// decryptBytes decrypts object data: R2-R4 keys mix in object number and generation (with
// no /CF it still decrypts by default; "Identity" is just cryptFilterFor's expression for
// "no named filter"); R6 (AESV3) uses the 32-byte file key directly, same format as AESV2
// (prefixed IV + PKCS# padding). aes256DecryptNoPadding's zero-IV no-padding form is only
// used for UE/OE decryption.
func (e *encryption) decryptBytes(data []byte, num, gen int, forStream bool) []byte {
	if e == nil || len(data) == 0 {
		return data
	}
	if e.revision >= 5 {
		_, cfm := e.cryptFilterFor(forStream)
		if cfm == "Identity" {
			return data
		}
		if cfm == "AESV3" {
			return aesDecrypt(e.fileKey, data)
		}
		return data // unknown CFM: pass through tolerantly
	}
	_, cfm := e.cryptFilterFor(forStream)
	key := e.objectKey(num, gen, cfm == "AESV2")
	switch cfm {
	case "AESV2":
		return aesDecrypt(key, data)
	default: // "V2" and default: RC4
		return rc4Crypt(key, data)
	}
}

// cryptFilterParms handles /Crypt in the /Filter chain (PDF 2.0 7.4.10): it is
// not a data filter but declares which crypt filter decrypts this stream -- the name comes
// from /Name of the positionally matching /DecodeParms item, default Identity (no
// encryption). Returns ok=false when the chain has no /Crypt; the caller then decrypts
// with the document default (StmF).
func cryptFilterParms(dict *Dict, resolve func(Object) Object) (name string, ok bool) {
	names := filterNames(dict, resolve)
	index := -1
	for i, f := range names {
		if f == "Crypt" {
			index = i
			break
		}
	}
	if index < 0 {
		return "", false
	}
	parms := dict.Get("DecodeParms")
	if resolve != nil {
		parms = resolve(parms)
	}
	if arr, ok := parms.(Array); ok {
		if index >= len(arr) {
			return "", true
		}
		parms = arr[index]
		if resolve != nil {
			parms = resolve(parms)
		}
	}
	if pd, ok := parms.(*Dict); ok && pd != nil {
		return nameOf(pd.Get("Name")), true
	}
	return "", true
}

// decryptCrypt decrypts streams whose /Filter contains /Crypt; the crypt filter is named by
// name (see cryptFilterParms). Unlike the document default, Identity here (including an
// unknown name and CFM /None) really means no encryption -- it must not go through
// decryptBytes' R2-R4 default path, where "Identity" only means "no named filter" and
// still applies RC4. The cipher is determined by that filter's CFM; R5/R6 always use
// AES-256 + file key (aligned with pdf.js resolveCipher: V=5 ignores CFM, since some
// generators write CFM as AESV2).
func (e *encryption) decryptCrypt(data []byte, num, gen int, name string) []byte {
	if e == nil || len(data) == 0 {
		return data
	}
	var cfm string
	if e.cf != nil && name != "" && name != "Identity" {
		if cfd, ok := e.cf.Get(name).(*Dict); ok {
			cfm = nameOf(cfd.Get("CFM"))
		}
	}
	switch {
	case cfm == "" || cfm == "None":
		return data
	case e.revision >= 5:
		return aesDecrypt(e.fileKey, data)
	}
	key := e.objectKey(num, gen, cfm == "AESV2")
	if cfm == "AESV2" {
		return aesDecrypt(key, data)
	}
	return rc4Crypt(key, data)
}

// rc4Crypt performs RC4 encryption/decryption (symmetric).
func rc4Crypt(key, data []byte) []byte {
	if len(key) == 0 {
		return data
	}
	c, err := rc4.NewCipher(key)
	if err != nil {
		return data
	}
	out := make([]byte, len(data))
	c.XORKeyStream(out, data)
	return out
}

// aesDecrypt performs AES-128-CBC: 16-byte IV prefix, PKCS#5 unpadding.
func aesDecrypt(key, data []byte) []byte {
	if len(data) < 32 || len(data)%16 != 0 { // at least IV + 1 block
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	iv := data[:16]
	body := data[16:]
	mode := cipher.NewCBCDecrypter(block, iv)
	mode.CryptBlocks(body, body)
	// Strip PKCS#5 padding.
	if n := int(body[len(body)-1]); n > 0 && n <= 16 {
		body = body[:len(body)-n]
	}
	return body
}

// bytesOf returns the string bytes of an object.
func bytesOf(v Object) []byte {
	if s, ok := v.(String); ok {
		return s
	}
	return nil
}

// R6 (V5, AES-256) support (ISO 32000-2 7.6.4.3).

// hashR6 implements Algorithm 2.B: the R6 password hash (SHA-2 family rotated by byte
// sum mod 3 + unpadded AES-128-CBC mixing; converges when i >= 64 and last byte <= i-32).
// salt is the Validation/Key Salt (8 bytes); udata is the first 48 bytes of U or empty.
func hashR6(password, salt, udata []byte) []byte {
	return hashAES256(6, password, salt, udata)
}

// hashAES256 implements the V5 password hash: R5 = single-round SHA-256(password+salt+udata)
// truncated to 32 bytes (Acrobat X transitional); R6 = full Algorithm 2.B.
func hashAES256(rev int, password, salt, udata []byte) []byte {
	if rev < 6 {
		sum := sha256.Sum256(append(append(append([]byte{}, password...), salt...), udata...))
		return sum[:32]
	}
	h := sha256.New()
	h.Write(password)
	h.Write(salt)
	h.Write(udata)
	k := h.Sum(nil)[:32]
	e := []byte{0}
	i := 0
	comb := make([]byte, 0, len(password)+len(k)+len(udata))
	k1 := make([]byte, 0, (len(password)+32+len(udata))*64)
	for i < 64 || int(e[len(e)-1]) > i-32 {
		comb = append(comb[:0], password...)
		comb = append(comb, k...)
		comb = append(comb, udata...)
		k1 = k1[:0]
		for j := 0; j < 64; j++ {
			k1 = append(k1, comb...)
		}
		// Unpadded AES-128-CBC: key = k[:16], IV = k[16:32].
		block, err := aes.NewCipher(k[:16])
		if err != nil {
			return nil
		}
		e = make([]byte, len(k1))
		cipher.NewCBCEncrypter(block, k[16:32]).CryptBlocks(e, k1)
		// Big-integer mod 3 shortcut: 256 == 1 (mod 3) -> byte sum mod 3 is equivalent.
		remainder := 0
		for _, b := range e[:16] {
			remainder += int(b)
		}
		remainder %= 3
		switch remainder {
		case 0:
			h = sha256.New()
		case 1:
			h = sha512.New384()
		default:
			h = sha512.New()
		}
		h.Write(e)
		k = h.Sum(nil)
		i++
	}
	return k[:32]
}

// newEncryptionAES256 builds encryption state for V5/R5+R6 (AES-256): /U check
// -> decrypt UE to get file key -> /Perms check.
func newEncryptionAES256(encrypt *Dict, password string, revision int) (*encryption, error) {
	f, err := prepareR6(encrypt)
	if err != nil {
		return nil, err
	}
	e := &encryption{
		keyLen:      32,
		revision:    revision,
		encryptMeta: true,
		r6:          f,
		stmFilter:   nameOf(encrypt.Get("StmF")),
		strFilter:   nameOf(encrypt.Get("StrF")),
	}
	e.cf, _ = encrypt.Get("CF").(*Dict)
	if !checkR6UserPassword(password, f, revision) {
		// owner path (O variant of Algorithm 8): first verify the owner hash
		// (hash(pw + O ValidationSalt + first 48 bytes of U) == first 32 bytes of O);
		// if it passes, decrypt OE with O's Key Salt to recover the file key.
		ownerHash := hashAES256(revision, []byte(password), f.ownerVS, f.uValue[:48])
		if !bytes.Equal(ownerHash, f.oValue[:32]) {
			// Tolerant fallback (aligned with poppler): when both password checks
			// fail but both default crypt filters are Identity, streams and strings
			// are stored plaintext -- the encryption dictionary is decorative and
			// the document remains readable. The nil key keeps decryptBytes on the
			// Identity pass-through path. Seen in hand-built corpus fixtures
			// (encrypted-attachment: broken U hash + Identity defaults).
			if identityDefaults(encrypt) {
				e.fileKey = nil
				return e, nil
			}
			return nil, ErrWrongPassword
		}
		key := deriveR6FileKey(password, f.ownerKS, f.oeValue, f.uValue[:48], revision)
		if len(key) != 32 {
			return nil, ErrWrongPassword
		}
		// Perms check failure is tolerated (aligned with pypdf/pdf.js: non-conforming generators
		// often write rewritten reserved bits; permission bits come from /P).
		e.fileKey = key
		return e, nil
	}
	key := deriveR6FileKey(password, f.userKS, f.ueValue, nil, revision)
	if len(key) != 32 {
		return nil, ErrWrongPassword
	}
	// Perms check failure is tolerated (same as above).
	e.fileKey = key
	return e, nil
}

// identityDefaults reports whether both default crypt filters are Identity
// (streams and strings stored plaintext; empty StmF/StrF means Identity).
func identityDefaults(encrypt *Dict) bool {
	stm := nameOf(encrypt.Get("StmF"))
	str := nameOf(encrypt.Get("StrF"))
	if stm == "" {
		stm = "Identity"
	}
	if str == "" {
		str = "Identity"
	}
	return stm == "Identity" && str == "Identity"
}

// prepareR6 extracts the R6 fields from the encryption dictionary (U/O/OE/UE/Perms and salts).
type r6Fields struct {
	uValue, oValue   []byte // first 32 bytes are the hash
	userVS, userKS   []byte // U's Validation/Key Salts (8 bytes each)
	ownerVS, ownerKS []byte // O's Validation/Key Salts
	ueValue, oeValue []byte // 32 bytes
	permsValue       []byte // 16 bytes
	pValue           int
}

func prepareR6(encrypt *Dict) (*r6Fields, error) {
	r := &r6Fields{pValue: int(toInt(encrypt.Get("P")))}
	r.uValue = bytesOf(encrypt.Get("U"))
	r.oValue = bytesOf(encrypt.Get("O"))
	r.ueValue = bytesOf(encrypt.Get("UE"))
	r.oeValue = bytesOf(encrypt.Get("OE"))
	r.permsValue = bytesOf(encrypt.Get("Perms"))
	if len(r.uValue) < 48 || len(r.oValue) < 48 {
		return nil, errf("R6 encryption dictionary /U or /O shorter than 48 bytes")
	}
	if len(r.ueValue) < 32 || len(r.oeValue) < 32 || len(r.permsValue) != 16 {
		return nil, errf("R6 encryption dictionary missing /UE, /OE or /Perms, or wrong length")
	}
	r.userVS, r.userKS = r.uValue[32:40], r.uValue[40:48]
	r.ownerVS, r.ownerKS = r.oValue[32:40], r.oValue[40:48]
	return r, nil
}

// aes256DecryptNoPadding performs AES-256-CBC decryption with zero IV and no padding (the
// form used for R6 UE/OE and object stream decryption). Input whose length is not a block
// multiple is returned unchanged as unencrypted (tolerant fallback for non-conforming generators).
func aes256DecryptNoPadding(key, data []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		return data
	}
	if len(data) == 0 || len(data)%block.BlockSize() != 0 {
		return data
	}
	iv := make([]byte, block.BlockSize())
	mode := cipher.NewCBCDecrypter(block, iv)
	out := make([]byte, len(data))
	mode.CryptBlocks(out, data)
	return out
}

// checkR6UserPassword is the V5 user password check (input = password +
// ValidationSalt, no udata); compares the first 32 output bytes with the first 32 bytes of /U.
func checkR6UserPassword(password string, f *r6Fields, revision int) bool {
	hash := hashAES256(revision, []byte(password), f.userVS, nil)
	return bytes.Equal(hash, f.uValue[:32])
}

// deriveR6FileKey implements Algorithm 9/11: derive a 32-byte intermediate key from Key Salt
// via the V5 hash, then decrypt UE/OE with AES-256-CBC zero IV to get the 32-byte file
// key. udata is the first 48 bytes of /U (owner path) or empty (user path).
func deriveR6FileKey(password string, keySalt, encrypted []byte, udata []byte, revision int) []byte {
	intermediate := hashAES256(revision, []byte(password), keySalt, udata)
	if len(intermediate) != 32 {
		return nil
	}
	key := aes256DecryptNoPadding(intermediate, encrypted)
	if len(key) != 32 {
		return nil
	}
	return key
}

// verifyR6Perms implements Algorithm 13: after decrypting /Perms, check the 'adb' marker and
// permission bits (R6 permissions are protected by a separate string beyond the plaintext high 32 bits).
func verifyR6Perms(key, permsValue []byte, p int) bool {
	block, err := aes.NewCipher(key)
	if err != nil {
		return false
	}
	// AES-ECB is equivalent to CBC with a zero IV block by block: decrypt manually per block.
	out := make([]byte, len(permsValue))
	for i := 0; i+block.BlockSize() <= len(permsValue); i += block.BlockSize() {
		block.Decrypt(out[i:i+block.BlockSize()], permsValue[i:i+block.BlockSize()])
	}
	if len(out) < 12 || string(out[9:12]) != "adb" {
		return false
	}
	stored := int(uint32(out[0]) | uint32(out[1])<<8 | uint32(out[2])<<16 | uint32(out[3])<<24)
	stored |= int(uint32(out[4]) | uint32(out[5])<<8 | uint32(out[6])<<16 | uint32(out[7])<<24)
	return stored == p
}
