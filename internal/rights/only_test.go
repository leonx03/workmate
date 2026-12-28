package rights

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// away is a folder that is unlinked from GitHub, with one in it that is open for a
// repository.
func away(change func(*wire.Folder)) []wire.Folder {
	up := work(func(f *wire.Folder) { f.Local = true })
	in := work(func(f *wire.Folder) { f.Path, f.Root, f.OnlyFor = "/w/shop", false, "me/shop" })
	if change != nil {
		change(&in)
	}
	return []wire.Folder{up, in}
}

// What takes the one repository away, or makes it another one, gives more.
func TestAFolderForOneRepository(t *testing.T) {
	was := away(nil)
	if now := Clone(was); !Same(was, now) || now[1].OnlyFor != "me/shop" {
		t.Error("a copy is not the same")
	}
	for _, x := range []struct {
		what          string
		now           []wire.Folder
		same          bool
		wider, looser bool
	}{
		{"nothing", away(nil), true, false, false},
		{"other capitals", away(func(f *wire.Folder) { f.OnlyFor = "Me/Shop" }), false, false, false},
		{"for all of GitHub", away(func(f *wire.Folder) { f.OnlyFor = "" }), false, true, true},
		{"for another one", away(func(f *wire.Folder) { f.OnlyFor = "me/site" }), false, true, true},
		{"closed", away(func(f *wire.Folder) { f.Local = true }), false, false, false},
		{"closed, and for another one", away(func(f *wire.Folder) { f.Local, f.OnlyFor = true, "me/site" }), false, true, true},
		{"like the closed one around it", away(nil)[:1], false, false, false},
	} {
		if Same(was, x.now) != x.same || Alike(was, x.now) != x.same || Wider(was, x.now) != x.wider || Loosens(was, x.now) != x.looser {
			t.Errorf("%s: the same %v, wider %v, loosens %v", x.what, Same(was, x.now), Wider(was, x.now), Loosens(was, x.now))
		}
	}
	shut := away(func(f *wire.Folder) { f.Local = true })
	if !Wider(shut, was) || !Loosens(shut, was) {
		t.Error("opening it again is not wider")
	}
	// Without rules of its own it follows an open one around it.
	open := Clone(was)[:1]
	open[0].Local = false
	if !Wider(was, open) || !Loosens(was, open) {
		t.Error("it can go anywhere, and that is not wider")
	}
	if up := Outer(was, "/w/shop"); up == nil || up.Path != "/w" || Outer(was, "/w") != nil || !Held(up) || !Held(&was[1]) || Held(&open[0]) || Held(nil) {
		t.Errorf("around it is %+v", up)
	}
	// On Windows the rules of Shop count for shop, so they are not those around it.
	win := []wire.Folder{{Path: `C:\w\Shop`}, {Path: `C:\w`, Local: true}, {Path: `C:\w\shopping`}}
	if up := Outer(win, `C:\w\shop`); up == nil || up.Path != `C:\w` {
		t.Errorf("around it is %+v", up)
	}
	if got := Named(win, `c:\W\shop\`); !slices.Equal(got, []string{`C:\w\Shop`}) || len(Named(win, `C:\w\none`)) > 0 {
		t.Errorf("%v", got)
	}
}

func TestReachesOneRepository(t *testing.T) {
	list := away(nil)
	for _, x := range []struct {
		repo string
		at   []string
		want bool
	}{
		{"me/shop", []string{"/w/shop"}, true}, {"ME/shop", []string{"/w/shop/deep"}, true}, {"me/site", []string{"/w/shop"}, false},
		{"me/site", []string{"/x", "/w/shop/deep"}, false}, {"", []string{"/w/shop"}, false}, {"me/site", []string{"/x"}, true},
	} {
		if got := Reaches(list, x.repo, x.at...); got != x.want {
			t.Errorf("%+v: %v", x, got)
		}
	}
}

// What was approved for good about GitHub slept in the unlinked folder, and nobody was
// asked about it for the one that opens.
func TestWhatSleptStaysAsleep(t *testing.T) {
	sleep := []string{"issues me/shop", "pulls me/shop", "comments me/shop", "labels me/shop", "people me/shop", "run git push", "run gh", "run gh pr create"}
	stay := []string{kinds.Any, kinds.Auto, "run go test", "run git commit"}
	begin := away(func(f *wire.Folder) {
		f.Local, f.OnlyFor = false, ""
		f.Always = map[string][]string{"a": slices.Concat(sleep, stay), "": {"land me/shop"}}
	})
	was := Clone(begin)
	now := OnlyTo(begin, "/w/shop", "me/shop")
	if f := Find(now, "/w/shop"); f.OnlyFor != "me/shop" || !slices.Equal(f.Always["a"], stay) || !slices.Equal(f.Always[""], []string{"land me/shop"}) {
		t.Errorf("%+v", f)
	}
	if !Same(begin, was) || !Same(now[:1], was[:1]) {
		t.Error("something else changed")
	}
	// What a person approved there after it opened is for this one repository.
	Find(now, "/w/shop").Always["a"] = []string{"issues me/shop"}
	if f := Find(OnlyTo(now, "/w/shop", "Me/Shop"), "/w/shop"); !slices.Equal(f.Always["a"], []string{"issues me/shop"}) {
		t.Errorf("the same one: %+v", f)
	}
	if f := Find(OnlyTo(now, "/w/shop", "me/site"), "/w/shop"); len(f.Always["a"]) > 0 || f.OnlyFor != "me/site" {
		t.Errorf("another one: %+v", f)
	}
}

// A folder that begins as a copy of the one around it goes on following it, but not in
// being open.
func TestFollowingKeepsItOpen(t *testing.T) {
	s := setting("", false)
	was := Fill(OnlyTo(away(func(f *wire.Folder) { f.OnlyFor = "" }), "/w/shop", "me/shop"), s)
	if now := Follow(was, "/w/shop", s); !Same(was, now) {
		t.Errorf("it follows:\n%s\n%s", shown(was), shown(now))
	}
	if now := Fill(was, s); !Same(was, now) {
		t.Errorf("filling in changes it:\n%s\n%s", shown(was), shown(now))
	}
}

func TestLettingItGoAlong(t *testing.T) {
	s := setting("", false)
	was := away(func(f *wire.Folder) { f.OnlyFor = "" })
	for i := range was {
		was[i].Always = map[string][]string{"a": {kinds.Any, kinds.Auto, "issues me/shop"}}
	}
	was = Fill(OnlyTo(was, "/w/shop", "me/shop"), s)
	was[0].Local = false // the one around it was linked
	if now := Unbind(was, "/w/shop", s); Find(now, "/w/shop") != nil || !Same(now, was[:1]) {
		t.Errorf("rules that say nothing else stay: %s", shown(now))
	}
	r := was[1].Who["a"]
	r.Push = wire.No
	was[1].Who["a"] = r
	now := Unbind(was, "/w/shop", s)
	if f := Find(now, "/w/shop"); f == nil || f.OnlyFor != "" || f.Who["a"].Push != wire.No || slices.Contains(f.Always["a"], "issues me/shop") {
		t.Errorf("its own rules: %s", shown(now))
	}
}

func TestDescribeOneRepository(t *testing.T) {
	open, free, other := away(nil), away(func(f *wire.Folder) { f.OnlyFor = "" }), away(func(f *wire.Folder) { f.OnlyFor = "me/site" })
	shut := away(func(f *wire.Folder) { f.Local = true })
	linked := Clone(open)[:1]
	linked[0].Local = false
	const only, wide = "/w/shop: only to me/shop on GitHub, and to nothing else there", "/w/shop: work from here can go anywhere on GitHub, and not only to me/shop"
	for _, x := range []struct {
		what     string
		old, now []wire.Folder
		want     string
	}{
		{"opened", shut, open, only}, {"new", open[:1], open, only}, {"no more only one", open, free, wide},
		{"another one", other, open, only}, {"without rules", open, linked, wide},
	} {
		if got := Describe(x.old, x.now, func(id string) string { return id }); !slices.Contains(got, x.want) {
			t.Errorf("%s: %q", x.what, got)
		}
	}
	if got := strings.Join(Describe(open, open[:1], func(id string) string { return id }), "\n"); strings.Contains(got, "anywhere") {
		t.Errorf("it follows a closed one: %s", got)
	}
}
