package app

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// Every test here has a temporary folder of its own, and never the one of the computer.
type tempTest struct {
	*ownTemps
	t    *testing.T
	in   string // the temporary folder, as it is really called
	said []string
}

const (
	tempA = "aaaaaaaaaaaaaaaaaaaaaaaaa1"
	tempB = "bbbbbbbbbbbbbbbbbbbbbbbbb2"
)

func newTemps(t *testing.T) *tempTest {
	t.Helper()
	x := &tempTest{ownTemps: &ownTemps{}, t: t, in: newTemp(t)}
	var one sync.Mutex
	x.open(filepath.Join(t.TempDir(), "temps.json"), func(text string) {
		one.Lock()
		defer one.Unlock()
		x.said = append(x.said, text)
	})
	x.temp = func() string { return x.in }
	return x
}

// newTemp makes a folder that stands for the temporary one of the person.
func newTemp(t *testing.T) string {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	ok(t, err)
	defer root.Close()
	real, err := placeOf(root)
	ok(t, err)
	return real
}

func (x *tempTest) at(session string, more ...string) string {
	return filepath.Join(append([]string{x.in, tempsName(), session}, more...)...)
}

// has makes the folder of a session with something in it.
func (x *tempTest) has(session string) string {
	x.t.Helper()
	dir, err := x.make(session)
	ok(x.t, err)
	if dir != x.at(session) {
		x.t.Fatalf("it is %s", dir)
	}
	write(x.t, "x", dir, "a.txt")
	write(x.t, "x", folder(x.t, dir, "deep", "er"), "b.txt")
	return dir
}

func (x *tempTest) listed(session string) bool {
	x.t.Helper()
	list, err := x.read()
	ok(x.t, err)
	return slices.Equal(list[session].In, []string{x.in})
}

// lists writes the list as somebody else could.
func (x *tempTest) lists(list any) {
	x.t.Helper()
	b, err := json.Marshal(list)
	ok(x.t, err)
	ok(x.t, os.WriteFile(x.path, b, 0o600))
}

func looked(string) error { return nil }

// asItWas gives all that is in a folder with the text, the rights and the time of each, also of the
// folder itself.
func asItWas(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ok(t, filepath.WalkDir(dir, func(at string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := os.Lstat(at) // what Windows says in a list can be older
		if err != nil {
			return err
		}
		text := ""
		if st.Mode().IsRegular() {
			b, err := os.ReadFile(at)
			if err != nil {
				return err
			}
			text = string(b)
		}
		out[at] = st.Mode().String() + " " + st.ModTime().String() + " " + text
		return nil
	}))
	return out
}

// sameAfter gives a check that a folder is still exactly as it is now.
func sameAfter(t *testing.T, what, dir string) (check func()) {
	t.Helper()
	was := asItWas(t, dir)
	return func() {
		t.Helper()
		now := asItWas(t, dir)
		for _, at := range slices.Sorted(maps.Keys(was)) {
			if now[at] != was[at] {
				t.Errorf("%s: %s was %q, and is %q", what, at, was[at], now[at])
			}
			delete(now, at)
		}
		if len(now) > 0 {
			t.Errorf("%s: new is %v", what, now)
		}
	}
}

// victim is a folder outside with something in it.
func victim(t *testing.T) (dir string, check func()) {
	t.Helper()
	dir = newTemp(t)
	write(t, "keep", dir, "keep.txt")
	write(t, "keep", folder(t, dir, "deep", "er"), "b.txt")
	write(t, "keep", folder(t, dir, tempsName(), tempA), "keep.txt")
	return dir, sameAfter(t, "the folder outside", dir)
}

