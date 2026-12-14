package providers

import (
	"bytes"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

var charsetDecl = regexp.MustCompile(`(?i)charset\s*=\s*["']?([a-z0-9_\-]+)`)

func decodeHTML(body []byte, contentType string) string {
	if rest, ok := bytes.CutPrefix(body, []byte("\xef\xbb\xbf")); ok {
		return string(rest)
	}
	if bytes.HasPrefix(body, []byte("\xff\xfe")) || bytes.HasPrefix(body, []byte("\xfe\xff")) {
		return decodeWith(unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder(), body)
	}
	_, params, _ := mime.ParseMediaType(contentType)
	if decoded, ok := decodeDeclared(body, params["charset"]); ok {
		return decoded
	}
	if match := charsetDecl.FindSubmatch(body[:min(len(body), 4096)]); match != nil {
		if decoded, ok := decodeDeclared(body, string(match[1])); ok {
			return decoded
		}
	}
	if utf8.Valid(body) {
		return string(body)
	}
	return decodeWith(japanese.EUCJP.NewDecoder(), body)
}

func decodeDeclared(body []byte, charset string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "utf-8", "utf8":
		return string(body), true
	case "euc-jp", "euc_jp", "eucjp", "x-euc-jp":
		return decodeWith(japanese.EUCJP.NewDecoder(), body), true
	case "shift_jis", "shift-jis", "sjis", "x-sjis", "windows-31j", "cp932":
		return decodeWith(japanese.ShiftJIS.NewDecoder(), body), true
	}
	return "", false
}

func decodeWith(t transform.Transformer, body []byte) string {
	if decoded, _, err := transform.Bytes(t, body); err == nil {
		return string(decoded)
	}
	return string(body)
}
