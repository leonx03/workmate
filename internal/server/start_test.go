package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A person chooses what new sessions in a folder begin with, and an agent
// cannot. The choice gives no rights.
func TestStart(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	set := func(want int, who, key, folder string, start any) {
		t.Helper()
		if got := n.do(who, key, "POST", "/api/starts", map[string]any{"folder": folder, "start": start}); got != want {
			t.Errorf("%s, %s, %v: %d, want %d", who, folder, start, got, want)
		}
	}
	_, cut := n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a", Kind: wire.Claude, Name: "one"}}, Folders: []string{"/work"}, Addrs: []string{"addr-of-browser-on-pc"},
		Rights: []wire.Folder{{Path: "/work", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}}}})
	defer cut()

	full := wire.Start{Place: wire.Direct, Role: wire.Lead, Kind: wire.Claude, Model: "opus", Effort: "high", Seat: &wire.Seat{Kind: wire.Claude, Name: "one"}}
	set(204, "phone", "", "work", full)
	set(204, "pc", "key", "work/shop", wire.Start{}) // as usual, whatever is around it
	set(403, "browser-on-pc", "", "work", wire.Start{Place: wire.Sandbox})
	for _, bad := range []wire.Start{{Place: "moon"}, {Role: "boss"}, {Kind: "x", Model: "m"}, {Model: "m"}, {Kind: wire.Own}, {Account: "one"},
		{Seat: &wire.Seat{Name: "one"}}, {Seat: &wire.Seat{Kind: wire.Claude}}, {Seat: &wire.Seat{Kind: wire.Own, Name: "one"}}} {
		set(400, "phone", "", "work", bad)
	}

	// It is still there after a restart.
	again, err := openStarts(filepath.Join(n.srv.opt.Dir, "starts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if all := again.list(); len(all) != 2 || !reflect.DeepEqual(all["work"], full) || all["work/shop"] != (wire.Start{}) {
		t.Errorf("%+v", all)
	}
	// Nobody may work directly in this folder, and this account not at all.
	for _, place := range []string{wire.Direct, wire.Sandbox} {
		if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/work", "account": "a", "model": "opus", "place": place, "text": "x"}); got != 400 {
			t.Errorf("a session, %s: %d", place, got)
		}
	}
	set(204, "phone", "", "work", nil)
	if all := n.srv.starts.list(); len(all) != 1 {
		t.Errorf("%+v", all)
	}
}