func TestTheTemporaryFolderOfASession(t *testing.T) {
	x := newTemps(t)
	write(t, "of the person", x.in, "other.txt")
	dir := x.has(tempA)
	if again, err := x.make(tempA); err != nil || again != dir || !there(filepath.Join(dir, "deep", "er", "b.txt")) {
		t.Fatalf("the second time: %q, %v", again, err)
	}
	if runtime.GOOS != "windows" {
		for _, at := range []string{dir, filepath.Dir(dir)} {
			if st, err := os.Stat(at); err != nil || st.Mode().Perm() != 0o700 {
				t.Errorf("%s: %v, %v", at, st.Mode(), err)
			}
		}
	}
	next := sameAfter(t, "the neighbour", x.has(tempB))
	st, err := os.Stat(filepath.Dir(dir))
	ok(t, err)
	ok(t, x.clear(tempA, looked))
	if there(dir) || x.listed(tempA) || !x.listed(tempB) {
		t.Error("it did not go, or the list is wrong")
	}
	next()
	if now, err := os.Stat(filepath.Dir(dir)); err != nil || now.Mode() != st.Mode() {
		t.Errorf("the folder around them: %v, %v", now.Mode(), err)
	}
	if !there(filepath.Join(x.in, "other.txt")) || len(x.said) > 0 {
		t.Errorf("the temporary folder has %q, and the log %q", allIn(t, x.in), x.said)
	}
	ok(t, x.clear(tempA, func(string) error { return errors.New("it looked") })) // it has none any more
}

