package owl

// XML/text charset decoding shared by the EPUB/ODF/OFD content paths.

import (
	"bytes"
	"unicode/utf16"
)

// decodeXMLCharset handles XML bytes as UTF-8/BOM; for non-UTF-8 input it
// decodes per UTF-16 BOM or falls back to UTF-8 (EPUB/ODF specs require
// UTF-8/UTF-16).
func decodeXMLCharset(data []byte) []byte {
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		if out := decodeUTF16(data); out != nil {
			return out
		}
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// decodeUTF16 decodes BOM-prefixed UTF-16 LE/BE.
func decodeUTF16(data []byte) []byte {
	if len(data) < 2 {
		return nil
	}
	little := data[0] == 0xFF && data[1] == 0xFE
	data = data[2:]
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	u := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if little {
			u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u = append(u, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return []byte(string(utf16.Decode(u)))
}
