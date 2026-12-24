// Package web is the page: one file, the same on a phone and in the app.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
)

//go:embed index.html
var index []byte

//go:embed icon.svg
var iconSVG []byte

//go:embed icon.png
var iconPNG []byte

const manifest = `{"name":"Workmate","short_name":"Workmate","start_url":"/","display":"standalone","background_color":"#0b2227","theme_color":"#0b2227","icons":[{"src":"/icon.png","sizes":"512x512","type":"image/png","purpose":"any maskable"},{"src":"/icon.svg","sizes":"any","type":"image/svg+xml"}]}`

var inline = regexp.MustCompile(`(?s)<(script|style)>(.*?)</(?:script|style)>`)

type file struct {
	kind  string
	plain []byte
	small []byte
	tag   string
}

func pack(kind string, b []byte) file {
	var buf bytes.Buffer
	z, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	z.Write(b)
	z.Close()
	sum := sha256.Sum256(b)
	return file{kind, b, buf.Bytes(), `"` + hex.EncodeToString(sum[:8]) + `"`}
}

// Page tells one version of the page from another. It is made of what is in it,
// so a new server with the same page changes nothing for who has it open.
var Page = func() string { sum := sha256.Sum256(index); return hex.EncodeToString(sum[:6]) }()

// Handler serves the page. With app set, the page also shows the settings of
// the computer it runs on.
func Handler(app bool) http.Handler {
	html := bytes.Replace(index, []byte("<html "), []byte(`<html data-page="`+Page+`" `), 1)
	if app {
		html = bytes.Replace(html, []byte("<html "), []byte("<html data-app "), 1)
	}
	// Only the script and style of the page itself may run. A blob is an image
	// that a person just added, before it is sent.
	hashes := map[string]string{}
	for _, m := range inline.FindAllSubmatch(html, -1) {
		sum := sha256.Sum256(m[2])
		hashes[string(m[1])] += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	policy := "default-src 'none'; connect-src 'self'; img-src 'self' blob:; frame-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; script-src" + hashes["script"] + "; style-src" + hashes["style"]
	files := map[string]file{
		"/":                     pack("text/html; charset=utf-8", html),
		"/icon.svg":             pack("image/svg+xml", iconSVG),
		"/icon.png":             pack("image/png", iconPNG),
		"/manifest.webmanifest": pack("application/manifest+json", []byte(manifest)),
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.kind)
		h.Set("Content-Security-Policy", policy)
		h.Set("Cache-Control", "no-cache")
		h.Set("ETag", f.tag)
		h.Set("Vary", "Accept-Encoding")
		if r.Header.Get("If-None-Match") == f.tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			w.Write(f.small)
			return
		}
		w.Write(f.plain)
	})
}