// An ID is never a way to another place, also not if the list has it.
func TestAnIDIsNoPath(t *testing.T) {
	x := newTemps(t)
	x.has(tempB)
	outside := "victimvictimvictimvicti" // with ../ in front it is 26 long
	write(t, "keep", folder(t, x.in, outside), "keep.txt")
	write(t, "keep", folder(t, x.in, tempsName(), strings.ToUpper(tempA)+"X"), "keep.txt")
	check := sameAfter(t, "the temporary folder", x.in)
	list, err := os.ReadFile(x.path)
	ok(t, err)
	for _, id := range []string{
		"", ".", "..", "../" + outside, `..\` + outside, "./" + tempB[2:], tempB[:12] + "/" + tempB[13:], tempB[:12] + `\` + tempB[13:], "/" + tempB[1:], "c:" + tempB[2:],
		strings.ToUpper(tempB), tempB[:25], tempB + "b", tempB + "\n", tempB[:25] + "\x00", tempB[:25] + " ", tempB[:25] + ".", tempB[:25] + "*", tempB[:24] + "é",
	} {
		if dir, err := x.make(id); !errors.Is(err, errTempID) || dir != "" {
			t.Errorf("%q: made %q, %v", id, dir, err)
		}
		if err := x.clear(id, looked); !errors.Is(err, errTempID) {
			t.Errorf("%q: %v", id, err)
		}
		x.lists(map[string]tempsOf{id: {In: []string{x.in}}, tempB: {In: []string{x.in}}})
		if err := x.clear(id, looked); err == nil {
			t.Errorf("%q in the list: it is cleared", id)
		}
		if err := x.clear(tempB, looked); !errors.Is(err, errTempList) { // none of such a list counts
			t.Errorf("%q in the list: the other one: %v", id, err)
		}
		ok(t, os.WriteFile(x.path, list, 0o600))
	}
	check()
}

// Where it clears comes from the list, and not from what the temporary folder is by then.
func TestItClearsWhereItMade(t *testing.T) {
	x := newTemps(t)
	dir := x.has(tempA)
	other, check := victim(t) // it has a folder with the same name
	x.temp = func() string { return other }
	ok(t, x.clear(tempA, looked))
	check()
	if there(dir) {
		t.Error("the folder is still there")
	}

	// A person chooses another temporary folder while the session exists: both go.
	x.temp = nil
	first, second := x.in, newTemp(t)
	for _, in := range []string{first, second} {
		x.temp = func() string { return in }
		dir, err := x.make(tempB)
		ok(t, err)
		if filepath.Dir(filepath.Dir(dir)) != in {
			t.Errorf("it is %s", dir)
		}
		write(t, "x", dir, "a.txt")
	}
	ok(t, x.clear(tempB, looked))
	for _, in := range []string{first, second} {
		if there(filepath.Join(in, tempsName(), tempB)) {
			t.Errorf("there is still one in %s", in)
		}
	}
}

// What is not in the list stays, also if it looks like one.
func TestWhatIsNotInTheList(t *testing.T) {
	x := newTemps(t)
	x.has(tempB)
	write(t, "keep", folder(t, x.at(tempA)), "keep.txt")
	check := sameAfter(t, "the folder that is not in the list", x.at(tempA))
	try := func(what string) {
		t.Helper()
		x.clear(tempA, func(dir string) error { t.Errorf("%s: it looked in %s", what, dir); return nil })
		check()
	}
	try("another one is in the list")
	ok(t, os.Remove(x.path))
	try("no list")
	x.lists(map[string]tempsOf{})
	try("an empty list")
	if dir, err := x.make(tempA); !errors.Is(err, errTempOther) || dir != "" { // else it would be in the list from now on
		t.Errorf("made %q, %v", dir, err)
	}
	try("after that")
}

// A list that Workmate did not write like this clears nothing, and what it held can still be seen.
func TestADamagedListOfTemporaryFolders(t *testing.T) {
	other, outside := victim(t)
	in := func(text string) string { b, _ := json.Marshal(text); return string(b) }
	for what, text := range map[string]string{
		"empty":                 "",
		"zeros":                 strings.Repeat("\x00", 80),
		"cut off":               `{"` + tempA + `": {"in": ["`,
		"nothing":               "null",
		"a list":                "[]",
		"another kind":          `{"` + tempA + `": "x"}`,
		"of something else":     `{"server": "workmate", "name": "pc"}`,
		"no folder":             `{"` + tempA + `": {}}`,
		"a folder from here":    `{"` + tempA + `": {"in": ["."]}}`,
		"a way up in it":        `{"` + tempA + `": {"in": [` + in(other+string(filepath.Separator)+"deep"+string(filepath.Separator)+"..") + `]}}`,
		"one is right":          `{"` + tempA + `": {"in": [` + in(other) + `]}, "x": {"in": [` + in(other) + `]}}`,
		"on the network":        `{"` + tempA + `": {"in": ["\\\\127.0.0.1\\none\\temp"]}}`,
		"right, and then wrong": `{"` + tempA + `": {"in": [` + in(other) + `]}} x`,
	} {
		t.Run(what, func(t *testing.T) {
			x := newTemps(t)
			x.has(tempA)
			ok(t, os.WriteFile(x.path, []byte(text), 0o600))
			check := sameAfter(t, "the folder of the session", x.at(tempA))
			if err := x.clear(tempA, looked); !errors.Is(err, errTempList) {
				t.Errorf("clearing: %v", err)
			}
			check()
			outside()
			if b, err := os.ReadFile(x.path); err != nil || string(b) != text {
				t.Errorf("the list is %q, %v", b, err)
			}
			if len(x.said) != 1 || !strings.Contains(x.said[0], "damaged") {
				t.Errorf("the log has %q", x.said)
			}

			// A new session still gets one, and the old list is beside the new one.
			if _, err := x.make(tempB); err != nil || !x.listed(tempB) {
				t.Fatalf("a new one: %v", err)
			}
			kept, _ := filepath.Glob(filepath.Join(filepath.Dir(x.path), "temps-damaged-*.json"))
			if len(kept) != 1 {
				t.Fatalf("kept are %q", kept)
			}
			if b, err := os.ReadFile(kept[0]); err != nil || string(b) != text {
				t.Errorf("kept is %q, %v", b, err)
			}
			ok(t, x.clear(tempA, looked))
			check()
		})
	}
}

// A list that cannot be read now is not damaged, so it stays in its place.
func TestAListOfTemporaryFoldersThatCannotBeRead(t *testing.T) {
	x := newTemps(t)
	ok(t, os.Mkdir(x.path, 0o700))
	if dir, err := x.make(tempA); err == nil || errors.Is(err, errTempList) || there(x.at(tempA)) {
		t.Errorf("made %q, %v", dir, err)
	}
	if err := x.clear(tempA, looked); err == nil || !there(x.path) {
		t.Errorf("clearing: %v", err)
	}
}

// A link in the place of the folder, or on the way to it, leads nowhere. One in it goes, and not
// what it points to.
func TestLinksAndTemporaryFolders(t *testing.T) {
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			for what, place := range map[string]func(x *tempTest) string{
				"as the folder":       func(x *tempTest) string { return x.at(tempA) },
				"as the one around":   func(x *tempTest) string { return filepath.Dir(x.at(tempA)) },
				"as that of a person": func(x *tempTest) string { return x.in },
			} {
				t.Run(what, func(t *testing.T) {
					x := newTemps(t)
					top := folder(t, newTemp(t), "temp") // it can get another name
					x.in = top
					x.has(tempA)
					other, outside := victim(t)
					at, to := place(x), other
					switch what {
					case "as the folder":
						to = filepath.Join(other, tempsName(), tempA)
					case "as the one around":
						to = filepath.Join(other, tempsName())
					}
					ok(t, os.Rename(at, at+"-was"))
					check := sameAfter(t, "what the session had", at+"-was")
					link(t, to, at)
					if err := x.clear(tempA, func(string) error { t.Error("it looked there"); return nil }); !errors.Is(err, errTempAway) {
						t.Errorf("clearing: %v", err)
					}
					outside()
					check()
					if !there(at) || !x.listed(tempA) || len(x.said) != 1 {
						t.Errorf("the link or the list is gone, or the log has %q", x.said)
					}
					if what != "as that of a person" { // that one may be a link: then the folder is really elsewhere
						if dir, err := x.make(tempA); !errors.Is(err, errTempAway) || dir != "" {
							t.Errorf("made %q, %v", dir, err)
						}
						outside()
					}
				})
			}
			t.Run("in the folder", func(t *testing.T) {
				x := newTemps(t)
				x.has(tempA)
				other, outside := victim(t)
				next := sameAfter(t, "the neighbour", x.has(tempB))
				link(t, other, x.at(tempA, "out"))
				link(t, filepath.Join(other, "deep"), x.at(tempA, "deep", "out"))
				link(t, x.at(tempB), x.at(tempA, "deep", "er", "next"))
				link(t, x.at(tempA), x.at(tempA, "deep", "round"))
				ok(t, x.clear(tempA, looked))
				outside()
				next()
				if there(x.at(tempA)) {
					t.Error("the folder is still there")
				}
			})
			t.Run("behind a link from the start", func(t *testing.T) {
				x := newTemps(t)
				at := filepath.Join(newTemp(t), "temp")
				link(t, x.in, at)
				x.temp = func() string { return at }
				x.has(tempA) // it has the real place
				ok(t, x.clear(tempA, looked))
				if there(x.at(tempA)) {
					t.Error("the folder is still there")
				}
			})
		})
	}
}

