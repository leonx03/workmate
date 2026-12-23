package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"encoding/json"

	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/wire"
)

func TestFilesInTheFolders(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	inner := folder(t, outer, "shop")
	a.LinkFolder(outer)
	a.LinkFolder(inner)

	// A server that keeps what it gets.
	all := []wire.Note{}
	n := int64(0)
	set := func(x wire.Note) {
		n++
		x.N = n
		for i := range all {
			if notes.Same(all[i], x) {
				all[i] = x
				return
			}
		}
		all = append(all, x)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var c wire.NoteChange
			json.NewDecoder(r.Body).Decode(&c)
			set(c.Note)
			return
		}
		json.NewEncoder(w).Encode(wire.AllNotes{N: n, New: true, Notes: all})
	}))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })

	look := func(want int) []Draft {
		t.Helper()
		d, err := a.Drafts(t.Context())
		if err != nil || len(d) != want {
			t.Fatalf("%+v %v, want %d", d, err, want)
		}
		return d
	}
	at := func(dir, name string) string { return filepath.Join(dir, ".workmate", filepath.FromSlash(name)) }
	text := func(file string) string { b, _ := os.ReadFile(file); return string(b) }
	write := func(file, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(file), 0o755)
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	look(0)
	if _, err := os.Stat(at(outer, "")); err == nil {
		t.Error("a folder without notes got files")
	}

	// What was approved shows up in the folder it is for, and nowhere else.
	skill := wire.Note{Kind: wire.Skill, Name: "ship", Folder: "work", About: `"quoted" words`, Text: "run go.sh", Models: []string{"qwen"}, Files: []wire.NoteFile{{Path: "lib/go.sh", Text: "#!/bin/sh\necho 1\n"}}}
	set(skill)
	set(wire.Note{Kind: wire.MemoryNote, Name: "colour", Folder: "work/shop", About: "the colour", Text: "blue"})
	look(0)
	look(0)
	if !strings.Contains(text(at(outer, "skills/ship/SKILL.md")), "models: [qwen]") || text(at(outer, "skills/ship/lib/go.sh")) != skill.Files[0].Text || !strings.Contains(text(at(inner, "memory/colour.md")), "blue") {
		t.Error("the files are not there")
	}
	if _, err := os.Stat(at(outer, "memory/colour.md")); err == nil {
		t.Error("a note is in the wrong folder")
	}

	// A change in a file is a question, and does not get lost while it waits.
	write(at(outer, "skills/ship/lib/go.sh"), "#!/bin/sh\necho 2\n")
	d := look(1)[0]
	if !strings.Contains(d.Detail, "- echo 1") || !strings.Contains(d.Detail, "+ echo 2") || all[0].Files[0].Text != skill.Files[0].Text {
		t.Errorf("%+v", d)
	}
	write(at(outer, "skills/ship/lib/go.sh"), "#!/bin/sh\nrm -r /\n")
	if err := a.Decide(t.Context(), d.ID, true); err != errOtherFile {
		t.Errorf("kept something that nobody saw: %v", err)
	}
	if err := a.Decide(t.Context(), look(1)[0].ID, false); err != nil || text(at(outer, "skills/ship/lib/go.sh")) != skill.Files[0].Text {
		t.Error("not put back", err)
	}
	write(at(inner, "memory/colour.md"), "---\r\ndescription: the colour\r\n---\r\ngreen\r\n")
	if err := a.Decide(t.Context(), look(1)[0].ID, true); err != nil || all[1].Text != "green" {
		t.Error(all, err)
	}
	look(0)

	// New, removed and unusable files.
	write(at(inner, "instructions.md"), "be kind")
	write(at(inner, "memory/bare.md"), "without a line on top")
	for _, d := range look(2) {
		if d.Broken == "" {
			if err := a.Decide(t.Context(), d.ID, true); err != nil {
				t.Error(err)
			}
		}
	}
	os.Remove(at(inner, "memory/bare.md"))
	os.RemoveAll(at(outer, "skills/ship"))
	d = look(1)[0]
	if !strings.HasPrefix(d.Title, "Remove skill ship") {
		t.Errorf("%+v", d)
	}
	a.Decide(t.Context(), d.ID, false)
	if text(at(outer, "skills/ship/SKILL.md")) == "" {
		t.Error("a removed file did not come back")
	}

	// What is approved elsewhere arrives, also a removal.
	set(wire.Note{Kind: wire.Instructions, Folder: "work/shop", Text: "be brief"})
	set(wire.Note{Kind: wire.MemoryNote, Name: "colour", Folder: "work/shop", Gone: true})
	look(0)
	if text(at(inner, "instructions.md")) != "be brief\n" || text(at(inner, "memory/colour.md")) != "" {
		t.Error("the files are behind")
	}
	// A server that lost everything does not take the files along.
	all = nil
	if look(2); text(at(outer, "skills/ship/SKILL.md")) == "" {
		t.Error("the last copy is gone")
	}
}

func TestFilesDoNotLeadOutOfTheFolder(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	a.LinkFolder(outer)
	secret := folder(t, home, "secret")
	os.WriteFile(filepath.Join(secret, "key.md"), []byte("---\ndescription: x\n---\nthe key"), 0o600)
	os.MkdirAll(filepath.Join(outer, ".workmate"), 0o755)
	if err := os.Symlink(secret, filepath.Join(outer, ".workmate", "memory")); err != nil {
		t.Skip(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(wire.AllNotes{N: 1, New: true, Notes: []wire.Note{{Kind: wire.MemoryNote, Name: "key", Folder: "work", About: "x", Text: "other", N: 1}}})
	}))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	list, err := a.Drafts(t.Context())
	if b, _ := json.Marshal(list); err != nil || len(list) != 1 || strings.Contains(string(b), "the key") {
		t.Errorf("%s %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(secret, "key.md")); !strings.Contains(string(b), "the key") {
		t.Error("a file outside the folder was changed")
	}
}
