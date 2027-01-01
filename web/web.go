// Package web is the page: one file, the same on a phone and in the app.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// As it is in the source, or packed: check/build.sh and the Dockerfile do that, to keep the programs small.
//
//go:embed index.html
var embedded []byte

var index = unpack(embedded)

// unpack gives the page itself, also of one that is packed with gzip.
func unpack(b []byte) []byte {
	if !bytes.HasPrefix(b, []byte("\x1f\x8b")) {
		return b
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err == nil {
		b, err = io.ReadAll(z)
	}
	if err != nil {
		panic("the page in this program is broken: " + err.Error())
	}
	return b
}

//go:embed icon.svg
var iconSVG []byte

// For a phone, which cuts its own shape out of it.
//
//go:embed icon.png
var iconPNG []byte

//go:embed icon-192.png
var icon192 []byte

//go:embed icon-512.png
var icon512 []byte

// What Chrome on Android asks before it installs the page as an app: a name, a
// start_url, display, and icons of 192 and 512 pixels, all on https. It needs no
// service worker. The one that there is only shows notices.
const manifest = `{"id":"/","name":"Workmate","short_name":"Workmate","start_url":"/","scope":"/","display":"standalone","background_color":"#0b2227","theme_color":"#0b2227","icons":[{"src":"/icon-192.png","sizes":"192x192","type":"image/png"},{"src":"/icon-512.png","sizes":"512x512","type":"image/png"},{"src":"/icon.png","sizes":"512x512","type":"image/png","purpose":"maskable"},{"src":"/icon.svg","sizes":"any","type":"image/svg+xml"}]}`

// For notices while Workmate is closed. A browser gets it once somebody switches those on, and the
// window of the app never does.
//
//go:embed worker.js
var worker []byte

var inline = regexp.MustCompile(`(?s)<(script|style)>(.*?)</(?:script|style)>`)

const workerPath = "/worker.js"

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
	if !app {
		policy += "; worker-src 'self'"
	}
	files := map[string]file{
		"/":                     pack("text/html; charset=utf-8", html),
		"/icon.svg":             pack("image/svg+xml", iconSVG),
		"/icon.png":             pack("image/png", iconPNG),
		"/icon-192.png":         pack("image/png", icon192),
		"/icon-512.png":         pack("image/png", icon512),
		"/manifest.webmanifest": pack("application/manifest+json", []byte(manifest)),
	}
	if !app {
		files[workerPath] = pack("text/javascript; charset=utf-8", worker)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.kind)
		if h.Set("Content-Security-Policy", policy); r.URL.Path == workerPath {
			h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'") // so it can ask nothing, and only show the icon
		}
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
