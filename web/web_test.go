package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Chrome on Android installs the page only with all of this.
func TestThePageCanBeInstalled(t *testing.T) {
	h := Handler(false)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	var m struct {
		ID, Name, Scope, Display string
		StartURL                 string `json:"start_url"`
		Icons                    []struct{ Src, Sizes, Type, Purpose string }
	}
	if err := json.Unmarshal(get("/manifest.webmanifest").Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "/" || m.Name == "" || m.Scope != "/" || m.StartURL != "/" || m.Display != "standalone" {
		t.Errorf("the manifest says %+v", m)
	}
	has := map[string]bool{}
	for _, i := range m.Icons {
		w := get(i.Src)
		if w.Code != 200 || w.Header().Get("Content-Type") != i.Type {
			t.Errorf("%s: %d %s", i.Src, w.Code, w.Header().Get("Content-Type"))
		}
		if i.Type != "image/png" {
			continue
		}
		c, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(i.Src, err)
		}
		if size, _, _ := strings.Cut(i.Sizes, "x"); size != map[int]string{192: "192", 512: "512"}[c.Width] || c.Width != c.Height {
			t.Errorf("%s is %dx%d, and not %s", i.Src, c.Width, c.Height, i.Sizes)
		}
		has[i.Purpose+i.Sizes] = true
	}
	for _, want := range []string{"192x192", "512x512", "maskable512x512"} {
		if !has[want] {
			t.Errorf("no icon %q in %v", want, has)
		}
	}
}

// The worker stays in a browser while Workmate is closed. It shows notices and nothing else: it has
// no way to the server, keeps nothing, and is not asked for a page, so an update cannot get stuck
// behind it.
func TestTheWorkerOnlyShowsNotices(t *testing.T) {
	get := func(app bool, path string, head ...string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil)
		if len(head) > 0 {
			r.Header.Set("If-None-Match", head[0])
		}
		Handler(app).ServeHTTP(w, r)
		return w
	}
	w := get(false, "/worker.js")
	h := w.Header()
	if w.Code != 200 || h.Get("Content-Type") != "text/javascript; charset=utf-8" || h.Get("Cache-Control") != "no-cache" {
		t.Errorf("%d %v", w.Code, h)
	}
	if got := h.Get("Content-Security-Policy"); got != "default-src 'none'; img-src 'self'" {
		t.Errorf("it may do more: %s", got)
	}
	if get(false, "/worker.js", h.Get("ETag")).Code != 304 || get(false, "/worker.js", `"another"`).Code != 200 {
		t.Error("a browser does not see that there is another one")
	}
	if get(true, "/worker.js").Code != 404 || strings.Contains(get(true, "/").Header().Get("Content-Security-Policy"), "worker-src") {
		t.Error("the window of the app has one")
	}
	if !strings.Contains(get(false, "/").Header().Get("Content-Security-Policy"), "; worker-src 'self'") {
		t.Error("the page cannot start it")
	}
	source := w.Body.String()
	var on []string
	for _, m := range regexp.MustCompile(`addEventListener\('(\w+)'`).FindAllStringSubmatch(source, -1) {
		on = append(on, m[1])
	}
	if !slices.Equal(on, []string{"install", "push", "notificationclick"}) || strings.Count(source, "addEventListener") != 3 {
		t.Errorf("it listens to %q", on)
	}
	for _, no := range []string{"fetch", "caches", "Cache", "indexedDB", "importScripts", "import(", "XMLHttpRequest", "WebSocket", "EventSource", "postMessage", "claim", "eval", "Function", "onfetch", "json()", ".data."} {
		if strings.Contains(source, no) {
			t.Errorf("it has %q", no)
		}
	}
	// The only thing that opens is the page.
	if n := strings.Count(source, "openWindow("); n != 1 || !strings.Contains(source, "openWindow('/')") {
		t.Errorf("it opens something else, %d", n)
	}
}

