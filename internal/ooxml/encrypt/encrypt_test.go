package encrypt

import (
	"os"
	"strings"
	"testing"
)

const fixturePassword = "Password1234_"

// The fixtures come from the msoffcrypto-tool test suite (MIT, see
// testdata/README.md): real Office-encrypted files with known passwords and
// committed plaintext twins for exact byte comparison.
func decryptFixture(t *testing.T, encrypted, plain, password string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + encrypted)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Decrypt(data, password)
	if err != nil {
		t.Fatalf("Decrypt(%s): %v", encrypted, err)
	}
	want, err := os.ReadFile("testdata/" + plain)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(want) {
		t.Fatalf("Decrypt(%s): %d bytes, want the %d-byte plaintext twin", encrypted, len(out), len(want))
	}
	return out
}

func TestAgileSHA512(t *testing.T) {
	decryptFixture(t, "example_password.xlsx", "example.xlsx", fixturePassword)
	decryptFixture(t, "example_password.docx", "example.docx", fixturePassword)
}

func TestAgileSHA1(t *testing.T) {
	decryptFixture(t, "ecma376agile_sha1_password.xlsx", "example.xlsx", fixturePassword)
}

func TestStandard(t *testing.T) {
	out := decryptFixture(t, "ecma376standard_password.docx", "ecma376standard_password_plain.docx", fixturePassword)
	if string(out[:4]) != zipMagic {
		t.Fatalf("decrypted standard package does not start with the zip magic")
	}
}

func TestWrongPassword(t *testing.T) {
	data, err := os.ReadFile("testdata/example_password.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Decrypt(data, "wrong-password")
	if err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Fatalf("wrong password error = %v", err)
	}
}

func TestNotEncrypted(t *testing.T) {
	_, err := Decrypt([]byte("not a compound file at all"), "pw")
	if err == nil || !strings.Contains(err.Error(), "container") {
		t.Fatalf("non-CFB input error = %v", err)
	}
}

func TestEmptyPassword(t *testing.T) {
	if _, err := Decrypt(nil, ""); err == nil {
		t.Fatalf("empty password error = %v", err)
	}
}
