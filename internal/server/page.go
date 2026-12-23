package server

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// pagePolicy is the wall around a page that an agent made. The sandbox gives it
// an origin of its own, so it has nothing of Workmate: no storage, no requests
// in its name, no way to the page around it. The rest closes the network. A
// page can still send its own frame elsewhere; the policy of the page around it
// allows only this server there.
const pagePolicy = "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' blob: data:; style-src 'unsafe-inline' data:; " +
	"img-src data: blob:; font-src data:; media-src data: blob:; worker-src blob:; connect-src data: blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// pageHelp goes before the page. A sandbox has no storage, and many pages stop
// at the first use of it, so they get one that forgets. It also tells about
// Escape, which the page around it does not hear. WebRTC goes past the policy, so
// it is taken away here; that is a help and no wall.
const pageHelp = `<script>(()=>{delete window.RTCPeerConnection;delete window.webkitRTCPeerConnection;for(const k of['localStorage','sessionStorage']){const m=new Map;` +
	`Object.defineProperty(window,k,{configurable:true,value:{getItem:n=>m.get(String(n))??null,setItem(n,v){m.set(String(n),String(v))},removeItem(n){m.delete(String(n))},clear(){m.clear()},key:i=>[...m.keys()][i]??null,get length(){return m.size}}})}` +
	`addEventListener('keydown',e=>{if(e.key==='Escape')parent.postMessage('workmate:escape','*')});document.currentScript.remove()})()</script>`

var docType = regexp.MustCompile(`(?is)^(?:\xef\xbb\xbf)?(?:\s|<!--.*?-->)*<!doctype[^>]*>`)

func isPage(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".html" || ext == ".htm"
}

// showPage gives a shared page to a frame in the page of Workmate.
func (s *Server) showPage(w http.ResponseWriter, r *http.Request, _ caller) {
	x, ok := s.files.get(r.PathValue("id"))
	if !ok || !isPage(x.Name) {
		http.Error(w, "this page is gone", http.StatusNotFound)
		return
	}
	// On its own it would not have the page of Workmate around it. Not every
	// browser says where a page goes, so this is a help and no wall.
	if to := r.Header.Get("Sec-Fetch-Dest"); to != "" && to != "iframe" {
		http.Error(w, "open this page in Workmate", http.StatusForbidden)
		return
	}
	s.sendPage(w, x)
}

func (s *Server) sendPage(w http.ResponseWriter, x wire.File) {
	f, err := os.Open(filepath.Join(s.files.dir, x.ID))
	if err != nil {
		http.Error(w, "this page is gone", http.StatusNotFound)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Del("X-Frame-Options") // the policy says who may show it
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", pagePolicy)
	h.Set("Cache-Control", "no-store")
	h.Set("X-DNS-Prefetch-Control", "off")
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(fileTime))
	// The help goes behind the doctype: before it, a browser would show the
	// page as one from the last century.
	start := make([]byte, 4<<10)
	n, _ := io.ReadFull(f, start)
	start = start[:n]
	at := len(docType.Find(start))
	io.Copy(w, io.MultiReader(bytes.NewReader(start[:at]), strings.NewReader(pageHelp), bytes.NewReader(start[at:]), f))
}