// What takes the place of the folder after the look is not what was looked at.
func TestASwapAfterTheLook(t *testing.T) {
	for what, swap := range map[string]func(t *testing.T, other, at string){
		"a link":         linkAt,
		"another folder": func(t *testing.T, other, at string) { ok(t, os.Rename(filepath.Join(other, tempsName(), tempA), at)) },
	} {
		t.Run(what, func(t *testing.T) {
			x := newTemps(t)
			dir := x.has(tempA)
			other, outside := victim(t)
			mine := func() {}
			err := x.clear(tempA, func(at string) error {
				if at != dir {
					t.Errorf("it looks in %s", at)
				}
				if err := os.Rename(dir, dir+"-was"); err != nil {
					// Windows gives no other name to a folder that is open, so nobody can swap it
					// meanwhile. Then the test takes the way that is left.
					t.Skip(err)
				}
				mine = sameAfter(t, "what was looked at", dir+"-was")
				swap(t, other, dir)
				return nil
			})
			if !errors.Is(err, errTempAway) {
				t.Errorf("it says %v", err)
			}
			mine()
			if what == "a link" {
				outside()
			} else if !there(filepath.Join(dir, "keep.txt")) {
				t.Error("the other folder is gone")
			}
		})
	}
}

// A program goes on swapping folders for links while they are cleared.
func TestSwapsWhileItClears(t *testing.T) {
	x := newTemps(t)
	other, outside := victim(t)
	swaps := 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		dir, err := x.make(tempA)
		ok(t, err)
		for _, name := range []string{"a", "b", "c", "d"} {
			for _, more := range []string{"1", "2", "3"} {
				write(t, "x", folder(t, dir, name, "deep", more), "x.txt")
			}
		}
		stop, done := make(chan bool), make(chan int)
		go func() {
			n := 0
			for i := 0; ; i++ {
				select {
				case <-stop:
					done <- n
					return
				default:
				}
				at := filepath.Join(dir, string(rune('a'+i%4)))
				if i%2 == 1 {
					at = filepath.Join(at, "deep")
				}
				if os.Rename(at, at+"-was") == nil && tryLink(t, other, at) == nil {
					n++
				}
			}
		}()
		err = x.clear(tempA, looked)
		for errors.Is(err, errTempInUse) && time.Now().Before(end) { // it is, by that program
			err = x.clear(tempA, looked)
		}
		close(stop)
		swaps += <-done
		if outside(); t.Failed() {
			t.Fatalf("after %d swaps", swaps)
		}
		if err := x.clear(tempA, looked); err != nil || there(dir) {
			t.Fatalf("after the swaps: %v", err)
		}
	}
	if swaps == 0 {
		t.Error("the test proves nothing")
	}
}

