// Package files holds what the server and the app agree on about files that a
// person adds to a message. Neither believes what the other side says of them.
package files

import (
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxSize  = 10 << 20 // of one file
	MaxCount = 10       // in one message
	maxName  = 100      // bytes
)

var goodID = regexp.MustCompile(`^[a-z0-9]{10,40}$`)

// GoodID reports whether something can be the name of a session or a file, and
// so of a folder.
func GoodID(id string) bool { return goodID.MatchString(id) }

// Names that Windows keeps for devices, whatever comes behind the dot.
var device = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³])\s*(\.|$)`)

// CleanName makes a name that is one plain file on every system, and that hides
// nothing from whoever reads it.
func CleanName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`/<>:"|?*`+"`", r):
			return '_'
		case !unicode.IsPrint(r): // also what reorders text, and spaces of other kinds
			return -1
		}
		return r
	}, name)
	trim := func(s string) string { return strings.TrimRight(strings.TrimLeft(s, " "), " .") }
	name = trim(name)
	if len(name) > maxName {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		base := name[:maxName-len(ext)]
		for !utf8.ValidString(base) {
			base = base[:len(base)-1]
		}
		name = trim(trim(base) + ext)
	}
	if name == "" || name == "_" {
		return "file"
	}
	if device.MatchString(name) {
		name = "_" + name
	}
	return name
}

// ImageType tells by the first bytes whether a file is an image that the models
// know, and of which type. An SVG is not: that is a page with scripts.
func ImageType(head []byte) string {
	if t := http.DetectContentType(head); slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, t) {
		return t
	}
	return ""
}
