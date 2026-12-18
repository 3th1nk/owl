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

// ErrWrongPassword 表示密码校验失败（区别于 ErrEncrypted）。
var ErrWrongPassword = errors.New("pdf: incorrect password")

// padBytes 为规范规定的 32 字节密码填充（ISO 32000 7.6.3.3）。
var padBytes = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56,
	0xFF, 0xFA, 0x01, 0x08, 0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80,
	0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// saltConst 为 AESV2 对象密钥派生的追加常量（"sAlT"）。
var saltConst = []byte{0x73, 0x41, 0x6C, 0x54}

// encryption 为标准 security handler（/Filter /Standard）R2–R6 的
// 解密状态（R2–R4 为 RC4/AESV2，R5/R6 为 AES-256，后者另见 r6Fields）。
type encryption struct {
	fileKey     []byte
	keyLen      int // 文件密钥字节数（Length/8）
	revision    int
	encryptMeta bool
	stmFilter   string    // 流的 crypt filter 名（StmF），空为 Identity
	strFilter   string    // 字符串的 crypt filter 名（StrF）
	cf          *Dict     // /CF crypt filter 字典
	r6          *r6Fields // R6 字段（仅 R6 非空）
}

// newEncryption 从加密字典与 /ID 首项派生文件密钥（Algorithm 2），
// 并按 Algorithm 3/4/5 校验密码。
func newEncryption(encrypt *Dict, id0 []byte, password string) (*encryption, error) {
	if nameOf(encrypt.Get("Filter")) != "Standard" {
		return nil, errf("不支持的 security handler: %q", nameOf(encrypt.Get("Filter")))
	}
	revision := int(toInt(encrypt.Get("R")))
	if revision == 5 || revision == 6 {
		// R5（Acrobat X 过渡版，已废弃）与 R6 唯一算法差异是密码
		// 哈希为单轮 SHA-256；盐布局、UE/OE 与流/字符串解密完全
		// 相同（对齐 pypdf AlgV5 / pdf.js PDF17，2026-12-11 核实）。
		return newEncryptionAES256(encrypt, password, revision)
	}
	if revision < 2 || revision > 4 {
		return nil, errf("不支持的 security handler 修订: R%d", revision)
	}
	// 密钥长度按 /Length（位）取，缺失时 V1/V2 缺省 40 位、R3+ 缺省
	// 128 位（对齐 pdf.js：/Length 存在即尊重，不再按修订强制覆盖）。
	// MD5 派生上限 16 字节，超出不合法，封顶。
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

	// 密码尝试序列（对齐 pdf.js）：先按用户密码走 Algorithm 5 校验；
	// 失败后把密码当作所有者密码按 Algorithm 3 逆解出用户密码重试
	// （空密码加密文档常用 owner-only 机制）。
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
	// V=4 且密钥不足 16 字节：补零到 16（Acrobat 的未文档化行为，
	// pdf.js #19555，issue19484_1/2 即此——/U 校验仍按原长度，
	// 补零只影响其后的对象密钥派生）。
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

// padPassword 密码补齐或截断到 32 字节。
func padPassword(password string) []byte {
	b := []byte(password)
	if len(b) >= 32 {
		return b[:32]
	}
	return append(b, padBytes[:32-len(b)]...)
}

// fileKey 为 Algorithm 2：文件密钥派生。encryptMeta 为 R4 的
// /EncryptMetadata 值（缺省 true；false 时追加 FFFFFFFF）。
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

	// R3+：50 次 RC4 迭代（密钥为前 keyLen 字节）。
	if revision >= 3 {
		for round := 0; round < 50; round++ {
			h2 := md5.New()
			h2.Write(sum[:keyLen])
			sum = h2.Sum(nil)
		}
	}
	return sum[:keyLen]
}

// checkUserPassword 为 Algorithm 4/5 的 /U 校验。
func checkUserPassword(password string, oValue, uValue []byte, p int, id0 []byte, revision, keyLen int, encryptMeta bool) bool {
	if len(uValue) < 16 {
		return false
	}
	u := computeUValue(password, oValue, p, id0, revision, keyLen, encryptMeta)
	return bytes.Equal(u[:16], uValue[:16])
}