// Nothing goes before somebody looked what is in it, and no stays no.
func TestTheLookComesFirst(t *testing.T) {
	x := newTemps(t)
	dir := x.has(tempA)
	check := sameAfter(t, "the folder", dir)
	if err := x.clear(tempA, nil); !errors.Is(err, errTempBlind) {
		t.Errorf("without a look: %v", err)
	}
	why := errors.New("there is work in it")
	if err := x.clear(tempA, func(at string) error {
		if at != dir {
			t.Errorf("it looks in %s", at)
		}
		check()
		return why
	}); !errors.Is(err, why) || errors.Is(err, errTempInUse) {
		t.Errorf("with work in it: %v", err)
	}
	check()
	if !x.listed(tempA) {
		t.Error("the list forgot it")
	}
	ok(t, x.clear(tempA, looked))
}

// Of another user is what has another owner.
func TestATemporaryFolderOfAnotherUser(t *testing.T) {
	x := newTemps(t)
	x.has(tempA)
	check := sameAfter(t, "the temporary folder", x.in)
	isSomebodyElse(t)
	for _, id := range []string{tempA, tempB} { // the folder itself, and the one around it
		if dir, err := x.make(id); !errors.Is(err, errTempOwner) || dir != "" {
			t.Errorf("made %q, %v", dir, err)
		}
	}
	if err := x.clear(tempA, looked); !errors.Is(err, errTempOwner) {
		t.Errorf("clearing: %v", err)
	}
	check()
	if !x.listed(tempA) {
		t.Error("the list forgot it")
	}
}

// Wherever it is cut off, the next time it is right, and nothing of others goes.
func TestACrashWithATemporaryFolder(t *testing.T) {
	t.Run("made and not in the list", func(t *testing.T) {
		x := newTemps(t)
		folder(t, x.at(tempA))
		x.clear(tempA, looked)
		if !there(x.at(tempA)) {
			t.Error("it is gone, and nobody knows that it was ours")
		}
		x.has(tempA) // it is empty, so the session can have it
		ok(t, x.clear(tempA, looked))
		if there(x.at(tempA)) {
			t.Error("it is still there")
		}
	})
	t.Run("cleared and still in the list", func(t *testing.T) {
		x := newTemps(t)
		x.has(tempA)
		ok(t, os.RemoveAll(x.at(tempA)))
		ok(t, x.clear(tempA, looked))
		if x.listed(tempA) {
			t.Error("it is still in the list")
		}
	})
	t.Run("all of them are gone", func(t *testing.T) {
		x := newTemps(t)
		x.has(tempA)
		ok(t, os.RemoveAll(filepath.Dir(x.at(tempA))))
		ok(t, x.clear(tempA, looked))
		x.has(tempA)
	})
	t.Run("half cleared", func(t *testing.T) {
		x := newTemps(t)
		x.has(tempA)
		ok(t, os.Remove(x.at(tempA, "deep", "er", "b.txt")))
		ok(t, x.clear(tempA, looked))
		if there(x.at(tempA)) || x.listed(tempA) {
			t.Error("it is still there")
		}
	})
	t.Run("the disk does not take the list", func(t *testing.T) {
		x := newTemps(t)
		full := errors.New("no room")
		refuses := func() func() {
			return store.Refuse(func(path string) error {
				if path == x.path {
					return full
				}
				return nil
			})
		}
		again := refuses()
		defer func() { again() }()
		if dir, err := x.make(tempA); !errors.Is(err, full) || dir != "" || there(x.at(tempA)) {
			t.Errorf("made %q, %v", dir, err)
		}
		again()
		x.has(tempA)
		again = refuses()
		if err := x.clear(tempA, looked); !errors.Is(err, full) || there(x.at(tempA)) {
			t.Errorf("clearing: %v", err)
		}
		again()
		if !x.listed(tempA) {
			t.Error("the list changed")
		}
		ok(t, x.clear(tempA, looked))
		if x.listed(tempA) {
			t.Error("it is still in the list")
		}
	})
}

