package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"image/png"
	"net/http/httptest"
	"os"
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

// check/build.sh runs this once more with the page packed, as the app has it.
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
