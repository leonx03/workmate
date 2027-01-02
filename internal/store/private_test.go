package store

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// aboutOne has a word of its own in each field, and so do the steps of someSteps.
var aboutOne = PrivateAbout{Title: "zebratitle", Computer: "zebracomputer", Account: "zebraaccount", Model: "zebramodel",
	Files: []string{"zebrafile.txt"}, Choices: []laid.Question{{Name: "zebraname", Choices: []string{"zebrachoice", "zebraother"}}}}

func someSteps(from, n int) (evs []wire.Event) {
	for i := range n {
		evs = append(evs, wire.Event{Kind: wire.Text, Text: fmt.Sprintf("zebratext %d", from+i), Detail: "zebradetail", Src: "zebrasrc", N: int64(from + i)})
	}
	return evs
}

func openPrivate(t *testing.T, dir string) *Private {
	t.Helper()
	p, err := OpenPrivate(dir, filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !p.closed {
			p.Close()
		}
	})
	return p
}

// onePrivate is a closed folder with one thread that has four parts and five steps.
func onePrivate(t *testing.T) (dir string, id PrivateID) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id = addPrivate(t, p)
	p.Close()
	return dir, id
}

func addPrivate(t *testing.T, p *Private) PrivateID {
	t.Helper()
	x, _, err := p.Create(aboutOne, someSteps(1, 2)...)
	if err != nil {
		t.Fatal(err)
	}
	for _, do := range []func() error{
		func() error { _, err := p.Append(x.ID, someSteps(3, 1)...); return err },
		func() error { return p.Change(x.ID, func(a *PrivateAbout) { a.Model = "zebrasecond" }) },
		func() error { _, err := p.Append(x.ID, someSteps(4, 2)...); return err },
	} {
		if err := do(); err != nil {
			t.Fatal(err)
		}
	}
	return x.ID
}

