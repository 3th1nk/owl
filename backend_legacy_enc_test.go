package owl

// Password-protected legacy Office end-to-end tests: encrypted DOC/PPT/XLS
// parse with WithPassword and produce the same text as their plaintext twins.
// Fixtures: msoffcrypto-tool test suite (MIT), password Password1234_ (DOC,
// PPT, XLS rc4cryptoapi) and 123456789012345 (XLS xor).

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

const legacyPassword = "Password1234_"

func legacyFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseEncryptedDOC(t *testing.T) {
	enc := legacyFixture(t, "testdata/legacy-office/rc4cryptoapi_password.doc")
	plain := legacyFixture(t, "testdata/legacy-office/rc4cryptoapi_password_plain.doc")
	docEnc, err := Parse(t.Context(), NewSource("enc.doc", bytes.NewReader(enc)), WithPassword(legacyPassword))
	if err != nil {
		t.Fatalf("Parse encrypted doc: %v", err)
	}
	if docEnc.Format != FormatDOC {
		t.Fatalf("format = %s", docEnc.Format)
	}
	docPlain, err := Parse(t.Context(), NewSource("plain.doc", bytes.NewReader(plain)))
	if err != nil {
		t.Fatalf("Parse plain twin: %v", err)
	}
	if Text(docEnc) != Text(docPlain) {
		t.Fatalf("decrypted DOC text differs from the plaintext twin:\n--- enc ---\n%s\n--- plain ---\n%s", Text(docEnc), Text(docPlain))
	}
}

func TestParseEncryptedPPT(t *testing.T) {
	enc := legacyFixture(t, "testdata/legacy-office/rc4cryptoapi_password.ppt")
	plain := legacyFixture(t, "testdata/legacy-office/rc4cryptoapi_password_plain.ppt")
	pptEnc, err := Parse(t.Context(), NewSource("enc.ppt", bytes.NewReader(enc)), WithPassword(legacyPassword))
	if err != nil {
		t.Fatalf("Parse encrypted ppt: %v", err)
	}
	if pptEnc.Format != FormatPPT {
		t.Fatalf("format = %s", pptEnc.Format)
	}
	pptPlain, err := Parse(t.Context(), NewSource("plain.ppt", bytes.NewReader(plain)))
	if err != nil {
		t.Fatalf("Parse plain twin: %v", err)
	}
	if Text(pptEnc) != Text(pptPlain) {
		t.Fatalf("decrypted PPT text differs from the plaintext twin:\n--- enc ---\n%s\n--- plain ---\n%s", Text(pptEnc), Text(pptPlain))
	}
}

func TestParseEncryptedXLS(t *testing.T) {
	enc := legacyFixture(t, "internal/xls/testdata/rc4cryptoapi_password.xls")
	plain := legacyFixture(t, "internal/xls/testdata/rc4cryptoapi_password_plain.xls")
	xlsEnc, err := Parse(t.Context(), NewSource("enc.xls", bytes.NewReader(enc)), WithPassword(legacyPassword))
	if err != nil {
		t.Fatalf("Parse encrypted xls: %v", err)
	}
	if xlsEnc.Format != FormatXLS {
		t.Fatalf("format = %s", xlsEnc.Format)
	}
	xlsPlain, err := Parse(t.Context(), NewSource("plain.xls", bytes.NewReader(plain)))
	if err != nil {
		t.Fatalf("Parse plain twin: %v", err)
	}
	if Text(xlsEnc) != Text(xlsPlain) {
		t.Fatalf("decrypted XLS text differs from the plaintext twin")
	}
}

func TestParseLegacyEncryptedNoPassword(t *testing.T) {
	for _, name := range []string{
		"testdata/legacy-office/rc4cryptoapi_password.doc",
		"testdata/legacy-office/rc4cryptoapi_password.ppt",
		"internal/xls/testdata/rc4cryptoapi_password.xls",
	} {
		data := legacyFixture(t, name)
		if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data))); !errors.Is(err, ErrPasswordRequired) {
			t.Errorf("%s: missing password error = %v", name, err)
		}
		if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data)), WithPassword("wrong")); !errors.Is(err, ErrPasswordRequired) {
			t.Errorf("%s: wrong password error = %v", name, err)
		}
	}
}

// TestUnencryptedLegacyIgnored the unencrypted legacy formats must not trip
// the decryption path (the detection reads FIB/CurrentUser markers).
func TestUnencryptedLegacyIgnored(t *testing.T) {
	for _, name := range []string{
		"testdata/legacy-office/rc4cryptoapi_password_plain.doc",
		"testdata/legacy-office/rc4cryptoapi_password_plain.ppt",
		"internal/xls/testdata/rc4cryptoapi_password_plain.xls",
	} {
		data := legacyFixture(t, name)
		if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse(t.Context(), NewSource("plain.doc", bytes.NewReader(legacyFixture(t, "testdata/legacy-office/rc4cryptoapi_password_plain.doc"))), WithPassword("whatever")); err != nil {
		t.Errorf("plain doc with a password must ignore it: %v", err)
	}
}
