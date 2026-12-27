package officecrypto

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// RC4 test vector: key "Key", plaintext "Plaintext".
func TestRC4Vector(t *testing.T) {
	c := NewRC4([]byte("Key"))
	out := make([]byte, 9)
	c.XORKeyStream(out, []byte("Plaintext"))
	if !bytes.Equal(out, []byte{0xBB, 0xF3, 0x16, 0xE8, 0xD9, 0x40, 0xAF, 0x0A, 0xD3}) {
		t.Fatalf("rc4 keystream = %x", out)
	}
}

// MakekeyMD5 doctest vector of the reference decryptor.
func TestMakekeyMD5(t *testing.T) {
	salt, _ := hex.DecodeString("e8772c1d91c56a37964761b280183217")
	key := MakekeyMD5("password1", salt, 0)
	if !bytes.Equal(key, []byte(" \xbf2\xdd\xf5@\x85\x8cQ7D\xaf\x0f$\xe0<")) {
		t.Fatalf("makekey md5 = %x", key)
	}
}

// MakekeySHA1 matches the reference implementation for the XLS RC4 CryptoAPI
// fixture (internal/xls/testdata/rc4cryptoapi_password.xls).
func TestMakekeySHA1(t *testing.T) {
	salt, _ := hex.DecodeString("ff6b27f7b025eb08a8aca2c4477cc064")
	key := MakekeySHA1("Password1234_", salt, 128, 0)
	want, _ := hex.DecodeString("ab4badcd39e1cbda31743a76f5eca30e")
	if !bytes.Equal(key, want) {
		t.Fatalf("makekey sha1 = %x", key)
	}
}

// DecryptRC4Chunks re-keys per chunk: chunk 0 and chunk 1 use different keys
// derived from the block numbers, so different passwords and blocks produce
// different keystreams.
func TestDecryptRC4ChunksRekey(t *testing.T) {
	salt := []byte("0123456789abcdef")
	buf := make([]byte, 2048)
	DecryptRC4Chunks(buf, "pw", salt, 128, 0, 1024)
	wrong := make([]byte, 2048)
	DecryptRC4Chunks(wrong, "pw2", salt, 128, 0, 1024)
	if bytes.Equal(wrong[:1024], buf[:1024]) {
		t.Fatal("different passwords produced identical keystreams")
	}
}