// Many at once make and clear the same one, and one beside it stays.
func TestManyWithOneTemporaryFolder(t *testing.T) {
	x := newTemps(t)
	next := sameAfter(t, "the neighbour", x.has(tempB))
	again := &ownTemps{path: x.path, temp: x.temp} // as another app with the same settings
	var all sync.WaitGroup
	for i := range 12 {
		all.Go(func() {
			for range 10 {
				if i%2 == 0 {
					if dir, err := x.make(tempA); err != nil || dir != x.at(tempA) {
						t.Errorf("made %q, %v", dir, err)
					}
				} else if err := x.clear(tempA, looked); err != nil {
					t.Errorf("clearing: %v", err)
				}
			}
		})
	}
	all.Wait()
	next()
	if !x.listed(tempB) {
		t.Error("the list lost the neighbour")
	}
	x.has(tempA)
	for range 6 { // these have no lock together, so one can find what the other is at
		all.Go(func() { x.clear(tempA, looked) })
		all.Go(func() { again.clear(tempA, looked) })
	}
	all.Wait()
	next()
	ok(t, x.clear(tempA, looked))
	if there(x.at(tempA)) || !x.listed(tempB) {
		t.Error("it is still there, or the list lost the neighbour")
	}
}

// If there can be no folder, the caller hears it, and nothing is noted.
func TestNoTemporaryFolder(t *testing.T) {
	for what, in := range map[string]func(x *tempTest) string{
		"it is gone":          func(x *tempTest) string { return filepath.Join(x.in, "gone") },
		"it is a file":        func(x *tempTest) string { return filepath.FromSlash(write(t, "x", x.in, "file")) },
		"nothing":             func(x *tempTest) string { return "" },
		"not a whole path":    func(x *tempTest) string { return "temp" },
		"a file has the name": func(x *tempTest) string { write(t, "x", x.in, tempsName()); return x.in },
	} {
		t.Run(what, func(t *testing.T) {
			x := newTemps(t)
			at := in(x)
			x.temp = func() string { return at }
			if dir, err := x.make(tempA); err == nil || dir != "" {
				t.Errorf("made %q, %v", dir, err)
			}
			if there(x.path) {
				t.Error("there is a list")
			}
		})
	}
	// Its disk can be out of the computer now, so the list keeps it.
	x := newTemps(t)
	x.in = folder(t, x.in, "stick")
	x.has(tempA)
	ok(t, os.Rename(x.in, x.in+"-out"))
	if err := x.clear(tempA, looked); err == nil {
		t.Error("the whole temporary folder is not there, and it says that the one of the session is gone")
	}
	ok(t, os.Rename(x.in+"-out", x.in))
	if !x.listed(tempA) {
		t.Error("the list forgot it")
	}
	ok(t, x.clear(tempA, looked))
}

// A session can close files and folders for itself, and they go all the same.
func TestReadOnlyInATemporaryFolder(t *testing.T) {
	x := newTemps(t)
	dir := x.has(tempA)
	for _, at := range []string{filepath.Join(dir, "a.txt"), filepath.Join(dir, "deep", "er", "b.txt")} {
		ok(t, os.Chmod(at, 0o400))
	}
	shut := folder(t, dir, "shut")
	write(t, "x", shut, "c.txt")
	ok(t, os.Chmod(shut, 0))
	ok(t, os.Chmod(filepath.Join(dir, "deep", "er"), 0o500))
	ok(t, os.Chmod(dir, 0o500))
	ok(t, x.clear(tempA, looked))
	if there(dir) {
		t.Error("it is still there")
	}
}
