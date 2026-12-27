package xls

import (
	"errors"
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/cfb"
)

// The fixtures come from the msoffcrypto-tool test suite (MIT, see
// testdata/README.md): real Office-encrypted workbooks with known passwords
// and plaintext twins for parsed-output comparison.
const (
	rc4Password  = "Password1234_"
	xorPassword  = "123456789012345"
	rc4Fixture   = "testdata/rc4cryptoapi_password.xls"
	rc4Plain     = "testdata/rc4cryptoapi_password_plain.xls"
	xorFixture   = "testdata/xor_password_123456789012345.xls"
	xorPlainPath = "testdata/xor_password_123456789012345_plain.xls"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// workbookStream extracts the Workbook stream exactly like the backend does.
func workbookStream(t *testing.T, data []byte) []byte {
	t.Helper()
	f, err := cfb.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := f.Stream("Workbook")
	if err != nil {
		if b, err2 := f.Stream("Book"); err2 == nil {
			return b
		}
		t.Fatal(err)
	}
	return stream
}

// dumpSheets renders the parsed sheets for comparison across the encrypted
// and the plain workbook.
func dumpSheets(t *testing.T, sheets []Sheet) string {
	t.Helper()
	out := ""
	for _, sh := range sheets {
		out += sh.Name + "\n"
		for _, row := range sh.Cells {
			for _, c := range row {
				if c.Text != "" {
					out += c.Text + "\n"
				}
			}
		}
	}
	return out
}

func TestRC4CryptoAPIWorkbook(t *testing.T) {
	enc := readFixture(t, rc4Fixture)
	sheetsEnc, err := Parse(workbookStream(t, enc), rc4Password)
	if err != nil {
		t.Fatalf("Parse encrypted: %v", err)
	}
	plain := readFixture(t, rc4Plain)
	sheetsPlain, err := Parse(workbookStream(t, plain), "")
	if err != nil {
		t.Fatalf("Parse plain twin: %v", err)
	}
	if dumpSheets(t, sheetsEnc) != dumpSheets(t, sheetsPlain) {
		t.Fatalf("decrypted output differs from the plaintext twin")
	}
}

func TestXORObfuscatedWorkbook(t *testing.T) {
	enc := readFixture(t, xorFixture)
	sheetsEnc, err := Parse(workbookStream(t, enc), xorPassword)
	if err != nil {
		t.Fatalf("Parse encrypted: %v", err)
	}
	plain := readFixture(t, xorPlainPath)
	sheetsPlain, err := Parse(workbookStream(t, plain), "")
	if err != nil {
		t.Fatalf("Parse plain twin: %v", err)
	}
	if dumpSheets(t, sheetsEnc) != dumpSheets(t, sheetsPlain) {
		t.Fatalf("decrypted output differs from the plaintext twin")
	}
}

func TestWrongPassword(t *testing.T) {
	enc := readFixture(t, rc4Fixture)
	if _, err := Parse(workbookStream(t, enc), "wrong-password"); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("rc4 wrong password error = %v", err)
	}
	xor := readFixture(t, xorFixture)
	if _, err := Parse(workbookStream(t, xor), "wrong-password"); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("xor wrong password error = %v", err)
	}
}

func TestMissingPassword(t *testing.T) {
	enc := readFixture(t, rc4Fixture)
	if _, err := Parse(workbookStream(t, enc), ""); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("missing password error = %v", err)
	}
}

func TestUnencryptedIgnored(t *testing.T) {
	plain := readFixture(t, rc4Plain)
	if _, err := Parse(workbookStream(t, plain), ""); err != nil {
		t.Fatalf("plain workbook with empty password: %v", err)
	}
}
