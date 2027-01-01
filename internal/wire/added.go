package wire

import (
	"net/http"
	"slices"
)

// What goes with one message where that has a limit: for a browser that can be used by an
// agent, a page from before files came in parts, and an app without Hello.AnyFiles. A person
// on a phone or in the window has none.
const (
	MaxAdded  = 10 << 20 // bytes in one file
	MostAdded = 10       // files
)

// The images that an agent gets in the message itself, if it cannot open them by their
// path. A larger one, or one more than fits together, only goes as a file. The page says so.
const (
	MaxSeen  = 20 << 20 // bytes in one image; TestAgents gives Codex one of 17 MB
	MostSeen = 40 << 20 // bytes together; the holder of agents takes a message of 64 MB
)

// Part says how much of a file the server has. Once Done it can go with a message.
type Part struct {
	ID   string `json:"id"`
	Got  int64  `json:"got"`
	Done bool   `json:"done,omitempty"`
}

// ImageType tells by the first bytes whether a file is an image that the models
// know, and of which type. An SVG is not: that is a page with scripts.
func ImageType(head []byte) string {
	if t := http.DetectContentType(head); slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, t) {
		return t
	}
	return ""
}
