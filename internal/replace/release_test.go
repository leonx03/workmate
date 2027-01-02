package replace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/wire"
)

// A release of these tests is signed with a key that is made for this run. The processes
// that the tests start get the public half in their environment. Only the code of the
// tests reads that; in the program that people get no such way is there.
const (
	testKey   = "WORKMATE_TEST_RELEASE_KEY"
	testOwn   = "WORKMATE_TEST_OWN_KEY" // a second key, for a build that trusts both
	testTimes = "WORKMATE_TEST_TIMES"   // the time of the commit of each stand-in, by its role
)

var (
	signer ed25519.PrivateKey
	// releaseOf are the names of the releases that the stand-ins of real_test.go are.
	releaseOf = map[string]string{"old": "2026.12.01", "new": "2026.12.28", "ends": "2026.12.28", "alone-old": "2026.12.01", "alone-new": "2026.12.28", "alone-ends": "2026.12.28"}
	// timesOf are the times of the others. The program of a test has none by itself.
	timesOf = map[string]string{"old": "2026-12-01T12:00:00Z", "new": "2026-12-28T12:00:00Z", "ends": "2026-12-28T12:00:00Z", "later": "2026-12-30T12:00:00Z"}
)

// trustsTheTest makes the key in the first process, and takes it over in all others.
func trustsTheTest() {
	if os.Getenv(testKey) == "" {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			panic(err)
		}
		signer = priv
		times, _ := json.Marshal(timesOf)
		os.Setenv(testKey, hex.EncodeToString(pub))
		os.Setenv(testTimes, string(times))
	}
	pub, err := hex.DecodeString(os.Getenv(testKey))
	if err != nil {
		panic(err)
	}
	keys := release.Keys{"test": pub}
	if more := os.Getenv(testOwn); more != "" {
		if keys["own"], err = hex.DecodeString(more); err != nil {
			panic(err)
		}
	}
	ready.Keys = func() (release.Keys, error) { return keys, nil }
	built = func(path string) (*debug.BuildInfo, error) {
		var times map[string]string
		json.Unmarshal([]byte(os.Getenv(testTimes)), &times)
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.time", Value: times[roleOf(path)]}}}, nil
	}
}

func programOf(t *testing.T, role string) []byte {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	return append(b, tail+role...)
}

func contentOf(b []byte) release.Content {
	return release.Content{Size: int64(len(b)), Sum: hashOf(b)}
}

// draft is a release as GitHub has it, before it is signed: a folder with its files.
type draft struct {
	t    *testing.T
	dir  string
	list release.List
}

func newDraft(t *testing.T, dir, version string, at time.Time, app, update []byte) *draft {
	t.Helper()
	n, err := release.Number(version)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d := &draft{t, dir, release.List{Repo: release.Repo, Version: version, Number: n, Commit: strings.Repeat("c", 40), Time: at}}
	// As internal/release/make does it: first the app for who installs it for the first
	// time, which is not in this folder, and those of another system are there too.
	d.list.Files = []release.File{{Name: "app-plain", For: ready.ForApp, System: ready.System, Content: contentOf(app)},
		{Name: "other.zst", For: ready.ForApp, System: "plan9/amd64", Content: contentOf([]byte("x")), Unpacked: &release.Content{Size: 1, Sum: hashOf([]byte("x"))}}}
	for use, b := range map[string][]byte{ready.ForApp: app, ready.ForUpdate: update} {
		d.adds(use, b)
	}
	return d
}

// adds packs a program and puts it in the list.
func (d *draft) adds(use string, b []byte) {
	d.t.Helper()
	w, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		d.t.Fatal(err)
	}
	defer w.Close()
	pack, plain := w.EncodeAll(b, nil), contentOf(b)
	d.puts(use+".zst", pack)
	d.list.Files = append(d.list.Files, release.File{Name: use + ".zst", For: use, System: ready.System, Content: contentOf(pack), Unpacked: &plain})
}

func (d *draft) puts(name string, b []byte) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, name), b, 0o600); err != nil {
		d.t.Fatal(err)
	}
}