// Before the account went by itself, it stood with the model. Such a choice
// stays, and a model without an account follows the computer.
func TestAStartFromBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "starts.json")
	if err := os.WriteFile(path, []byte(`{"work":{"kind":"claude","account":"one","model":"opus"},"work/shop":{"kind":"claude","model":"opus"},"home":{"kind":"own","account":"attic","model":"qwen"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := openStarts(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]wire.Start{
		"work":      {Kind: wire.Claude, Model: "opus", Seat: &wire.Seat{Kind: wire.Claude, Name: "one"}},
		"work/shop": {Kind: wire.Claude, Model: "opus"},
		"home":      {Kind: wire.Own, Account: "attic", Model: "qwen"},
	}
	if got := s.list(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	// A page from before still sends it like that, also beside the account that it
	// got from here and does not know.
	n, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	for _, seat := range []*wire.Seat{nil, {Kind: wire.Claude, Name: "two"}} {
		body, _ := json.Marshal(map[string]any{"folder": "work", "start": wire.Start{Kind: wire.Claude, Account: "one", Model: "opus", Seat: seat}})
		w := httptest.NewRecorder()
		n.setStart(w, httptest.NewRequest("POST", "/api/starts", bytes.NewReader(body)), caller{mayApprove: true})
		if got := n.starts.list()["work"]; w.Code != 204 || !reflect.DeepEqual(got, want["work"]) {
			t.Errorf("%d %+v", w.Code, got)
		}
	}
}

// Only the app of a computer sets the account for new sessions on it. It begins
// as Automatic, and goes when the computer goes.
func TestTheSeatOfAComputer(t *testing.T) {
	n := newNet(t)
	pc, other := n.join("pc", "key"), n.join("other", "key2")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	_, cut := n.connect("pc", "key", wire.Hello{Folders: []string{"/work"}, Addrs: []string{"addr-of-browser-on-pc"}})
	defer cut()
	seat := func(id string) wire.Seat {
		for _, c := range n.srv.state().Computers {
			if c.ID == id {
				return c.Seat
			}
		}
		t.Fatal("no such computer")
		return wire.Seat{}
	}
	if got := seat(pc); got != (wire.Seat{}) {
		t.Errorf("a new computer: %+v", got)
	}
	one := wire.Seat{Kind: wire.Claude, Name: "one"}
	for _, x := range []struct {
		want     int
		who, key string
		to       wire.Seat
	}{
		{204, "pc", "key", one},
		{403, "phone", "", wire.Seat{}},
		{403, "browser-on-pc", "", wire.Seat{}},
		{204, "other", "key2", wire.Seat{Kind: wire.OpenAI, Name: "two"}}, // its own, and no other
		{400, "pc", "key", wire.Seat{Name: "one"}},
		{400, "pc", "key", wire.Seat{Kind: wire.Claude}},
		{400, "pc", "key", wire.Seat{Kind: wire.Own, Name: "attic"}},
	} {
		if got := n.do(x.who, x.key, "POST", "/api/app/seat", x.to); got != x.want {
			t.Errorf("%s, %+v: %d, want %d", x.who, x.to, got, x.want)
		}
	}
	if got := seat(pc); got != one {
		t.Errorf("%+v", got)
	}
	again, err := openDevices(filepath.Join(n.srv.opt.Dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.seat(pc); got != one {
		t.Errorf("after a restart: %+v", got)
	}
	if got := n.do("phone", "", "DELETE", "/api/devices/"+other, nil); got != 204 {
		t.Fatal(got)
	}
	if got := n.srv.devices.seat(other); got != (wire.Seat{}) {
		t.Errorf("of a computer that is gone: %+v", got)
	}
}

// A choice from before the role was called lead still counts.
func TestAStartWithTheStoredWord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "starts.json")
	if err := os.WriteFile(path, []byte(`{"work":{"role":"manager"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := openStarts(path)
	if err != nil || s.list()["work"].Role != wire.Lead {
		t.Errorf("%+v %v", s, err)
	}
}

func TestStartsGoAlong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "starts.json")
	s, err := openStarts(path)
	if err != nil {
		t.Fatal(err)
	}
	direct, box := wire.Start{Place: wire.Direct, Seat: &wire.Seat{Kind: wire.Claude, Name: "one"}}, wire.Start{Place: wire.Sandbox}
	for name, x := range map[string]wire.Start{"work": box, "work/shop": direct, "work/shop/deep": box, "work/shopping": box, "work/store/deep": direct} {
		if err := s.set(name, &x); err != nil {
			t.Fatal(err)
		}
	}
	if in := s.clash("work/shop", "work/store", nil); len(in) != 1 || in[0].Folder != "work/store/deep" {
		t.Errorf("%+v", in)
	}
	same := box
	if err := s.set("work/store/deep", &same); err != nil {
		t.Fatal(err)
	}
	if in := s.clash("work/shop", "work/store", nil); len(in) > 0 {
		t.Errorf("%+v", in)
	}
	look := func(when string, want map[string]wire.Start) {
		t.Helper()
		again, err := openStarts(path)
		if err != nil || !reflect.DeepEqual(s.list(), want) || !reflect.DeepEqual(again.list(), want) {
			t.Errorf("%s: %+v, on disk %+v %v", when, s.list(), again.list(), err)
		}
	}
	for _, when := range []string{"once", "twice the same"} {
		if err := s.move("work/shop", "work/store", nil); err != nil {
			t.Fatal(err)
		}
		look(when, map[string]wire.Start{"work": box, "work/store": direct, "work/store/deep": box, "work/shopping": box})
	}
	if err := s.move("work/store", "work/shop", nil); err != nil {
		t.Fatal(err)
	}
	look("back", map[string]wire.Start{"work": box, "work/shop": direct, "work/shop/deep": box, "work/shopping": box})
}