// onDisk gives all files of a folder by their name in it, but not the lock.
func onDisk(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "lock" {
			return err
		}
		b, err := os.ReadFile(path)
		name, _ := filepath.Rel(dir, path)
		files[filepath.ToSlash(name)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// putDown makes a folder with these files.
func putDown(t *testing.T, files map[string]string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func textsOf(t *testing.T, p *Private, id PrivateID) (texts []string) {
	t.Helper()
	evs, err := p.Events(id, 0, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Errorf("step %d has number %d", i+1, ev.Seq)
		}
		texts = append(texts, ev.Text)
	}
	return texts
}

func wantTexts(n int) (texts []string) {
	for _, ev := range someSteps(1, n) {
		texts = append(texts, ev.Text)
	}
	return texts
}

// quietError fails if an error tells something of a thread, or where it is.
func quietError(t *testing.T, err error) {
	t.Helper()
	if s := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(s, "zebra") || strings.ContainsAny(s, `/\`) {
		t.Errorf("an error tells too much: %s", s)
	}
}

func TestPrivateTextIsNowhereInTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id := addPrivate(t, p)
	key := string(p.all[id].key)
	if len(key) != chacha20poly1305.KeySize {
		t.Fatal("no key to look for")
	}
	files := onDisk(t, dir)
	if len(files) < 3 {
		t.Fatalf("only %d files", len(files))
	}
	for name, text := range files {
		for _, word := range []string{"zebra", key} {
			for _, form := range []string{word, hex.EncodeToString([]byte(word)), base64.StdEncoding.EncodeToString([]byte(word))[:4*(len(word)/3)]} {
				if strings.Contains(name+"\n"+strings.ToLower(text), strings.ToLower(form)) {
					t.Errorf("%s has it", name)
				}
			}
		}
	}
	x, err := p.Thread(id)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := p.Events(id, 0, 0, 10)
	if err != nil || len(evs) != 5 {
		t.Fatalf("%d steps, %v", len(evs), err)
	}
	list, refused := p.List()
	for _, v := range []any{x, &x, x.PrivateAbout, evs, evs[0], &evs[0], list, refused} {
		if s := fmt.Sprintf("%v %+v %#v %s %q %x %d", v, v, v, v, v, v, v); strings.Contains(s, "zebra") || strings.Contains(s, hex.EncodeToString([]byte("zebra"))) {
			t.Errorf("%T goes into a log: %s", v, s)
		}
	}
}

// The choice that was made cannot be told from the size of a file.
func TestPrivateSizesSayLittle(t *testing.T) {
	p := openPrivate(t, t.TempDir())
	sizes := map[int64]bool{}
	for _, word := range []string{"no", "yes", "invoice", "a much longer choice of forty characters"} {
		x, _, err := p.Create(PrivateAbout{Title: word}, wire.Event{Kind: wire.Text, Text: word, At: 1})
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p.textFile(x.ID))
		if err != nil {
			t.Fatal(err)
		}
		sizes[st.Size()] = true
	}
	if len(sizes) != 1 {
		t.Errorf("sizes tell them apart: %v", sizes)
	}
}

func TestPrivateComesBackAsItWas(t *testing.T) {
	dir, id := onePrivate(t)
	p := openPrivate(t, dir)
	list, refused := p.List()
	if len(list) != 1 || len(refused) != 0 {
		t.Fatalf("%d threads, refused %v", len(list), refused)
	}
	want := aboutOne.clone()
	want.Model = "zebrasecond"
	if x := list[0]; !reflect.DeepEqual(x.PrivateAbout, want) || x.ID != id || x.Last != 5 || x.Began == 0 || x.Updated < x.Began {
		t.Errorf("it came back otherwise: last %d, began %d, updated %d", x.Last, x.Began, x.Updated)
	}
	if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(5)) {
		t.Errorf("%q", got)
	}

	// The app sends again what it did not hear of.
	if evs, err := p.Append(id, someSteps(4, 3)...); err != nil || len(evs) != 1 || evs[0].Seq != 6 {
		t.Errorf("%d new steps, %v", len(evs), err)
	}
	if evs, err := p.Append(id, someSteps(1, 6)...); err != nil || len(evs) != 0 {
		t.Errorf("%d new steps, %v", len(evs), err)
	}
	if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(6)) {
		t.Errorf("%q", got)
	}

	// What was given out is a copy.
	list[0].Files[0], list[0].Choices[0].Choices[0] = "x", "x"
	if x, _ := p.Thread(id); !reflect.DeepEqual(x.PrivateAbout, want) {
		t.Error("somebody else changed it")
	}
	if got, ok := ReadPrivateID(id.String()); !ok || got != id {
		t.Error("its ID does not come back")
	}
	for _, bad := range []string{"", "user", "../" + id.String(), strings.ToUpper(id.String()), id.String() + nowExt} {
		if _, ok := ReadPrivateID(bad); ok {
			t.Errorf("%q is an ID", bad)
		}
	}
	if _, err := p.Thread(PrivateID{NewID()}); !errors.Is(err, ErrUnknown) {
		t.Errorf("one that is not there: %v", err)
	}
	p.Close()
	if _, err := p.Append(id, someSteps(9, 1)...); !errors.Is(err, os.ErrClosed) {
		t.Errorf("after closing: %v", err)
	}
	if _, _, err := p.Create(aboutOne); !errors.Is(err, os.ErrClosed) {
		t.Errorf("after closing: %v", err)
	}
}

// Pages come in the same way as those of an ordinary session.
func TestPrivatePages(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	p := openPrivate(t, filepath.Join(dir, "private"))
	x, _, err := p.Create(aboutOne)
	if err != nil {
		t.Fatal(err)
	}
	plain := NewID()
	s.all[plain] = fresh(filepath.Join(dir, "sessions", plain+".jsonl"), plain)
	for _, n := range []int{1, 3, 2, 5, 1} {
		from := int(s.all[plain].sum.Last) + 1
		if _, err := s.Append(plain, someSteps(from, n)...); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Append(x.ID, someSteps(from, n)...); err != nil {
			t.Fatal(err)
		}
	}
	for after := int64(0); after < 14; after++ {
		for before := int64(0); before < 14; before++ {
			for _, limit := range []int{1, 2, 4, 100} {
				want, err1 := s.Events(plain, after, before, limit)
				got, err2 := p.Events(x.ID, after, before, limit)
				same := err1 == nil && err2 == nil && slices.EqualFunc(want, got, func(a wire.Event, b PrivateEvent) bool { return a.Seq == b.Seq && a.Text == b.Text })
				if !same {
					t.Fatalf("after %d before %d limit %d: %d and %d, %v %v", after, before, limit, len(want), len(got), err1, err2)
				}
			}
		}
	}
}

func TestOrdinarySessionsKnowNoPrivateOnes(t *testing.T) {
	data := t.TempDir()
	p := openPrivate(t, filepath.Join(data, "private"))
	id := addPrivate(t, p)
	for _, dir := range []string{"sessions", "private", "private/threads", "private/keys"} {
		s, err := Open(filepath.Join(data, filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}
		if len(s.List()) != 0 || len(s.Settled()) != 0 || len(s.Used()) != 0 || len(s.Deleted("zebracomputer")) != 0 {
			t.Errorf("%s: an ordinary list has something", dir)
		}
		for what, err := range map[string]error{
			"Events":  second(s.Events(id.String(), 0, 0, 10)),
			"Session": second(s.Session(id.String())),
			"Append":  second(s.Append(id.String(), someSteps(1, 1)...)),
			"Walk":    s.Walk(id.String(), func(wire.Event) { t.Error("a walk goes through it") }),
			"Delete":  s.Delete(id.String()),
		} {
			if !errors.Is(err, ErrUnknown) {
				t.Errorf("%s of %s: %v", what, dir, err)
			}
		}
		if s.History(id.String(), 0, 1<<20) != "" {
			t.Errorf("%s: it has a history", dir)
		}
		os.Remove(filepath.Join(data, filepath.FromSlash(dir), "reports.json")) // of the ordinary store
	}
	p.Close()
	p = openPrivate(t, filepath.Join(data, "private"))
	if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(5)) {
		t.Errorf("the ordinary store changed it: %q", got)
	}
}

func second[T any](_ T, err error) error { return err }

// The compiler refuses a private thread for each function of ordinary sessions.
func TestTheCompilerKeepsPrivateApart(t *testing.T) {
	kinds := []reflect.Type{reflect.TypeFor[PrivateID](), reflect.TypeFor[PrivateEvent](), reflect.TypeFor[[]PrivateEvent](), reflect.TypeFor[PrivateThread](), reflect.TypeFor[PrivateAbout](), reflect.TypeFor[*Private]()}
	store := reflect.TypeFor[*Store]()
	if store.NumMethod() < 40 {
		t.Fatalf("only %d methods", store.NumMethod())
	}
	for i := range store.NumMethod() {
		m := store.Method(i)
		for j := 1; j < m.Type.NumIn(); j++ {
			for _, k := range kinds {
				if in := m.Type.In(j); k.AssignableTo(in) || k.ConvertibleTo(in) || in.Kind() == reflect.Slice && k.AssignableTo(in.Elem()) {
					t.Errorf("%s takes a %v", m.Name, k)
				}
			}
		}
	}

	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("there is no compiler here")
	}
	build := func(lines ...string) string {
		dir := t.TempDir()
		text := "package store\n\nimport \"github.com/leonx03/workmate/internal/wire\"\n\nvar _ wire.Event\n\nfunc _(s *Store, p *Private, id PrivateID, evs []PrivateEvent, x PrivateThread) {\n" + strings.Join(lines, "\n") + "\n}\n"
		here, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		file, over := filepath.Join(dir, "x.go"), filepath.Join(dir, "over.json")
		b, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(here, "zz_refused.go"): file}})
		if err := errors.Join(os.WriteFile(file, []byte(text), 0o600), os.WriteFile(over, b, 0o600)); err != nil {
			t.Fatal(err)
		}
		c := exec.Command("go", "build", "-overlay", over, "-gcflags=-e", ".")
		out, _ := c.CombinedOutput()
		return string(out)
	}
	if out := build("p.Append(id)", "s.Append(id.String(), evs[0].Event)"); out != "" {
		t.Fatalf("what may be is refused: %s", out)
	}
	wrong := []string{
		"s.Events(id, 0, 0, 1)", "s.Append(id)", "s.Session(id)", "s.Walk(id, nil)", "s.Delete(id)", "s.History(id, 0, 1)", "s.Pending(id)",
		`s.Append("x", evs...)`, `s.Append("x", evs[0])`, "s.Session(string(id))", "_ = wire.Session{ID: id}", "_ = []wire.Session{x}", "_ = wire.Session(x)", "s = p", `p.Append("x")`,
	}
	out := build(wrong...)
	for i, line := range wrong {
		if at := fmt.Sprintf("x.go:%d:", 8+i); !strings.Contains(out, at) {
			t.Errorf("the compiler takes %q", line)
		}
	}
}

// partsOf cuts a text at its parts.
func partsOf(t *testing.T, text string) (parts []string) {
	t.Helper()
	for len(text) > 0 {
		n := 4 + int(binary.LittleEndian.Uint32([]byte(text[:4])))
		parts = append(parts, text[:n])
		text = text[n:]
	}
	return parts
}

// refuses opens a folder and looks that a thread is refused, stays as it is, and can be deleted.
func refuses(t *testing.T, what string, files map[string]string, id PrivateID, want error) {
	t.Helper()
	dir := putDown(t, files)
	p, err := OpenPrivate(dir, filepath.Join(dir, "keys"))
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	defer p.Close()
	list, refused := p.List()
	if len(list) != 0 || len(refused) != 1 || refused[0].ID != id || !errors.Is(refused[0].Err, want) {
		t.Errorf("%s: %d open, refused %v", what, len(list), refused)
		return
	}
	for _, err := range []error{second(p.Thread(id)), second(p.Events(id, 0, 0, 1)), second(p.Append(id, someSteps(9, 1)...)), p.Change(id, func(*PrivateAbout) {})} {
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
		quietError(t, err)
	}
	if !maps.Equal(onDisk(t, dir), files) {
		t.Errorf("%s: something was changed over it", what)
	}
	if err := p.Delete(id); err != nil {
		t.Errorf("%s: it cannot be deleted: %v", what, err)
	}
	for name := range onDisk(t, dir) {
		if strings.Contains(name, id.String()) {
			t.Errorf("%s: %s is still there", what, name)
		}
	}
}

func TestAChangedPrivateThreadIsRefused(t *testing.T) {
	dir, id := onePrivate(t)
	files := onDisk(t, dir)
	text, now := "threads/"+id.String(), "keys/"+id.String()+nowExt
	with := func(name, b string) map[string]string {
		x := maps.Clone(files)
		x[name] = b
		return x
	}
	without := func(name string) map[string]string {
		x := maps.Clone(files)
		delete(x, name)
		return x
	}
	parts := partsOf(t, files[text])
	if len(parts) != 4 {
		t.Fatalf("%d parts", len(parts))
	}
	for i, order := range [][]int{{0, 1, 2}, {0, 1}, {0}, {}, {1, 2, 3}, {0, 2, 3}, {0, 1, 3}, {0, 2, 1, 3}, {1, 0, 2, 3}, {0, 1, 1, 2, 3}, {0, 1, 2, 2}, {3, 3, 3, 3}} {
		var b string
		for _, x := range order {
			b += parts[x]
		}
		refuses(t, fmt.Sprintf("parts %d %v", i, order), with(text, b), id, ErrPrivate)
	}
	for _, name := range []string{text, now} {
		b := files[name]
		for at := 0; at < len(b); at += 1 + len(b)/40 {
			bad := []byte(b)
			bad[at] ^= 1
			refuses(t, fmt.Sprintf("%s changed at %d", name[:5], at), with(name, string(bad)), id, ErrPrivate)
		}
		for _, n := range []int{0, 1, 3, 4, 27, 28, len(b) / 2, len(b) - 1} {
			refuses(t, fmt.Sprintf("%s cut at %d", name[:5], n), with(name, b[:n]), id, ErrPrivate)
		}
		refuses(t, name[:5]+" gone", without(name), id, ErrPrivate)
	}
}

func TestPrivatePartsStayWithTheirThread(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	one, two := addPrivate(t, p), addPrivate(t, p)
	p.Close()
	files := onDisk(t, dir)
	place := map[string]string{"text": "threads/%s", "now": "keys/%s" + nowExt, "key": "keys/%s"}
	all := slices.Sorted(maps.Keys(place))
	for mask := 1; mask < 1<<len(all); mask++ { // these files of one get the name of two
		x := maps.Clone(files)
		what := ""
		for i, name := range all {
			from := fmt.Sprintf(place[name], one)
			if mask&(1<<i) != 0 {
				x[fmt.Sprintf(place[name], two)] = files[from]
				what += name + " "
			}
			delete(x, from)
		}
		refuses(t, what+"of another thread", x, two, ErrPrivate)
	}
}

func TestAnEarlierTextIsSeen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id := addPrivate(t, p)
	was := onDisk(t, dir)
	if _, err := p.Append(id, someSteps(6, 1)...); err != nil {
		t.Fatal(err)
	}
	p.Close()
	now := onDisk(t, dir)
	text := "threads/" + id.String()
	x := maps.Clone(now)
	x[text] = was[text]
	refuses(t, "the text of before", x, id, ErrPrivate)

	// A part that was written, and then not kept, does not fit in the place of the one that was.
	other := putDown(t, was)
	p = openPrivate(t, other)
	if _, err := p.Append(id, wire.Event{Kind: wire.Text, Text: "zebratext 7"}); err != nil {
		t.Fatal(err)
	}
	p.Close()
	x[text] = onDisk(t, other)[text]
	refuses(t, "another last part", x, id, ErrPrivate)

	// This is what nobody can see, and the design says so.
	p = openPrivate(t, putDown(t, was))
	if got := textsOf(t, p, id); len(got) != 5 {
		t.Errorf("a whole copy has %d steps", len(got))
	}
}

// A thread that is refused does not stop the others.
func TestOneRefusedAndOneNot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	one, two := addPrivate(t, p), addPrivate(t, p)
	p.Close()
	if err := os.Truncate(p.textFile(one), 100); err != nil {
		t.Fatal(err)
	}
	p = openPrivate(t, dir)
	if list, refused := p.List(); len(list) != 1 || list[0].ID != two || len(refused) != 1 {
		t.Fatalf("%d open, refused %v", len(list), refused)
	}
	if got := textsOf(t, p, two); len(got) != 5 {
		t.Errorf("%q", got)
	}
	addPrivate(t, p)
}

func TestPrivateChangedWhileItIsOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id := addPrivate(t, p)
	b, err := os.ReadFile(p.textFile(id))
	if err != nil {
		t.Fatal(err)
	}
	for what, do := range map[string]func() error{
		"cut":  func() error { return os.WriteFile(p.textFile(id), b[:100], 0o600) },
		"gone": func() error { return os.Remove(p.textFile(id)) },
	} {
		if err := do(); err != nil {
			t.Fatal(err)
		}
		was := onDisk(t, dir)
		if _, err := p.Events(id, 0, 0, 10); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s: reading gives %v", what, err)
		}
		if _, err := p.Append(id, someSteps(6, 1)...); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s: writing gives %v", what, err)
		}
		if !maps.Equal(was, onDisk(t, dir)) {
			t.Errorf("%s: something was written", what)
		}
		if err := os.WriteFile(p.textFile(id), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Append(id, someSteps(6, 1)...); err != nil || len(textsOf(t, p, id)) != 6 {
		t.Errorf("once it is back: %v", err)
	}
}

func TestADeletedPrivateThreadCannotBeOpened(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id, other := addPrivate(t, p), addPrivate(t, p)
	was := onDisk(t, dir)
	if err := p.Delete(id); err != nil {
		t.Fatal(err)
	}
	for name := range onDisk(t, dir) {
		if strings.Contains(name, id.String()) {
			t.Errorf("%s is still there", name)
		}
	}
	for _, err := range []error{second(p.Thread(id)), second(p.Events(id, 0, 0, 1)), second(p.Append(id, someSteps(9, 1)...)), p.Delete(id)} {
		if !errors.Is(err, ErrUnknown) {
			t.Errorf("after deleting: %v", err)
		}
	}
	if list, refused := p.List(); len(list) != 1 || list[0].ID != other || len(refused) != 0 {
		t.Errorf("%d left, refused %v", len(list), refused)
	}
	p.Close()

	// A copy of the folder from before, without its key.
	key := "keys/" + id.String()
	copied := maps.Clone(was)
	delete(copied, key)
	delete(copied, "keys/"+other.String())
	delete(copied, "keys/"+other.String()+nowExt)
	delete(copied, "threads/"+other.String())
	refuses(t, "a copy without the key", copied, id, ErrNoKey)
	delete(copied, key+nowExt)
	refuses(t, "only the text", copied, id, ErrNoKey)
	// The key of another thread does not open it either.
	copied = maps.Clone(was)
	copied[key] = was["keys/"+other.String()]
	p = openPrivate(t, putDown(t, copied))
	if _, err := p.Events(id, 0, 0, 1); !errors.Is(err, ErrPrivate) {
		t.Errorf("with another key: %v", err)
	}
}

// photographed runs something and gives the folder as it was before and after each change, so as
// a crash there would leave it.
func photographed(t *testing.T, dir string, do func()) (all []map[string]string) {
	t.Helper()
	was := privateDisk
	defer func() { privateDisk = was }()
	photo := func() { all = append(all, onDisk(t, dir)) }
	privateDisk.replace = func(path string, b []byte) error {
		photo()
		// What WriteFile leaves behind if it stops halfway.
		half := onDisk(t, dir)
		name, _ := filepath.Rel(dir, filepath.Join(filepath.Dir(path), ".new-1"))
		half[filepath.ToSlash(name)] = string(b[:len(b)/2])
		all = append(all, half)
		defer photo()
		return was.replace(path, b)
	}
	privateDisk.write = func(path string, at int64, b []byte) error {
		photo()
		err := was.write(path, at, b)
		after := onDisk(t, dir)
		name, _ := filepath.Rel(dir, path)
		name = filepath.ToSlash(name)
		if at > 0 {
			for _, n := range []int{1, 4, 30, len(b) / 2, len(b) - 1} { // it broke off, or the disk has only its size
				if n >= 0 && n < len(b) {
					torn := maps.Clone(after)
					torn[name] = after[name][:int(at)+n]
					empty := maps.Clone(after)
					empty[name] = torn[name] + strings.Repeat("\x00", len(b)-n)
					all = append(all, torn, empty)
				}
			}
		}
		photo()
		return err
	}
	privateDisk.remove = func(path string) error {
		photo()
		defer photo()
		return was.remove(path)
	}
	do()
	photo()
	return all
}

func TestACrashWhilePrivateIsWritten(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	first := addPrivate(t, p)
	var id PrivateID
	for what, x := range map[string]struct {
		do   func() error
		ends func(p *Private) string // empty if it is right
	}{
		"making one": {
			func() error { x, _, err := p.Create(aboutOne, someSteps(1, 2)...); id = x.ID; return err },
			func(p *Private) string {
				for _, x := range p.all {
					if x.id != first && (x.row.Last != 2 || x.row.Title != "zebratitle") {
						return "half a thread"
					}
				}
				return ""
			},
		},
		"adding to one": {
			func() error { _, err := p.Append(first, someSteps(6, 3)...); return err },
			func(p *Private) string {
				if n := len(textsOf(t, p, first)); n != 5 && n != 8 {
					return fmt.Sprintf("%d steps", n)
				}
				return ""
			},
		},
	} {
		for i, files := range photographed(t, dir, func() {
			if err := x.do(); err != nil {
				t.Fatal(err)
			}
		}) {
			after := putDown(t, files)
			p := openPrivate(t, after)
			list, refused := p.List()
			if len(refused) != 0 || !slices.ContainsFunc(list, func(x PrivateThread) bool { return x.ID == first }) {
				t.Errorf("%s, crash %d: %d open, refused %v", what, i, len(list), refused)
				continue
			}
			if wrong := x.ends(p); wrong != "" {
				t.Errorf("%s, crash %d: %s", what, i, wrong)
			}
			// It goes on as if nothing happened, and nothing comes twice.
			if _, err := p.Append(first, someSteps(6, 3)...); err != nil {
				t.Errorf("%s, crash %d: %v", what, i, err)
			}
			for range 2 {
				if got := textsOf(t, p, first); !slices.Equal(got, wantTexts(8)) {
					t.Errorf("%s, crash %d: %q", what, i, got)
				}
				p.Close()
				p = openPrivate(t, after)
			}
			want := 3 * len(p.all)
			if _, err := os.Stat(filepath.Join(after, "keys", hereFile)); err == nil {
				want++
			}
			if n := len(onDisk(t, after)); n != want {
				t.Errorf("%s, crash %d: %d files, not %d", what, i, n, want)
			}
			p.Close()
		}
		if _, err := p.Thread(id); what == "making one" && err != nil {
			t.Error(err)
		}
	}
}

func TestACrashWhilePrivateIsDeleted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id, other := addPrivate(t, p), addPrivate(t, p)
	key := "keys/" + id.String()
	locked := onDisk(t, dir)[key]
	photos := photographed(t, dir, func() {
		if err := p.Delete(id); err != nil {
			t.Fatal(err)
		}
	})
	left := 0
	for i, files := range photos {
		if files[key] == locked { // nothing happened yet
			left++
			continue
		}
		for name, b := range files {
			if strings.Contains(b, locked) {
				t.Errorf("crash %d: %s still has the key", i, name)
			}
		}
		// Also a crash while the next start clears up.
		dir := putDown(t, files)
		again := photographed(t, dir, func() { openPrivate(t, dir).Close() })
		for j, files := range again {
			dir := putDown(t, files)
			p := openPrivate(t, dir)
			if _, err := p.Events(id, 0, 0, 1); !errors.Is(err, ErrUnknown) {
				t.Errorf("crash %d and %d: %v", i, j, err)
			}
			if got := textsOf(t, p, other); len(got) != 5 {
				t.Errorf("crash %d and %d: the other one has %d steps", i, j, len(got))
			}
			if _, refused := p.List(); len(refused) != 0 || p.Sweep() != 0 {
				t.Errorf("crash %d and %d: refused %v", i, j, refused)
			}
			p.Close()
			for name := range onDisk(t, dir) {
				if strings.Contains(name, id.String()) {
					t.Errorf("crash %d and %d: %s stays", i, j, name)
				}
			}
		}
	}
	if left != 1 || len(photos) < 6 {
		t.Errorf("the key goes at change %d of %d, and not at the first", left, len(photos))
	}
}

// becomes says what a start makes of the files of a thread. The first row that fits counts.
var becomes = []struct{ key, now, text, is string }{
	{"whole", "whole", "whole", "open"},
	{"whole", "any", "any", "damaged"},
	{"mark", "any", "any", "removed"}, // a person deleted it, or it was never made
	{"bad", "any", "any", "no key of here"},
	{"gone", "gone", "gone", "removed"},
	{"gone", "any", "any", "without a key"},
}

func TestOnlyWhatAPersonDeletedIsRemoved(t *testing.T) {
	refusedAs := map[string]error{"damaged": ErrPrivate, "no key of here": seal.ErrOther, "without a key": ErrNoKey}
	steps := func(evs []PrivateEvent, _ error) int { return len(evs) }
	fails := func(path string) error { return &os.PathError{Op: "x", Path: path, Err: syscall.EIO} }
	seen := map[string]bool{}
	for _, x := range []struct {
		what   string
		marks  bool // the mark is there before it is done
		goes   bool // a person deletes it
		before func(p *Private, id PrivateID)
		do     func(p *Private, id PrivateID) (PrivateID, error)
	}{
		{"making", true, false, nil, func(p *Private, id PrivateID) (PrivateID, error) {
			x, _, err := p.Create(aboutOne, someSteps(1, 5)...)
			return x.ID, err
		}},
		{"adding", false, false, nil, func(p *Private, id PrivateID) (PrivateID, error) {
			_, err := p.Append(id, someSteps(6, 3)...)
			return id, err
		}},
		{"deleting", true, true, nil, func(p *Private, id PrivateID) (PrivateID, error) { return id, p.Delete(id) }},
		{"deleting without a mark", false, true, func(p *Private, id PrivateID) {
			privateDisk.write = func(path string, _ int64, _ []byte) error { return fails(path) }
		}, func(p *Private, id PrivateID) (PrivateID, error) { return id, p.Delete(id) }},
		{"deleting one that has no key", true, true, func(p *Private, id PrivateID) {
			if err := os.Remove(p.keyFile(id)); err != nil {
				t.Fatal(err)
			}
		}, func(p *Private, id PrivateID) (PrivateID, error) { return id, p.Delete(id) }},
		{"sweeping", true, true, func(p *Private, id PrivateID) {
			was := privateDisk.remove
			privateDisk.remove = fails
			if err := p.Delete(id); !errors.Is(err, ErrRest) {
				t.Fatal(err)
			}
			privateDisk.remove = was
		}, func(p *Private, id PrivateID) (PrivateID, error) {
			if n := p.Sweep(); n != 0 {
				return id, ErrRest
			}
			return id, nil
		}},
	} {
		t.Run(x.what, func(t *testing.T) {
			was := privateDisk
			defer func() { privateDisk = was }()
			dir := filepath.Join(t.TempDir(), "private")
			p := openPrivate(t, dir)
			id, other := addPrivate(t, p), addPrivate(t, p)
			if x.before != nil {
				x.before(p, id)
			}
			photos := photographed(t, dir, func() {
				var err error
				if id, err = x.do(p, id); err != nil {
					t.Fatal(err)
				}
			})
			p.Close()
			privateDisk = was
			names := [3]string{"keys/" + id.String(), "keys/" + id.String() + nowExt, "threads/" + id.String()}
			// Once the mark is there it stays until the key takes its place, or until nothing is left.
			marked, left := false, 0
			for i, photo := range photos {
				left = 0
				for _, name := range names {
					if _, is := photo[name]; is {
						left++
					}
				}
				mark := strings.HasPrefix(photo[names[0]], "deleted\n")
				if marked && !mark && (x.goes && left > 0 || !x.goes && left < len(names)) {
					t.Errorf("crash %d: the mark is gone, and %d files are not", i, left)
				}
				marked = marked || mark
			}
			if marked != x.marks || x.goes != (left == 0) {
				t.Errorf("there was a mark: %v, and %d files are left", marked, left)
			}
			had := map[string]bool{}
			for i, photo := range photos {
				for n := range 1 + 3*len(names) { // as it was, or with one file gone, empty or cut
					files, what := maps.Clone(photo), fmt.Sprintf("crash %d", i)
					if n > 0 {
						name, how := names[(n-1)/3], (n-1)%3
						b, is := files[name]
						if !is {
							continue
						}
						what += ", " + []string{"gone", "empty", "cut"}[how] + " " + strings.Replace(name, id.String(), "id", 1)
						switch how {
						case 0:
							delete(files, name)
						case 1:
							files[name] = ""
						case 2:
							files[name] = b[:len(b)/2]
						}
					}
					if all := fmt.Sprint(files); had[all] {
						continue
					} else {
						had[all] = true
					}
					is := [3]string{"whole", "whole", "whole"}
					for j, name := range names {
						if b, there := files[name]; !there {
							is[j] = "gone"
						} else if j == 0 && strings.HasPrefix(b, "deleted\n") {
							is[j] = "mark"
						} else if n > 0 && b != photo[name] {
							is[j] = "bad"
						}
					}
					want := ""
					for _, row := range becomes {
						fits := func(a, b string) bool { return a == "any" || a == b }
						if fits(row.key, is[0]) && fits(row.now, is[1]) && fits(row.text, is[2]) {
							want = row.is
							break
						}
					}
					seen[want] = true

					at := putDown(t, files)
					p := openPrivate(t, at)
					list, refused := p.List()
					opens := slices.ContainsFunc(list, func(x PrivateThread) bool { return x.ID == id })
					var err error
					if j := slices.IndexFunc(refused, func(x PrivateRefused) bool { return x.ID == id }); j >= 0 {
						err = refused[j].Err
					}
					if as := refusedAs[want]; opens != (want == "open") || as == nil && err != nil || as != nil && !errors.Is(err, as) {
						t.Errorf("%s %v: it has to be %s, and it is open: %v, refused: %v", what, is, want, opens, err)
					}
					if n := steps(p.Events(id, 0, 0, 100)); want == "open" && n != 5 && n != 8 {
						t.Errorf("%s: %d steps", what, n)
					}
					if n := steps(p.Events(other, 0, 0, 100)); n != 5 {
						t.Errorf("%s: the other one has %d steps", what, n)
					}
					p.Close()
					after := onDisk(t, at)
					for _, name := range names {
						b, there := after[name]
						if was, before := files[name]; want == "removed" && there || want != "removed" && (there != before || b != was) {
							t.Errorf("%s %v: it has to be %s, and its file in %s is there: %v", what, is, want, name[:4], there)
						}
					}
					if n == 0 || want == "removed" {
						continue
					}
					// The file comes back, and the next start has the thread again.
					if whole := photo[names[0]]; whole == "" || strings.HasPrefix(whole, "deleted\n") || photo[names[1]] == "" || photo[names[2]] == "" {
						continue
					}
					for _, name := range names {
						if err := os.WriteFile(filepath.Join(at, filepath.FromSlash(name)), []byte(photo[name]), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					p = openPrivate(t, at)
					if n := steps(p.Events(id, 0, 0, 100)); n != 5 && n != 8 {
						t.Errorf("%s: once the file is back it has %d steps", what, n)
					}
					p.Close()
				}
			}
		})
	}
	for _, row := range becomes {
		if !seen[row.is] {
			t.Errorf("nothing became %s", row.is)
		}
	}
}

// If the disk gives errors while a key is written over, what is in the file counts and not the error.
func TestAPrivateKeyThatIsHalfDeleted(t *testing.T) {
	for what, x := range map[string]struct {
		writes  int // bytes of the mark, before the error
		deleted bool
		then    error // of a new step
	}{
		"the mark stands":  {-1, true, ErrUnknown},
		"half of it":       {4, false, ErrPrivate},
		"nothing happened": {0, false, nil},
	} {
		dir := filepath.Join(t.TempDir(), "private")
		p := openPrivate(t, dir)
		id := addPrivate(t, p)
		was := privateDisk
		privateDisk.write = func(path string, at int64, b []byte) error {
			if x.writes >= 0 {
				b = b[:x.writes]
			}
			return errors.Join(was.write(path, at, b), &os.PathError{Op: "sync", Path: path, Err: syscall.EACCES})
		}
		privateDisk.remove = func(path string) error { return &os.PathError{Op: "remove", Path: path, Err: syscall.EACCES} }
		err := p.Delete(id)
		privateDisk = was
		if deleted := err == nil || errors.Is(err, ErrRest); deleted != x.deleted {
			t.Errorf("%s: %v", what, err)
		}
		quietError(t, err)
		if _, err := p.Append(id, someSteps(6, 1)...); !errors.Is(err, x.then) {
			t.Errorf("%s: a new step gives %v", what, err)
		}
		p.Close()
		p = openPrivate(t, dir)
		list, refused := p.List()
		switch {
		case x.deleted:
			if len(list)+len(refused)+len(onDisk(t, p.text)) != 0 {
				t.Errorf("%s: something is left", what)
			}
		case x.then != nil:
			if len(refused) != 1 || len(onDisk(t, p.text)) != 1 {
				t.Errorf("%s: %d refused after a start", what, len(refused))
			}
		default:
			if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(6)) {
				t.Errorf("%s: %q", what, got)
			}
		}
		if !x.deleted {
			if err := p.Delete(id); err != nil {
				t.Errorf("%s, once more: %v", what, err)
			}
		}
		p.Close()
	}
}

// Two texts with the same key and the same nonce would open the lock.
func TestNoPrivateNonceComesTwice(t *testing.T) {
	was := privateDisk
	defer func() { privateDisk = was }()
	dir := filepath.Join(t.TempDir(), "private")
	of := map[string]string{} // by nonce, what was locked with it
	looks := func(path string, b []byte) {
		if len(b) == 0 || bytes.HasPrefix(b, []byte("deleted\n")) {
			return
		}
		from := 4
		if filepath.Dir(path) == filepath.Join(dir, "keys") && !strings.HasSuffix(path, nowExt) {
			if from = 1; seal.Can {
				return // Windows makes that one itself
			}
		}
		nonce := string(b[from : from+chacha20poly1305.NonceSizeX])
		if other, is := of[nonce]; is && other != string(b) {
			t.Errorf("a nonce of %s was there before", filepath.Base(filepath.Dir(path)))
		}
		of[nonce] = string(b)
	}
	privateDisk.replace = func(path string, b []byte) error { looks(path, b); return was.replace(path, b) }
	privateDisk.write = func(path string, at int64, b []byte) error { looks(path, b); return was.write(path, at, b) }
	p := openPrivate(t, dir)
	for range 3 {
		id := addPrivate(t, p)
		for i := range 5 { // also the same text again
			if _, err := p.Append(id, wire.Event{Kind: wire.Text, Text: "zebra", At: 1}); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	p.Close()
	p = openPrivate(t, dir) // a new start does not begin again
	list, _ := p.List()
	for _, x := range list {
		if _, err := p.Append(x.ID, wire.Event{Kind: wire.Text, Text: "zebra", At: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range onDisk(t, dir) {
		if strings.HasPrefix(name, "threads/") {
			for _, part := range partsOf(t, b) {
				looks(filepath.Join(dir, filepath.FromSlash(name)), []byte(part))
			}
		}
	}
	if len(of) < 3*(4+5+1)*2 {
		t.Errorf("only %d nonces", len(of))
	}
}

// failing lets change n of the disk fail, and all after it if forGood.
func failing(t *testing.T, n int, forGood bool, err error, do func()) (happened bool) {
	t.Helper()
	was := privateDisk
	defer func() { privateDisk = was }()
	i := 0
	fails := func() bool { i++; return i == n || forGood && i > n }
	bad := func(path string) error { return &os.PathError{Op: "write", Path: path, Err: err} }
	privateDisk.replace = func(path string, b []byte) error {
		if fails() {
			return bad(path)
		}
		return was.replace(path, b)
	}
	privateDisk.write = func(path string, at int64, b []byte) error {
		if fails() {
			if at > 0 && len(b) > 0 { // some of it can be there
				was.write(path, at, b[:len(b)/2])
			}
			return bad(path)
		}
		return was.write(path, at, b)
	}
	privateDisk.remove = func(path string) error {
		if fails() {
			return bad(path)
		}
		return was.remove(path)
	}
	do()
	return i >= n
}

func TestAFullDiskForPrivate(t *testing.T) {
	for _, forGood := range []bool{false, true} {
		for n := 1; ; n++ {
			dir := filepath.Join(t.TempDir(), "private")
			p := openPrivate(t, dir)
			id := addPrivate(t, p)
			var errs []error
			more := failing(t, n, forGood, syscall.ENOSPC, func() {
				_, err1 := p.Append(id, someSteps(6, 1)...)
				_, _, err2 := p.Create(aboutOne)
				err3 := p.Change(id, func(a *PrivateAbout) { a.Title = "zebrathird" })
				errs = []error{err1, err2, err3}
			})
			if !more {
				break
			}
			steps, threads, title := 6, 2, "zebrathird"
			for i, err := range errs {
				if err == nil {
					continue
				}
				if quietError(t, err); !Full(err) {
					t.Errorf("%d: %v", n, err)
				}
				switch i {
				case 0:
					steps = 5
				case 1:
					threads = 1
				case 2:
					title = "zebratitle"
				}
			}
			for _, when := range []string{"then", "after a start"} {
				x, err := p.Thread(id)
				list, refused := p.List()
				if when != "then" && forGood { // all of it was there, and the disk did not take it away again either
					if x.Title == "zebrathird" {
						title = x.Title
					}
					threads = max(threads, len(list))
				}
				if err != nil || x.Title != title || x.Last != int64(steps) || len(list) != threads || len(refused) != 0 {
					t.Errorf("%d %s: %d threads, %d steps, %v, %v", n, when, len(list), x.Last, refused, err)
				}
				if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(steps)) {
					t.Errorf("%d %s: %q", n, when, got)
				}
				p.Close()
				p = openPrivate(t, dir)
			}
			if _, err := p.Append(id, someSteps(6, 2)...); err != nil || !slices.Equal(textsOf(t, p, id), wantTexts(7)) {
				t.Errorf("%d, once there is room: %v", n, err)
			}
			p.Close()
		}
	}
}

func TestDeletingPrivateThatGoesWrong(t *testing.T) {
	for _, forGood := range []bool{false, true} {
		for n := 1; ; n++ {
			dir := filepath.Join(t.TempDir(), "private")
			p := openPrivate(t, dir)
			id := addPrivate(t, p)
			var err error
			if !failing(t, n, forGood, syscall.EACCES, func() { err = p.Delete(id) }) {
				break
			}
			_, look := p.Thread(id)
			switch {
			case err == nil || errors.Is(err, ErrRest):
				if !errors.Is(look, ErrUnknown) {
					t.Errorf("%d: it says %v and the thread is there: %v", n, err, look)
				}
				if err != nil && p.Sweep() != 0 {
					t.Errorf("%d: something stays", n)
				}
			default:
				quietError(t, err)
				if look != nil {
					t.Errorf("%d: it says %v and the thread is not there: %v", n, err, look)
				}
				if err := p.Delete(id); err != nil {
					t.Errorf("%d, once more: %v", n, err)
				}
			}
			p.Close()
			for name := range onDisk(t, dir) {
				if strings.Contains(name, id.String()) {
					t.Errorf("%d: %s stays", n, name)
				}
			}
		}
	}
}

func TestOneProgramHasThePrivateFolder(t *testing.T) {
	dir := t.TempDir()
	p := openPrivate(t, dir)
	if _, err := OpenPrivate(dir, filepath.Join(dir, "keys")); !errors.Is(err, ErrTaken) {
		t.Errorf("a second one: %v", err)
	}
	p.Close()
	openPrivate(t, dir)
}

func TestManyAtOnceOnPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id, goes := addPrivate(t, p), addPrivate(t, p)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for j := range 5 {
				if _, err := p.Append(id, wire.Event{Kind: wire.Text, Text: "zebra", Src: fmt.Sprint("src", i), N: int64(j + 1)}); err != nil {
					t.Error(err)
				}
				if _, err := p.Append(goes, wire.Event{Kind: wire.Text, Text: "zebra"}); err != nil && !errors.Is(err, ErrUnknown) {
					t.Error(err)
				}
				if _, err := p.Events(id, 0, 0, 100); err != nil {
					t.Error(err)
				}
				p.List()
			}
		})
	}
	wg.Go(func() {
		if err := p.Delete(goes); err != nil {
			t.Error(err)
		}
		if _, _, err := p.Create(aboutOne); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	p.Close()
	p = openPrivate(t, dir)
	list, refused := p.List()
	if x, err := p.Thread(id); err != nil || x.Last != 35 || len(list) != 2 || len(refused) != 0 {
		t.Errorf("%d steps, %d threads, refused %v, %v", x.Last, len(list), refused, err)
	}
}

// What locked the keys can be gone, or of another user. Then nothing is made anew over it.
func TestAPrivateKeyThatDoesNotOpen(t *testing.T) {
	dir, id := onePrivate(t)
	files := onDisk(t, dir)
	key := "keys/" + id.String()
	x := maps.Clone(files)
	x[key] = "locked by somebody else, and not here"
	refuses(t, "a key of somebody else", x, id, seal.ErrOther)
	x[key] = ""
	refuses(t, "an empty key", x, id, seal.ErrOther)

	// The whole folder with the keys is gone.
	x = map[string]string{"threads/" + id.String(): files["threads/"+id.String()]}
	refuses(t, "no keys", x, id, ErrNoKey)
	dir = putDown(t, x)
	openPrivate(t, dir).Close()
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := openPrivate(t, dir)
	if got := textsOf(t, p, id); len(got) != 5 {
		t.Errorf("once the keys are back: %q", got)
	}
	p.Close()

	if seal.Can {
		return // there is no file
	}
	user := "keys/" + hereFile
	x = maps.Clone(files)
	delete(x, user)
	refuses(t, "no file of the user", x, id, seal.ErrOther)
	dir = putDown(t, x)
	p = openPrivate(t, dir)
	if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrOther) {
		t.Errorf("a new file in the place of the old one: %v", err)
	}
	if !maps.Equal(onDisk(t, dir), x) {
		t.Error("something was made")
	}
	if err := p.Delete(id); err != nil {
		t.Fatal(err)
	}
	addPrivate(t, p) // now there is nothing to lose
	p.Close()

	dir = putDown(t, files)
	if err := os.Chmod(filepath.Join(dir, "keys", hereFile), 0o644); err != nil {
		t.Fatal(err)
	}
	p = openPrivate(t, dir)
	if _, err := p.Thread(id); !errors.Is(err, seal.ErrShown) {
		t.Errorf("a file for everybody: %v", err)
	}
	if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrShown) {
		t.Errorf("a file for everybody: %v", err)
	}
}

// After an error no key of a thread stays in memory, and after Close none at all.
func TestAnErrorForgetsThePrivateKey(t *testing.T) {
	var keys [][]byte
	was := aKey
	aKey = func(key []byte) { keys = append(keys, key) }
	t.Cleanup(func() { aKey = was })
	forgotten := func(what string, want int) {
		t.Helper()
		if len(keys) != want {
			t.Errorf("%s: %d keys came", what, len(keys))
		}
		for _, key := range keys {
			if !bytes.Equal(key, make([]byte, len(key))) {
				t.Errorf("%s: a key is still in memory", what)
			}
		}
		keys = nil
	}

	dir, id := onePrivate(t)
	forgotten("closed", 1)
	files := onDisk(t, dir)
	text, now := "threads/"+id.String(), "keys/"+id.String()+nowExt
	for what, change := range map[string]func(map[string]string){
		"no count":      func(x map[string]string) { delete(x, now) },
		"a wrong count": func(x map[string]string) { x[now] = "zebra" },
		"no text":       func(x map[string]string) { delete(x, text) },
		"a cut text":    func(x map[string]string) { x[text] = x[text][:len(x[text])-1] },
	} {
		x := maps.Clone(files)
		change(x)
		p := openPrivate(t, putDown(t, x))
		if _, refused := p.List(); len(refused) != 1 {
			t.Errorf("%s: it is not refused", what)
		}
		forgotten(what, 1)
	}

	p := openPrivate(t, t.TempDir())
	if _, _, err := p.Create(aboutOne, wire.Event{Kind: wire.Text, Raw: json.RawMessage("{")}); err == nil {
		t.Error("a step that cannot be written is kept")
	}
	forgotten("a step that cannot be written", 1)
	failing(t, 2, false, syscall.ENOSPC, func() {
		if _, _, err := p.Create(aboutOne); !Full(err) {
			t.Errorf("a full disk: %v", err)
		}
	})
	forgotten("a full disk", 1)
	if _, _, err := p.Create(aboutOne); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || bytes.Equal(keys[0], make([]byte, len(keys[0]))) {
		t.Error("a thread that was made has no key")
	}
}

// Text of a newer version is not left out without a word.
func TestAPrivatePartOfANewerVersion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id := addPrivate(t, p)
	x := p.all[id]
	b, err := x.shut("part", len(x.parts), x.tag, map[string]any{"at": 1, "zebranew": "zebra"})
	if err != nil {
		t.Fatal(err)
	}
	now, err := x.now(len(x.parts)+1, x.size+int64(len(b)), tagOf(b))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(privateDisk.write(p.textFile(id), x.size, b), privateDisk.replace(p.nowFile(id), now)); err != nil {
		t.Fatal(err)
	}
	p.Close()
	refuses(t, "a newer version", onDisk(t, dir), id, ErrPrivate)
}

// The keys can be in a folder of their own. PrivateThere sees what is in these without opening them.
func TestTheKeysCanBeElsewhere(t *testing.T) {
	dir, keys := filepath.Join(t.TempDir(), "private"), filepath.Join(t.TempDir(), "a", "keys")
	if PrivateThere(dir, keys) {
		t.Error("there is something before anything was made")
	}
	p, err := OpenPrivate(dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	if PrivateThere(dir, keys) || !p.Empty() {
		t.Error("an empty store has something")
	}
	id := addPrivate(t, p)
	p.Close()
	for name := range onDisk(t, dir) {
		if wordtest.In(name, "keys") || strings.HasSuffix(name, nowExt) {
			t.Errorf("%s is with the text", name)
		}
	}
	if !PrivateThere(dir, keys) || !PrivateThere(dir, t.TempDir()) || !PrivateThere(t.TempDir(), keys) {
		t.Error("a thread, or half of one, is not seen")
	}
	if p, err = OpenPrivate(dir, keys); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(5)) {
		t.Errorf("it has %q", got)
	}
	if err := p.Delete(id); err != nil || PrivateThere(dir, keys) || !p.Empty() {
		t.Errorf("after deleting something is there: %v", err)
	}
}

func TestARefusedOrHalfDeletedThreadIsSomething(t *testing.T) {
	dir, id := onePrivate(t)
	text := filepath.Join(dir, "threads", id.String())
	b, _ := os.ReadFile(text)
	os.WriteFile(text, b[:len(b)-1], 0o600)
	p := openPrivate(t, dir)
	if _, refused := p.List(); len(refused) != 1 || p.Empty() {
		t.Errorf("refused are %v, and it says that it is empty: %v", refused, p.Empty())
	}
	failing(t, 2, true, syscall.EACCES, func() {
		if err := p.Delete(id); !errors.Is(err, ErrRest) || p.Empty() {
			t.Errorf("with a rest: %v, empty %v", err, p.Empty())
		}
	})
	if p.Sweep() != 0 || !p.Empty() {
		t.Error("something stays")
	}
}

// What the disk refused once is tried again, and what is damaged is not.
func TestARefusedPrivateThreadComesBack(t *testing.T) {
	dir, id := onePrivate(t)
	key := filepath.Join(dir, "keys", id.String())
	if err := errors.Join(os.Rename(key, key+"-aside"), os.Mkdir(key, 0o700)); err != nil { // that cannot be read
		t.Fatal(err)
	}
	was := maxPatient
	maxPatient = 0
	defer func() { maxPatient = was }()
	p := openPrivate(t, dir)
	_, err := p.Thread(id)
	if err == nil || errors.Is(err, ErrUnknown) {
		t.Fatalf("it opens a folder: %v", err)
	}
	quietError(t, err)
	if err := errors.Join(os.Remove(key), os.Rename(key+"-aside", key)); err != nil {
		t.Fatal(err)
	}
	if got := textsOf(t, p, id); !slices.Equal(got, wantTexts(5)) {
		t.Errorf("it has %q", got)
	}
	if _, refused := p.List(); len(refused) != 0 {
		t.Errorf("still refused: %v", refused)
	}
}

// While the disk is busy with one thread the others go on, and Close waits for it. After that each
// call hears that the store is closed, and never that a thread is not there.
func TestASlowDiskAndClosing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	slow, other := addPrivate(t, p), addPrivate(t, p)
	was, began, goOn := privateDisk, make(chan struct{}), make(chan struct{})
	defer func() { privateDisk = was }()
	var once sync.Once
	privateDisk.write = func(path string, at int64, b []byte) error {
		if filepath.Base(path) == slow.String() {
			once.Do(func() { close(began); <-goOn })
		}
		return was.write(path, at, b)
	}
	deleted, closed, looked := make(chan error, 1), make(chan struct{}), make(chan error, 1)
	go func() { deleted <- p.Delete(slow) }()
	<-began
	if _, err := p.Append(other, someSteps(6, 1)...); err != nil {
		t.Error(err)
	}
	if list, _ := p.List(); len(list) != 1 || p.Empty() {
		t.Errorf("%d in the list", len(list))
	}
	if _, _, err := p.Create(aboutOne); err != nil {
		t.Error(err)
	}
	go func() { _, err := p.Thread(slow); looked <- err }()
	go func() { p.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("it closed while the disk was busy")
	default:
	}
	close(goOn)
	if err := <-deleted; err != nil {
		t.Error(err)
	}
	if err := <-looked; !errors.Is(err, ErrUnknown) && !errors.Is(err, os.ErrClosed) {
		t.Errorf("who waited for the end of it hears %v", err)
	}
	<-closed
	_, err1 := p.Thread(other)
	_, err2 := p.Append(other, someSteps(7, 1)...)
	_, _, err3 := p.Create(aboutOne)
	_, err4 := p.Events(other, 0, 0, 1)
	for i, err := range []error{err1, err2, err3, err4, p.Delete(other), p.Change(other, func(*PrivateAbout) {})} {
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("call %d after it closed: %v", i+1, err)
		}
	}
}

func TestPrivateIsNoJSONByAccident(t *testing.T) {
	p := openPrivate(t, t.TempDir())
	id := addPrivate(t, p)
	x, err := p.Thread(id)
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := p.Events(id, 0, 0, 100)
	for _, v := range []any{x, id, x.PrivateAbout, evs, map[string]any{"thread": x}, struct{ Thread PrivateThread }{x}} {
		if b, err := json.Marshal(v); err == nil {
			t.Errorf("%T becomes %d bytes", v, len(b))
		}
	}
	steps := []PrivateStep{}
	for _, ev := range evs {
		steps = append(steps, PrivateStep{Event: ev.Event})
	}
	b, err := PrivateJSON(x, steps, 0, false, false)
	for _, want := range []string{id.String(), "zebratitle", "zebrasecond", "zebratext 5", `"last":5`} {
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("the page does not get %q: %v", want, err)
		}
	}
}

func TestTheBookOfPrivateThreads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.json")
	put := func(b *PrivateBook, id PrivateID, word string) {
		t.Helper()
		if err := b.Put(id, word); err != nil {
			t.Error(err)
		}
	}
	one, two := PrivateID{NewID()}, PrivateID{NewID()}
	b := OpenPrivateBook(path)
	put(b, one, "over")
	put(b, two, "gone")
	put(b, one, "over")
	b = OpenPrivateBook(path)
	if b.Is(one) != "over" || b.Is(two) != "gone" || !slices.Equal(b.Of("over"), []PrivateID{one}) || len(b.Of()) != 2 || b.Err() != nil {
		t.Errorf("after a start it has %d", len(b.Of()))
	}
	text, _ := os.ReadFile(path)
	if want := fmt.Sprintf(`{"gone":["%s"],"over":["%s"]}`, two, one); string(text) != want {
		t.Errorf("the file is %s", text)
	}

	// What the disk does not take is known all the same, and is written later.
	failing(t, 1, true, syscall.ENOSPC, func() {
		if err := b.Put(two, "over"); !Full(err) || b.Is(two) != "over" || b.Save() == nil {
			t.Errorf("with a full disk: %v", err)
		}
	})
	if err := b.Save(); err != nil || OpenPrivateBook(path).Is(two) != "over" {
		t.Errorf("once there is room: %v", err)
	}
	put(b, one, "")
	if err := b.PutOf(two, "over", "pc"); err != nil {
		t.Error(err)
	}
	put(b, two, "gone") // the computer stays with it
	if word, computer := OpenPrivateBook(path).Whose(two); word != "gone" || computer != "pc" || len(b.Of("gone")) != 1 {
		t.Errorf("it is %q of %q", word, computer)
	}
	add := func(word, of string) (string, string) { return word + "!", of + " pc2" }
	if err := b.Change(two, add); err != nil {
		t.Error(err)
	}
	if word, computers := OpenPrivateBook(path).Whose(two); word != "gone!" || computers != "pc pc2" {
		t.Errorf("after a change it is %q of %q", word, computers)
	}
	if err := b.Change(one, func(string, string) (string, string) { return "", "pc" }); err != nil || len(b.Of()) != 1 {
		t.Errorf("a thread without a word is in it: %v", err)
	}
	put(b, two, "")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty book has a file: %v", err)
	}

	// A damaged one is left alone, and works again once it is there again.
	os.WriteFile(path, text[:9], 0o600)
	b = OpenPrivateBook(path)
	if b.Err() == nil || b.Put(one, "gone") == nil {
		t.Error("it writes over a damaged file")
	}
	if now, _ := os.ReadFile(path); string(now) != string(text[:9]) {
		t.Errorf("the file is %s", now)
	}
	os.WriteFile(path, text, 0o600)
	if put(b, one, "gone"); b.Is(two) != "gone" {
		t.Error("it lost what was in there")
	}
}
