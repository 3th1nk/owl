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
	"strings"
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

// TestEncryptedOOXMLNestedEntryPoints: encrypted OOXML payloads decrypt in
// every entry point that shares parseSniffed (ParseEntry, Archive.Parse,
// Attachments.Parse and recursive attachments), not only Parse.
func TestEncryptedOOXMLNestedEntryPoints(t *testing.T) {
	enc := encFixture(t, "example_password.xlsx")
	plain, err := Parse(t.Context(), NewSource("plain.xlsx", bytes.NewReader(encFixture(t, "example.xlsx"))))
	if err != nil {
		t.Fatalf("Parse plaintext: %v", err)
	}
	plainText := strings.TrimSpace(Text(plain))
	if plainText == "" {
		t.Fatal("plaintext fixture has no text")
	}
	zipData := buildZIP(t, map[string][]byte{"secret.xlsx": enc})

	// ParseEntry and Archive.Parse: missing password, then with password.
	if _, err := ParseEntry(t.Context(), NewSource("a.zip", bytes.NewReader(zipData)), 1); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("ParseEntry missing password = %v", err)
	}
	doc, err := ParseEntry(t.Context(), NewSource("a.zip", bytes.NewReader(zipData)), 1, WithPassword(encPassword))
	if err != nil {
		t.Fatalf("ParseEntry with password: %v", err)
	}
	if doc.Format != FormatXLSX || !strings.Contains(Text(doc), plainText) {
		t.Fatalf("ParseEntry encrypted entry: format=%v text mismatch", doc.Format)
	}
	arch, err := OpenArchive(t.Context(), NewSource("a.zip", bytes.NewReader(zipData)))
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	if _, err := arch.Parse(t.Context(), 1); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("Archive.Parse missing password = %v", err)
	}
	doc, err = arch.Parse(t.Context(), 1, WithPassword(encPassword))
	if err != nil || doc.Format != FormatXLSX || !strings.Contains(Text(doc), plainText) {
		t.Fatalf("Archive.Parse encrypted entry: doc=%v err=%v", doc, err)
	}

	// Attachments.Parse from EML and PDF containers.
	for _, container := range []struct {
		name string
		raw  []byte
	}{
		{"mail.eml", buildEMLWithAttachments(t, map[string][]byte{"secret.xlsx": enc})},
		{"embedded.pdf", buildEmbeddedPDF(t, "secret.xlsx", enc)},
	} {
		atts, err := OpenAttachments(t.Context(), NewSource(container.name, bytes.NewReader(container.raw)))
		if err != nil {
			t.Fatalf("OpenAttachments %s: %v", container.name, err)
		}
		if _, err := atts.Parse(t.Context(), 1); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("%s Parse missing password = %v", container.name, err)
		}
		doc, err := atts.Parse(t.Context(), 1, WithPassword(encPassword))
		if err != nil {
			t.Fatalf("%s Parse with password: %v", container.name, err)
		}
		if doc.Format != FormatXLSX || !strings.Contains(Text(doc), plainText) {
			t.Fatalf("%s encrypted attachment: format=%v text mismatch", container.name, doc.Format)
		}
	}

	// Recursive attachment parsing decrypts before sniffing too.
	rec, err := Parse(t.Context(), NewSource("a.zip", bytes.NewReader(zipData)), WithRecursion(1), WithPassword(encPassword))
	if err != nil {
		t.Fatalf("Parse recursive encrypted zip: %v", err)
	}
	if !strings.Contains(Text(rec), plainText) {
		t.Fatal("recursive encrypted xlsx attachment text missing")
	}
	noPw, err := Parse(t.Context(), NewSource("a.zip", bytes.NewReader(zipData)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse recursive encrypted zip without password: %v", err)
	}
	var failed bool
	for _, d := range noPw.Diagnostics {
		if d.Code == "container.attachment_failed" && strings.Contains(d.Message, "password") {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("recursive encrypted attachment without password should diagnose attachment_failed, got %+v", noPw.Diagnostics)
	}
}
