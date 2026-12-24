package wire

import (
	"net/http"
	"slices"
)

// What a person can add to one message.
const (
	MaxAdded  = 10 << 20 // bytes in one file
	MostAdded = 10       // files
)

// ImageType tells by the first bytes whether a file is an image that the models
// know, and of which type. An SVG is not: that is a page with scripts.
func ImageType(head []byte) string {
	if t := http.DetectContentType(head); slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, t) {
		return t
	}
	return ""
}