// However the page is in the program, and whether a browser takes gzip or not, it gets the page of the
// source, and the same headers: what the page may load, and how long it is kept. All is worked out here
// from the source, because check/build.sh runs this once more with the page packed, as the app and the
// server have it.
func TestABrowserGetsTheSamePage(t *testing.T) {
	source, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(source)
	if want := fmt.Sprintf("%x", sum[:6]); Page != want {
		t.Errorf("the version that a page compares is %s, not %s", Page, want)
	}
	for _, app := range []bool{false, true} {
		mark, worker := `<html data-page="`+Page+`" `, "; worker-src 'self'"
		if app {
			mark, worker = "<html data-app "+strings.TrimPrefix(mark, "<html "), ""
		}
		page := bytes.Replace(source, []byte("<html "), []byte(mark), 1)
		runs := map[string]string{}
		for _, m := range regexp.MustCompile(`(?s)<(script|style)>(.*?)</`).FindAllSubmatch(page, -1) {
			sum := sha256.Sum256(m[2])
			runs[string(m[1])] += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
		whole := sha256.Sum256(page)
		want := map[string]string{
			"Content-Type":            "text/html; charset=utf-8",
			"Cache-Control":           "no-cache",
			"Vary":                    "Accept-Encoding",
			"Etag":                    fmt.Sprintf(`"%x"`, whole[:8]),
			"Content-Security-Policy": "default-src 'none'; connect-src 'self'; img-src 'self' blob:; frame-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; script-src" + runs["script"] + "; style-src" + runs["style"] + worker,
		}
		h := Handler(app)
		for _, takes := range []string{"", "identity", "br", "gzip", "gzip, deflate, br"} {
			packed := strings.Contains(takes, "gzip")
			ask := func(tag string) *httptest.ResponseRecorder {
				w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
				r.Header.Set("Accept-Encoding", takes)
				r.Header.Set("If-None-Match", tag)
				h.ServeHTTP(w, r)
				return w
			}
			w := ask("")
			body := io.Reader(w.Body)
			if packed {
				if body, err = gzip.NewReader(w.Body); err != nil {
					t.Fatalf("%q: %v", takes, err)
				}
			}
			if got, err := io.ReadAll(body); err != nil || w.Code != 200 || !bytes.Equal(got, page) {
				t.Errorf("app %v, %q: %d, %d bytes and not %d: %v", app, takes, w.Code, len(got), len(page), err)
			}
			if got := w.Header().Get("Content-Encoding"); (got == "gzip") != packed || !packed && got != "" {
				t.Errorf("app %v, %q: packed as %q", app, takes, got)
			}
			for name, x := range want {
				if got := w.Header().Get(name); got != x {
					t.Errorf("app %v, %q: %s is %q, not %q", app, takes, name, got, x)
				}
			}
			if w := ask(want["Etag"]); w.Code != 304 || w.Body.Len() != 0 {
				t.Errorf("app %v, %q: %d for a page that it has", app, takes, w.Code)
			}
		}
	}
}

// check/build.sh runs this once more with the page packed, as the app and the server have it.
func TestThePageIsWhole(t *testing.T) {
	source, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(index, source) {
		t.Errorf("the page has %d bytes, and its source %d", len(index), len(source))
	}
	if os.Getenv("WORKMATE_TEST_PAGE") == "packed" && len(embedded) >= len(source)/2 {
		t.Errorf("%d bytes are in the program, so the page is not packed", len(embedded))
	}
	var small bytes.Buffer
	z := gzip.NewWriter(&small)
	z.Write(source)
	z.Close()
	if !bytes.Equal(unpack(small.Bytes()), source) {
		t.Error("a packed page does not come out as it went in")
	}
	defer func() {
		if recover() == nil {
			t.Error("half a page is served")
		}
	}()
	unpack(small.Bytes()[:small.Len()/2])
}