func (d *draft) file(use string) *release.File {
	i := slices.IndexFunc(d.list.Files, func(f release.File) bool { return f.Name == use+".zst" })
	return &d.list.Files[i]
}

// signs gives the path of release.signed.
func (d *draft) signs() string { return d.signsWith("test", signer) }

func (d *draft) signsWith(name string, key ed25519.PrivateKey) string {
	d.t.Helper()
	b, err := release.Sign(d.list, name, key)
	if err != nil {
		d.t.Fatal(err)
	}
	d.puts(release.Signed, b)
	return filepath.Join(d.dir, release.Signed)
}

var dayOf = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// small is a release of which the programs never run.
func (p *place) small(version string, at time.Time) *draft {
	return newDraft(p.t, filepath.Join(p.dir, "release "+version), version, at, []byte("app of "+version), []byte("program of "+version))
}

func (p *place) takes(want int, says, list string, more ...string) {
	p.t.Helper()
	if out := p.update(want, append([]string{"-ready", "-release", list, "-app", p.app}, more...)...); !strings.Contains(out, says) {
		p.t.Errorf("want %q, got %s", says, out)
	}
}

func (p *place) seen() int64 {
	p.t.Helper()
	n, err := ready.Seen(p.set)
	if err != nil {
		p.t.Error(err)
	}
	return n
}

// The app of before knows nothing of releases: it starts the program as presses does, and
// does not say which release it is. Then the time of its commit counts.
func TestARelease(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"new", "ends"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, role)
			p.open()
			d := newDraft(t, filepath.Join(p.dir, "a release"), "2026.12.28", dayOf, programOf(t, role), programOf(t, "updater"))
			p.takes(exitDone, "Workmate 2026.12.28 is ready", d.signs())
			x := p.offer()
			if x.Version != "ccccccc" || x.List == nil || x.List.Version != "2026.12.28" || p.seen() != 2026122801 || roleOf(p.app) != "old" || p.has("replace.json") != "" {
				t.Fatalf("%+v", x)
			}
			// What it uses is its own copy, and not the folder with the files.
			if err := os.RemoveAll(d.dir); err != nil {
				t.Fatal(err)
			}
			c := exec.Command(x.Program.Path, "-go", x.ID, "-settings", p.set, "-apart")
			c.Env = p.env()
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if role == "ends" {
				p.ends(outcomeBack)
				p.check("old", outcomeBack)
				if p.offer().ID != x.ID {
					t.Error("nobody can try it again")
				}
				return
			}
			p.ends(outcomeNew)
			p.check("new", outcomeNew)
			if p.has("offer.json") != "" {
				t.Error("it is ready still")
			}
		})
	}
}

