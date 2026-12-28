package transfer

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/opwerm/mcp/tool"
)

// maxName is the longest file name most file systems take, in bytes.
const maxName = 255

// safeName makes a stranger's file name usable as one: no path, no control or
// invisible characters, not hidden, not too long. Letters of any script stay.
func safeName(s string) string {
	// Both separators: the name may come from any system.
	s = path.Base("/" + strings.ReplaceAll(s, `\`, "/"))
	s = tool.Line(strings.ReplaceAll(s, "/", ""))
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	// Dots and spaces in any order: " . .x" must not stay hidden.
	s = strings.TrimLeftFunc(s, func(r rune) bool { return r == '.' || unicode.IsSpace(r) })
	if len(s) > maxName {
		ext := path.Ext(s)
		if len(ext) > 16 {
			ext = ""
		}
		n := maxName - len(ext)
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + ext
	}
	if s == "" {
		return "download"
	}
	return s
}

// disposition is the Content-Disposition header for name: an ASCII name for
// old clients and the real one after RFC 6266 and RFC 5987.
func disposition(name string) string {
	name = safeName(name)
	var ascii, ext strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			ascii.WriteByte('_')
		} else {
			ascii.WriteRune(r)
		}
	}
	const hexDigits = "0123456789ABCDEF"
	for _, b := range []byte(name) {
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			strings.IndexByte("!#$&+-.^_`|~", b) >= 0:
			ext.WriteByte(b)
		default:
			ext.Write([]byte{'%', hexDigits[b>>4], hexDigits[b&15]})
		}
	}
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + ext.String()
}