// computeUValue 为 Algorithm 4（R2）与 Algorithm 5（R3+）：
// 用户密码 → /U 的前 16 字节。R3+ 的起步值为 RC4(key, MD5(pad+ID0))。
func computeUValue(password string, oValue []byte, p int, id0 []byte, revision, keyLen int, encryptMeta bool) []byte {
	// Algorithm 5 步骤 a 是完整的 Algorithm 2（/O 参与、含
	// EncryptMetadata 处理），不可省略。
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
		return val // 前 16 字节参与校验
	}
	return rc4Crypt(key, padPassword(password))
}

// decodeUserPassword 为 Algorithm 3 的逆（pdf.js #decodeUserPassword）：
// 以所有者密码从 /O 恢复用户密码。R3+ 时 MD5 自身迭代 50 轮后，
// 按 j=19→0 逐轮 RC4（密钥为 hash 与 j 异或）。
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

// objectKey 为 Algorithm 1：对象级密钥（n+5 位上限）。
// aes 为 true 时追加 "sAlT" 常量（AESV2）。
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

// cryptFilterFor 返回指定用途的 crypt filter 名与 CFM。
// 用途 Identity 时返回空名（不加密）。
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
	return "", "V2" // 无 CF 字典时按 R2/R3 的 RC4 缺省
}

// decryptBytes 解密一段对象数据：R2–R4 的密钥掺对象号与代数（无
// /CF 时缺省仍解密，"Identity" 只是 cryptFilterFor 对"无命名 filter"
// 的表达）；R6（AESV3）直接用 32 字节文件密钥，格式同 AESV2（前置
// IV + PKCS# 填充）。aes256DecryptNoPadding 的零 IV 无填充形态仅用于
// UE/OE 解密。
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
		return data // 未知 CFM：容错直通
	}
	_, cfm := e.cryptFilterFor(forStream)
	key := e.objectKey(num, gen, cfm == "AESV2")
	switch cfm {
	case "AESV2":
		return aesDecrypt(key, data)
	default: // "V2" 与缺省：RC4
		return rc4Crypt(key, data)
	}
}

// cryptFilterParms 处理 /Filter 链里的 /Crypt（PDF 2.0 §7.4.10）：它不是
// 数据滤镜，而是声明本流用哪个 crypt filter 解密——名字取 /DecodeParms
// 里与之对位的项的 /Name，缺省 Identity（不加密）。链里没有 /Crypt 时
// 返回 ok=false，调用方按文档缺省（StmF）解密。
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

// decryptCrypt 解密 /Filter 含 /Crypt 的流，crypt filter 由 name 指定
// （见 cryptFilterParms）。与文档缺省不同，这里的 Identity（含查无此名
// 与 CFM /None）是真义的不加密——不能走 decryptBytes 的 R2–R4 缺省路径，
// 那里的 "Identity" 只表示"无命名 filter"而照常 RC4。加密方法由该 filter
// 的 CFM 决定；R5/R6 恒为 AES-256 + 文件密钥（对齐 pdf.js resolveCipher：
// V=5 不看 CFM，有生成器把 CFM 写成 AESV2）。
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

// rc4Crypt RC4 加解密（对称）。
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