func TestAReleaseThatIsRefused(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := roleOf(p.app)
	changes := func(name string) func(*draft) {
		return func(d *draft) {
			b, err := os.ReadFile(filepath.Join(d.dir, name))
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)/2] ^= 1
			d.puts(name, b)
		}
	}
	nothing := func(*draft) {}
	for i, x := range []struct {
		what, says string
		before     func(*draft) // the owner signs it like this
		after      func(*draft)
		more       []string
	}{
		{"the list changed", "not signed", nothing, changes(release.Signed), nil},
		{"the app changed", "app.zst is not the file", nothing, changes("app.zst"), nil},
		{"the program changed", "update.zst is not the file", nothing, changes("update.zst"), nil},
		{"the app is larger", "app.zst is not the file", nothing, func(d *draft) { d.puts("app.zst", make([]byte, 1<<20)) }, nil},
		{"the app is cut off", "app.zst is not the file", nothing, func(d *draft) { d.puts("app.zst", []byte("a")) }, nil},
		{"the app is not there", "app.zst", nothing, func(d *draft) { os.Remove(filepath.Join(d.dir, "app.zst")) }, nil},
		{"more comes out of it", "not what the release says", func(d *draft) { d.file(ready.ForApp).Unpacked.Size-- }, nothing, nil},
		{"less comes out of it", "not what the release says", func(d *draft) { d.file(ready.ForApp).Unpacked.Size++ }, nothing, nil},
		{"something else comes out of it", "not what the release says", func(d *draft) { d.file(ready.ForApp).Unpacked.Sum = hashOf(nil) }, nothing, nil},
		{"no pack at all", "not what the release says", func(d *draft) {
			d.puts("app.zst", []byte("no pack"))
			d.file(ready.ForApp).Content = contentOf([]byte("no pack"))
		}, nothing, nil},
		{"nothing for this system", "no packed app", func(d *draft) { d.file(ready.ForApp).System = "plan9/arm" }, nothing, nil},
		{"no program that updates", "no packed update", func(d *draft) { d.file(ready.ForUpdate).For = "other" }, nothing, nil},
		{"the release that runs", "not newer", nothing, nothing, []string{"-running", "2026.12.28"}},
		{"a later one runs", "not newer", nothing, nothing, []string{"-running", "2026.12.28.2"}},
		{"the app is of the same commit", "not newer", func(d *draft) { d.list.Time = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }, nothing, nil},
		{"no name of a release", "-running", nothing, nothing, []string{"-running", "mine"}},
		{"with -new", "takes the place of -new", nothing, nothing, []string{"-new", p.fresh}},
		{"with -commit", "takes the place of -new", nothing, nothing, []string{"-commit", "abc"}},
	} {
		d := newDraft(t, filepath.Join(p.dir, fmt.Sprint("release ", i)), "2026.12.28", dayOf, []byte("the app"), []byte("the program"))
		x.before(d)
		list := d.signs()
		x.after(d)
		t.Log(x.what)
		p.takes(exitCannot, x.says, list, x.more...)
		if p.has("offer.json") != "" || p.seen() != 0 {
			t.Errorf("%s: %s, seen %d", x.what, p.has("offer.json"), p.seen())
		}
		if is(ready.Releases(p.set), "2026.12.28/"+release.Signed) {
			t.Errorf("%s: its list is there", x.what)
		}
	}
	if out := p.update(exitCannot, append(p.appArgs(), "-running", "2026.12.28")...); !strings.Contains(out, "belongs to -release") {
		t.Error(out)
	}
	if roleOf(p.app) != was || p.has("replace.json") != "" {
		t.Error("something was replaced")
	}
}

// A build that trusts only the first key takes nothing of the second one. One that trusts both,
// as the release in between does, puts it ready and replaces the app with it.
func TestAReleaseOfASecondKey(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	pub, own, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	between := p.small("2026.12.27", dayOf.Add(-time.Hour)).signs()
	list := newDraft(t, filepath.Join(p.dir, "a second key"), "2026.12.28", dayOf, programOf(t, "new"), programOf(t, "updater")).signsWith("own", own)
	p.takes(exitDone, "Workmate 2026.12.27 is ready", between)
	id := p.offer().ID
	p.takes(exitCannot, "not signed", list)
	if p.offer().ID != id || p.seen() != 2026122701 {
		t.Errorf("what was ready is gone, or the refused one counts: seen %d", p.seen())
	}

	trusts := testOwn + "=" + hex.EncodeToString(pub)
	if b, err := p.command([]string{trusts}, "-ready", "-release", list, "-app", p.app).CombinedOutput(); err != nil || !strings.Contains(string(b), "Workmate 2026.12.28 is ready") {
		t.Fatalf("%v: %s", err, b)
	}
	var x ready.Offer // this process trusts only the first key, so Read would refuse it
	if err := json.Unmarshal([]byte(p.has("offer.json")), &x); err != nil {
		t.Fatal(err)
	}
	// The program that presses starts trusts only the first key.
	if out := p.presses(exitCannot, x.ID); !strings.Contains(out, "not signed") || roleOf(p.app) != "old" || p.has("replace.json") != "" {
		t.Fatalf("a build that does not trust the key went on: %s", out)
	}
	c := exec.Command(x.Program.Path, "-go", x.ID, "-settings", p.set, "-apart")
	c.Env = p.env(trusts)
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	p.ends(outcomeNew)
	p.check("new", outcomeNew)
}

