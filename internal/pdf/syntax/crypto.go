package syntax

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"errors"
)

// ErrWrongPassword 表示密码校验失败（区别于 ErrEncrypted）。
var ErrWrongPassword = errors.New("pdf: 密码错误")

// padBytes 为规范规定的 32 字节密码填充（ISO 32000 7.6.3.3）。
var padBytes = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56,
	0xFF, 0xFA, 0x01, 0x08, 0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80,
	0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// saltConst 为 AESV2 对象密钥派生的追加常量（"sAlT"）。
var saltConst = []byte{0x73, 0x41, 0x6C, 0x54}

// encryption 为标准 security handler（/Filter /Standard）R2–R4 的
// 解密状态。AES-256（V5/R6）不支持，见仓库 AGENTS.md 欠账。
type encryption struct {
	fileKey     []byte
	keyLen      int // 文件密钥字节数（Length/8）
	revision    int
	encryptMeta bool
	stmFilter   string // 流的 crypt filter 名（StmF），空为 Identity
	strFilter   string // 字符串的 crypt filter 名（StrF）
	cf          *Dict  // /CF crypt filter 字典
}

// newEncryption 从加密字典与 /ID 首项派生文件密钥（Algorithm 2），
// 并按 Algorithm 3/4/5 校验密码。
func newEncryption(encrypt *Dict, id0 []byte, password string) (*encryption, error) {
	if nameOf(encrypt.Get("Filter")) != "Standard" {
		return nil, errf("不支持的 security handler: %q", nameOf(encrypt.Get("Filter")))
	}
	revision := int(toInt(encrypt.Get("R")))
	if revision < 2 || revision > 4 {
		return nil, errf("不支持的 security handler 修订: R%d", revision)
	}
	keyLen := int(toInt(encrypt.Get("Length")) / 8)
	if keyLen == 0 {
		keyLen = 5 // V1/V2 缺省 40 位
	}
	if revision >= 3 {
		keyLen = 16 // R3+ 固定 128 位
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
		if !checkUserPassword(pw, oValue, uValue, pValue, id0, revision, keyLen) {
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
func checkUserPassword(password string, oValue, uValue []byte, p int, id0 []byte, revision, keyLen int) bool {
	if len(uValue) < 16 {
		return false
	}
	u := computeUValue(password, oValue, p, id0, revision, keyLen)
	return bytes.Equal(u[:16], uValue[:16])
}

// computeUValue 为 Algorithm 4（R2）与 Algorithm 5（R3+）：
// 用户密码 → /U 的前 16 字节。R3+ 的起步值为 RC4(key, MD5(pad+ID0))。
func computeUValue(password string, oValue []byte, p int, id0 []byte, revision, keyLen int) []byte {
	// Algorithm 5 步骤 a 是完整的 Algorithm 2（/O 参与），不可省略。
	key := fileKey(password, oValue, p, id0, revision, keyLen, true)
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

// decryptBytes 解密一段对象数据（对象号与代数参与密钥）。
func (e *encryption) decryptBytes(data []byte, num, gen int, forStream bool) []byte {
	if e == nil || len(data) == 0 {
		return data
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