// aesDecrypt AES-128-CBC：IV 前置 16 字节，PKCS#5 去填充。
func aesDecrypt(key, data []byte) []byte {
	if len(data) < 32 || len(data)%16 != 0 { // 至少 IV + 1 块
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
	// 去 PKCS#5 填充。
	if n := int(body[len(body)-1]); n > 0 && n <= 16 {
		body = body[:len(body)-n]
	}
	return body
}

// bytesOf 取对象的字符串字节值。
func bytesOf(v Object) []byte {
	if s, ok := v.(String); ok {
		return s
	}
	return nil
}

// ---------- R6（V5，AES-256）支持（ISO 32000-2 7.6.4.3） ----------

// hashR6 为 Algorithm 2.B：R6 的密码哈希（SHA-2 家族按字节和模 3
// 轮换 + AES-128-CBC 无填充混合，i ≥ 64 且末字节 ≤ i-32 时收敛）。
// salt 为 Validation/Key Salt（8 字节），udata 为 U 的前 48 字节或空。
func hashR6(password, salt, udata []byte) []byte {
	return hashAES256(6, password, salt, udata)
}

// hashAES256 为 V5 密码哈希：R5 = 单轮 SHA-256(password+salt+udata)
// 截 32 字节（Acrobat X 过渡版）；R6 = 完整 Algorithm 2.B。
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
		// AES-128-CBC 无填充：key = k[:16]、IV = k[16:32]。
		block, err := aes.NewCipher(k[:16])
		if err != nil {
			return nil
		}
		e = make([]byte, len(k1))
		cipher.NewCBCEncrypter(block, k[16:32]).CryptBlocks(e, k1)
		// 大整数 mod 3 简化：256 ≡ 1 (mod 3) → 字节和取模等价。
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

// newEncryptionAES256 为 V5/R5+R6（AES-256）的加密状态：/U 校验
// → UE 解密得文件密钥 → /Perms 校验。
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
		// owner 路径（Algorithm 8 的 O 版）：先校验 owner 哈希
		// （hash(pw + O 的 ValidationSalt + U 前 48 字节) == O 前 32 字节），
		// 通过后以 O 的 Key Salt 解 OE 恢复文件密钥。
		ownerHash := hashAES256(revision, []byte(password), f.ownerVS, f.uValue[:48])
		if !bytes.Equal(ownerHash, f.oValue[:32]) {
			return nil, ErrWrongPassword
		}
		key := deriveR6FileKey(password, f.ownerKS, f.oeValue, f.uValue[:48], revision)
		if len(key) != 32 {
			return nil, ErrWrongPassword
		}
		// Perms 校验失败仅容忍（对齐 pypdf/pdf.js：非规范生成器常写入
		// 重写的保留位，权限位以 /P 为准）。
		e.fileKey = key
		return e, nil
	}
	key := deriveR6FileKey(password, f.userKS, f.ueValue, nil, revision)
	if len(key) != 32 {
		return nil, ErrWrongPassword
	}
	// Perms 校验失败仅容忍（同上）。
	e.fileKey = key
	return e, nil
}

// prepareR6 从加密字典抽取 R6 各字段（U/O/OE/UE/Perms 与 salts）。
type r6Fields struct {
	uValue, oValue   []byte // 前 32 字节哈希
	userVS, userKS   []byte // U 的 Validation/Key Salt（各 8 字节）
	ownerVS, ownerKS []byte // O 的 Validation/Key Salt
	ueValue, oeValue []byte // 32 字节
	permsValue       []byte // 16 字节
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
		return nil, errf("R6 加密字典的 /U 或 /O 长度不足 48 字节")
	}
	if len(r.ueValue) < 32 || len(r.oeValue) < 32 || len(r.permsValue) != 16 {
		return nil, errf("R6 加密字典的 /UE /OE /Perms 缺失或长度不符")
	}
	r.userVS, r.userKS = r.uValue[32:40], r.uValue[40:48]
	r.ownerVS, r.ownerKS = r.oValue[32:40], r.oValue[40:48]
	return r, nil
}

// aes256DecryptNoPadding AES-256-CBC 零 IV 无填充解密（R6 的 UE/OE
// 与对象流解密形态）。长度非块倍数的输入视为未加密原样返回
// （非规范生成器的容忍降级）。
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

// checkR6UserPassword 为 V5 的用户密码校验（输入 = 密码 +
// ValidationSalt，无 udata）输出前 32 字节对比 /U 前 32 字节。
func checkR6UserPassword(password string, f *r6Fields, revision int) bool {
	hash := hashAES256(revision, []byte(password), f.userVS, nil)
	return bytes.Equal(hash, f.uValue[:32])
}

// deriveR6FileKey 为 Algorithm 9/11：由 Key Salt 走 V5 哈希派生中间
// 密钥（32 字节）后，AES-256-CBC 零 IV 解密 UE/OE 得到 32 字节文件
// 密钥。udata 为 /U 前 48 字节（owner 路径）或空（user 路径）。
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

// verifyR6Perms 为 Algorithm 13：/Perms 解密后校验 'adb' 标记与
// 权限位（R6 的权限以明文高 32 位之外的独立串保护）。
func verifyR6Perms(key, permsValue []byte, p int) bool {
	block, err := aes.NewCipher(key)
	if err != nil {
		return false
	}
	// AES-ECB 等价于 IV 为零的 CBC 逐块模式：手动逐块解密。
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