// The highest number that was proved may come again, and a lower one never.
func TestOnlyANewerReleaseIsPutReady(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	first, second := p.small("2026.12.27", dayOf.Add(-time.Hour)).signs(), p.small("2026.12.28", dayOf).signs()
	p.takes(exitDone, "is ready", first)
	p.takes(exitDone, "is ready", second)
	id := p.offer().ID
	if is(ready.Releases(p.set), "2026.12.27") || p.seen() != 2026122801 {
		t.Errorf("the release of before is there still, seen %d", p.seen())
	}
	p.takes(exitCannot, "not newer", first)
	if p.offer().ID != id {
		t.Error("what was ready is not there any more")
	}
	p.takes(exitDone, "is ready", second)

	// One that was proved since is higher: what is ready may not begin any more.
	x := p.offer()
	if err := ready.Saw(p.set, 2026122901); err != nil {
		t.Fatal(err)
	}
	p.presses(exitDone, x.ID)
	p.ends(outcomeNothing)
	if s := p.state(); s.Code != exitCannot || !strings.Contains(s.Why, "not newer") || roleOf(p.app) != "old" || slices.Contains(p.server().Asked, "prepare") {
		t.Errorf("%+v", s)
	}
}

func TestAReleaseThatChangedIsNotPutThere(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	p.takes(exitDone, "is ready", p.small("2026.12.28", dayOf).signs())
	x := p.offer()
	refused := func(what, says string) {
		t.Helper()
		if out := p.presses(exitCannot, x.ID); !strings.Contains(out, says) {
			t.Errorf("%s: %s", what, out)
		}
		if roleOf(p.app) != "old" || linked(p.at) != was || p.has("replace.json") != "" || len(p.server().Asked) > 0 && slices.Contains(p.server().Asked, "prepare") {
			t.Fatalf("%s: something began", what)
		}
	}
	for _, f := range []ready.File{x.New, x.Program, *x.Release} {
		b, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		c := bytes.Clone(b)
		c[len(c)-1] ^= 1
		os.WriteFile(f.Path, c, 0o700)
		says := "changed after"
		if f == *x.Release {
			says = "not signed"
		}
		refused(f.Path, says)
		os.WriteFile(f.Path, b, 0o700)
	}
	// A list of another version, that is signed too and has its right hash in the offer.
	list, err := ready.Of(p.small("2026.12.29", dayOf.Add(time.Hour)).signs())
	if err != nil {
		t.Fatal(err)
	}
	y := x
	y.Release = &list
	if err := y.Write(p.set); err != nil {
		t.Fatal(err)
	}
	refused("a list of another version", "not in the release")
}

func TestAnOwnBuildThatIsReady(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	list := p.small("2026.12.28", dayOf).signs()
	own := func(role string) string {
		t.Helper()
		at := filepath.Join(p.dir, role+".exe")
		stand(t, at, role)
		p.update(exitDone, "-app", p.app, "-new", at, "-ready")
		return p.offer().ID
	}
	id := own("later")
	p.takes(exitDone, "that stays", list)
	if p.offer().ID != id || p.seen() != 0 || is(p.set, "releases") {
		t.Errorf("%+v", p.offer())
	}
	b, _ := os.ReadFile(filepath.Join(p.dir, "later.exe"))
	os.WriteFile(filepath.Join(p.dir, "later.exe"), append(b, ' '), 0o700)
	p.takes(exitDone, "2026.12.28 is ready", list) // the other one cannot be put there any more
	for _, role := range []string{"new", "mute"} { // of the same commit, and one that does not say when
		own(role)
		p.takes(exitDone, "2026.12.28 is ready", list)
		if p.offer().List == nil {
			t.Errorf("%s: %+v", role, p.offer())
		}
	}
	// A person can still put an own build in the place of a release.
	if own("new"); p.offer().List != nil {
		t.Errorf("%+v", p.offer())
	}
}

// ---- With the real app and the real server ----

func (o *office) release(fresh string) (list string) {
	o.Helper()
	return newDraft(o.T, filepath.Join(o.dir, "a release"), "2026.12.28", dayOf, programOf(o.T, "real-"+fresh), programOf(o.T, "updater")).signs()
}

