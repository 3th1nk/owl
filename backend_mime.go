package owl

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// mimeEntity is the parse result of a MIME entity (shared by MHTML/EML). Body
// is decoded according to Content-Transfer-Encoding; charset conversion is left
// to the consumer based on MediaType.
type mimeEntity struct {
	Header      textproto.MIMEHeader
	MediaType   string
	Params      map[string]string
	Disposition string
	Filename    string
	Body        []byte
	Parts       []*mimeEntity
}

// parseMIME parses an entity with MIME headers (headers + blank line + body).
func parseMIME(data []byte) (*mimeEntity, error) {
	br := bufio.NewReader(bytes.NewReader(data))
	hdr, err := textproto.NewReader(br).ReadMIMEHeader()
	if err != nil {
		return nil, fmt.Errorf("mime: parse header: %w", err)
	}
	body, _ := io.ReadAll(br)
	return parseMIMEEntity(hdr, body, 0)
}

func parseMIMEEntity(hdr textproto.MIMEHeader, rawBody []byte, depth int) (*mimeEntity, error) {
	if depth > 16 {
		return nil, fmt.Errorf("mime: nesting too deep")
	}
	e := &mimeEntity{Header: hdr}
	ct := hdr.Get("Content-Type")
	if ct == "" {
		e.MediaType = "text/plain"
		e.Params = map[string]string{}
	} else {
		mt, params, err := mime.ParseMediaType(ct)
		if err != nil {
			e.MediaType = strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
			e.Params = map[string]string{}
		} else {
			e.MediaType = strings.ToLower(mt)
			e.Params = params
		}
	}
	if cd := hdr.Get("Content-Disposition"); cd != "" {
		if disp, params, err := mime.ParseMediaType(cd); err == nil {
			e.Disposition = strings.ToLower(disp)
			e.Filename = mimeDecodeHeader(params["filename"])
		}
	}
	if e.Filename == "" {
		e.Filename = mimeDecodeHeader(e.Params["name"])
	}

	if strings.HasPrefix(e.MediaType, "multipart/") {
		boundary := e.Params["boundary"]
		if boundary == "" {
			return e, nil
		}
		mr := multipart.NewReader(bytes.NewReader(rawBody), boundary)
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			partBody, _ := io.ReadAll(part)
			child, err := parseMIMEEntity(part.Header, partBody, depth+1)
			if err != nil {
				part.Close()
				continue
			}
			e.Parts = append(e.Parts, child)
			part.Close()
		}
		return e, nil
	}

	cte := strings.ToLower(strings.TrimSpace(hdr.Get("Content-Transfer-Encoding")))
	e.Body = decodeCTE(cte, rawBody)
	if e.MediaType == "message/rfc822" {
		// The decoded body is kept: an attached message is itself attachment
		// media (its bytes are the attached .eml payload).
		if child, err := parseMIME(e.Body); err == nil {
			e.Parts = append(e.Parts, child)
		}
	}
	return e, nil
}

// decodeCTE decodes the body according to Content-Transfer-Encoding.
func decodeCTE(cte string, b []byte) []byte {
	switch cte {
	case "base64":
		clean := make([]byte, 0, len(b))
		for _, c := range b {
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				continue
			}
			clean = append(clean, c)
		}
		if out, err := base64.StdEncoding.DecodeString(string(clean)); err == nil {
			return out
		}
		if out, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(string(clean), "=")); err == nil {
			return out
		}
		return nil
	case "quoted-printable":
		out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(b)))
		if err == nil {
			return out
		}
		return out
	default:
		return b
	}
}

// text decodes the entity body to UTF-8 using the declared charset.
func (e *mimeEntity) text() []byte {
	return mimeDecodeCharset(e.Body, e.MediaType, e.Params)
}

// mimeDecodeCharset decodes the body using the charset parameter or content sniffing.
func mimeDecodeCharset(data []byte, mediaType string, params map[string]string) []byte {
	if cs := strings.TrimSpace(params["charset"]); cs != "" {
		if strings.EqualFold(cs, "utf-8") || strings.EqualFold(cs, "utf8") {
			if utf8.Valid(data) {
				return data
			}
		}
		if r, err := charset.NewReaderLabel(cs, bytes.NewReader(data)); err == nil {
			if out, err := io.ReadAll(r); err == nil {
				return out
			}
		}
		return data
	}
	if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		if r, err := charset.NewReader(bytes.NewReader(data), "text/html"); err == nil {
			if out, err := io.ReadAll(r); err == nil && len(out) > 0 {
				return out
			}
		}
	}
	if utf8.Valid(data) {
		return data
	}
	if r, err := charset.NewReaderLabel("windows-1252", bytes.NewReader(data)); err == nil {
		if out, err := io.ReadAll(r); err == nil {
			return out
		}
	}
	return data
}

// mimeDecodeHeader decodes RFC 2047 encoded words (Subject/From etc. headers).
func mimeDecodeHeader(s string) string {
	if s == "" {
		return ""
	}
	dec := &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	if out, err := dec.DecodeHeader(s); err == nil {
		return out
	}
	return s
}

// walkMIMELeaves walks leaf entities depth-first (those without child parts).
func walkMIMELeaves(e *mimeEntity, fn func(*mimeEntity)) {
	if len(e.Parts) == 0 {
		fn(e)
		return
	}
	for _, c := range e.Parts {
		walkMIMELeaves(c, fn)
	}
}

// setRootAttrIfAbsent sets a root node attribute without overwriting an existing one.
func setRootAttrIfAbsent(doc *Document, key string, val any) {
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	if _, ok := root.Attrs[key]; !ok {
		root.Attrs[key] = val
	}
}
