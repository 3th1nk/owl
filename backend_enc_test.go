package owl

// Password-protected OOXML end-to-end tests: an encrypted compound container
// must decrypt with WithPassword and re-sniff its real format (the decrypted
// zip decides, not the container), and fail with ErrPasswordRequired without
// a usable password. Fixtures: internal/ooxml/encrypt/testdata (MIT, see the
// README there), password Password1234_.

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

const encPassword = "Password1234_"

func encFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("internal/ooxml/encrypt/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestParseEncryptedXLSX an encrypted workbook parses with the password and
// yields exactly the plaintext workbook's text.
func TestParseEncryptedXLSX(t *testing.T) {
	enc := encFixture(t, "example_password.xlsx")
	docEnc, err := Parse(t.Context(), NewSource("encrypted.xlsx", bytes.NewReader(enc)), WithPassword(encPassword))
	if err != nil {
		t.Fatalf("Parse with password: %v", err)
	}
	if docEnc.Format != FormatXLSX || docEnc.Source.MIME != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("format after decrypt: %s (%s)", docEnc.Format, docEnc.Source.MIME)
	}
	plain := encFixture(t, "example.xlsx")
	docPlain, err := Parse(t.Context(), NewSource("plain.xlsx", bytes.NewReader(plain)))
	if err != nil {
		t.Fatalf("Parse plaintext twin: %v", err)
	}
	if Text(docEnc) != Text(docPlain) {
		t.Fatal("decrypted workbook text differs from the plaintext workbook")
	}
}

// TestParseEncryptedDocxFormat the encrypted container must surface as DOCX
// after decryption (the format comes from the decrypted zip, not from the CFB
// container) -- a regression guard against container-level classification.
func TestParseEncryptedDocxFormat(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("encrypted.docx", bytes.NewReader(encFixture(t, "ecma376standard_password.docx"))), WithPassword(encPassword))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatDOCX || doc.Source.MIME != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
		t.Fatalf("format after decrypt: %s (%s)", doc.Format, doc.Source.MIME)
	}
}

// TestParseEncryptedNoPassword without a password the parse fails with the
// dedicated error, for both the no-password and the wrong-password cases.
func TestParseEncryptedNoPassword(t *testing.T) {
	enc := encFixture(t, "example_password.xlsx")
	if _, err := Parse(t.Context(), NewSource("encrypted.xlsx", bytes.NewReader(enc))); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("missing password error = %v", err)
	}
	if _, err := Parse(t.Context(), NewSource("encrypted.xlsx", bytes.NewReader(enc)), WithPassword("wrong")); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("wrong password error = %v", err)
	}
}