// putsReady lets the program of today put it ready, as the owner does by hand.
func (o *office) putsReady(list, server string) *ready.Offer {
	o.Helper()
	updater := filepath.Join(o.dir, "updater.exe")
	stand(o.T, updater, "updater")
	args := append(o.args(server)[1:], "-app", o.app, "-ready", "-release", list, "-running", "2026.12.01")
	if out, err := o.env(exec.Command(updater, args...)).CombinedOutput(); err != nil {
		o.Fatalf("%v %s", err, out)
	}
	x, err := ready.Read(o.set)
	if err != nil || x == nil || x.List == nil {
		o.Fatalf("%+v %v", x, err)
	}
	return x
}

// told waits until the server heard of a version that was put ready. The app links anew to
// tell that, and no update can begin just then. The button waits for it by itself.
func (o *office) told(id string) {
	o.Helper()
	o.soon("the server hears of the version", func() bool {
		ctx, cancel := context.WithTimeout(o.Context(), 5*time.Second)
		defer cancel()
		r, err := http.NewRequestWithContext(ctx, "GET", "http://workmate/api/live", nil)
		if err != nil {
			o.Fatal(err)
		}
		resp, err := (&http.Client{Transport: peer{"phone", o.far}}).Do(r)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		in := bufio.NewScanner(resp.Body)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			var s wire.State
			if v, ok := strings.CutPrefix(in.Text(), "data: "); ok && json.Unmarshal([]byte(v), &s) == nil && len(s.Computers) > 0 {
				return slices.ContainsFunc(s.Computers, func(c wire.Computer) bool { return c.Offer != nil && c.Offer.ID == id })
			}
		}
		return false
	})
}

// The app shows a release, a person presses the button, and the program of the release
// itself does the rest. The app says which release it is: its file has no time here.
func TestRealRelease(t *testing.T) {
	for _, x := range []struct{ name, old, fresh, server, outcome, app string }{
		{"app and server", "old", "new", "newer", outcomeNew, "new"},
		{"it ends at once", "old", "ends", "newer", outcomeBack, "old"},
		{"alone", "alone-old", "alone-new", "", outcomeNew, "alone-new"},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, x.old, x.fresh)
			o.works()
			offer := o.putsReady(o.release(x.fresh), x.server)
			os.Remove(filepath.Join(o.far, "pressed"))
			b, _ := json.Marshal(map[string]string{"do": wire.UpdateStart, "offer": offer.ID})
			whole(filepath.Join(o.far, "press"), b)
			o.soon("the window answers", func() bool { b, _ = os.ReadFile(filepath.Join(o.far, "pressed")); return len(b) > 0 })
			if string(b) != "204" {
				t.Fatalf("the window says %s", b)
			}
			o.soon("the sessions are held", func() bool { return o.status().Phase == wire.UpdateHolding })
			os.WriteFile(filepath.Join(o.dir, "notes", "go-a"), nil, 0o600)
			o.soon("it is over", func() bool { s := ready.Last(o.set); return s.Step == ready.Over && s.Offer == offer.ID })
			o.once("slow a", "quick b", "quick c")
			o.is(x.app, x.outcome)
			if is(o.set, "offer.json") != (x.outcome == outcomeBack) {
				t.Error("it is ready still, or not any more")
			}
			if want := map[string]string{outcomeNew: "newer", outcomeBack: "old"}[x.outcome]; x.server != "" && o.status().Server != want {
				t.Errorf("the server is %s", o.status().Server)
			}
		})
	}
}

// Cut off halfway, the release itself can be in place already. It is repaired all the
// same, although that release is not newer than itself.
func TestRealReleaseCutOff(t *testing.T) {
	for at, x := range map[string]struct {
		app, outcome string
		code         int
	}{"closed": {"old", outcomeBack, exitBack}, "swapped": {"new", outcomeNew, exitDone}, "started": {"new", outcomeNew, exitDone}} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, "old", "new")
			o.works()
			offer := o.putsReady(o.release("new"), "")
			o.told(offer.ID)
			goes := []string{"update", "-go", offer.ID, "-settings", o.set, "-running", "2026.12.01"}
			off := filepath.Join(o.far, "power off")
			os.WriteFile(off, nil, 0o600)
			o.update(99, cutAt+"="+at, goes)
			for list, _ := runsFrom(o.app); len(list) > 0; list, _ = runsFrom(o.app) {
				end(list[0])
				time.Sleep(20 * time.Millisecond)
			}
			os.Remove(off)
			o.start()
			o.once("slow a", "quick b", "quick c")
			o.update(x.code, "", append(goes[:5:5], "-running", releaseOf[x.app]))
			o.is(x.app, x.outcome)
		})
	}
}

// The same without a person after the cut: the app that starts then lets the release end
// it. No command of a person is in it, as with what the app puts ready itself. After that
// the next release can be put ready.
func TestRealCutOffEndsByItself(t *testing.T) {
	for at, x := range map[string]struct{ fresh, app, outcome string }{
		"wrote waiting":   {"alone-new", "alone-old", ""}, // nothing was replaced, so there is nothing to end
		"wrote app":       {"alone-new", "alone-old", outcomeBack},
		"closed":          {"alone-new", "alone-old", outcomeBack},
		"swapped":         {"alone-new", "alone-new", outcomeNew},
		"started":         {"alone-new", "alone-new", outcomeNew},
		"swapped#2":       {"alone-ends", "alone-old", outcomeBack}, // on the way back
		"wrote over":      {"alone-new", "alone-new", outcomeNew},
		"wrote goingBack": {"alone-ends", "alone-ends", ""}, // this app does not start, so nobody can end it by itself
	} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, "alone-old", x.fresh)
			o.works()
			offer := o.putsReady(o.release(x.fresh), "")
			o.told(offer.ID)
			off := filepath.Join(o.far, "power off")
			if x.fresh == "alone-new" && at != "wrote over" { // there the new app has to do something first
				os.WriteFile(off, nil, 0o600)
			}
			goes := []string{"update", "-go", offer.ID, "-settings", o.set, "-running", "2026.12.01"}
			if at == "wrote waiting" {
				os.WriteFile(filepath.Join(o.dir, "notes", "go-a"), nil, 0o600) // it is cut off before anything is held
			}
			o.update(99, cutAt+"="+at, goes)
			steps := []string{"slow a", "quick b", "quick c"}
			if at == "wrote waiting" || at == "wrote over" {
				// An app is at work here. Ended in the middle of a turn, that turn waits for a
				// person, as after any power cut, and nobody is here to let it go on.
				o.once(steps...)
			}
			for list, _ := runsFrom(o.app); len(list) > 0; list, _ = runsFrom(o.app) {
				end(list[0])
				time.Sleep(20 * time.Millisecond)
			}
			os.Remove(off)
			if at == "wrote goingBack" { // a person still can, in the way of before
				o.update(exitBack, "", goes)
				o.is("alone-old", outcomeBack)
				return
			}
			was := ready.Last(o.set)
			o.start()
			ended := func() bool {
				free, err := lock(filepath.Join(o.set, "replace.lock"))
				if err == nil {
					free()
				}
				return err == nil && ready.Last(o.set).Step == ready.Over
			}
			if x.outcome == "" {
				time.Sleep(45 * time.Second) // longer than the app waits before it looks
				if now := ready.Last(o.set); now != was || roleOf(o.app) != "real-"+x.app {
					t.Errorf("an update was begun that nobody asked for: %+v", now)
				}
			} else {
				for began := time.Now(); !ended(); time.Sleep(200 * time.Millisecond) {
					if time.Since(began) > 3*time.Minute {
						t.Fatalf("nothing ends it: %+v", ready.Last(o.set))
					}
				}
				o.is(x.app, x.outcome)
			}
			o.once(steps...)
			// The words of the app for the release after this one.
			list := newDraft(t, filepath.Join(o.dir, "the next"), "2026.12.29", dayOf.Add(time.Hour), programOf(t, "real-alone-next"), programOf(t, "updater")).signs()
			args := []string{"-ready", "-release", list, "-app", o.app, "-settings", o.set, "-running", releaseOf[x.app]}
			if out, err := o.env(exec.Command(filepath.Join(o.dir, "updater.exe"), args...)).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if y, err := ready.Read(o.set); err != nil || y == nil || y.List == nil || y.List.Version != "2026.12.29" {
				t.Errorf("the next release is not ready: %+v %v", y, err)
			}
		})
	}
}
