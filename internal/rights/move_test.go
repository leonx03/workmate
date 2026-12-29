package rights

import (
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestRebase(t *testing.T) {
	for _, c := range []struct{ from, to, path, want string }{
		{"/a/b", "/a/x", "/a/b", "/a/x"},
		{"/a/b", "/a/x", "/a/b/c/D", "/a/x/c/D"},
		{"/a/b", "/a/x", "/a/bc", "/a/bc"},
		{"/a/b", "/a/x", "/a/bc/b", "/a/bc/b"},
		{"/a/b", "/a/x", "/a", "/a"},
		{"/a/b", "/a/x", "/a/B/c", "/a/B/c"},
		{"/a/b", "/a/x", "/a/b/../c", "/a/b/../c"},
		{"/a/b/", "/a/x/", "/a/b/c", "/a/x/c"},
		{"/a/b", "/a/B", "/a/b/c", "/a/B/c"},
		{"/a/b", "/c/d/b", "/a/b/a/b", "/c/d/b/a/b"},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:\Work\Shop\.workmate\one`, `D:\Work\Store\.workmate\one`},
		{`D:\Work\Shop`, `D:\Work\Store`, `d:\work\SHOP\Site`, `D:\Work\Store\Site`},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:/Work/Shop/Site`, `D:\Work\Store/Site`},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:\Work\Shops`, `D:\Work\Shops`},
		{`D:\Work\Shop`, `D:\Work\shop`, `D:\Work\Shop\a`, `D:\Work\shop\a`},
		{`D:\İstanbul`, `D:\Ankara`, `D:\İstanbul\Site`, `D:\Ankara\Site`}, // small letters are longer here
		{`\\server\share\Shop`, `\\server\share\Store`, `\\server\share\Shop\a`, `\\server\share\Store\a`},
		{"/a/b", "/a/x", "", ""},
		{"/a/b", "/a/x", "a/b", "a/b"},
		{"", "/a/x", "/a/b", "/a/b"},
	} {
		got := Rebase(c.from, c.to, c.path)
		if got != c.want {
			t.Errorf("%q from %q to %q: %q, want %q", c.path, c.from, c.to, got, c.want)
		}
		if again := Rebase(c.from, c.to, got); again != got {
			t.Errorf("%q from %q to %q: %q the second time", c.path, c.from, c.to, again)
		}
	}
}

func TestRename(t *testing.T) {
	at := func(path string, change func(*wire.Folder)) wire.Folder {
		return work(func(f *wire.Folder) {
			f.Path, f.Root = path, false
			if change != nil {
				change(f)
			}
		})
	}
	closed := func(f *wire.Folder) { f.Local = true }
	along := func(f *wire.Folder) { f.Local, f.LocalAround = true, true }
	open := func(f *wire.Folder) { f.OnlyFor = "me/shop" }
	was := []wire.Folder{
		at("/w", closed), at("/w/shop", open), at("/w/shop/deep", open), at("/w/shop/plain", nil), at("/w/shop/shut", along),
		at("/w/shopping", open), at("/w/site", open),
	}
	before := Clone(was)
	now := Rename(was, "/w/shop", "/w/store")
	if !Same(was, before) {
		t.Error("it changed the list that it was given")
	}
	shut := func(f *wire.Folder) { f.Local, f.OnlyFor = true, "me/shop" }
	want := []wire.Folder{
		// What was open for one repository closes, with all in it, as when it leads elsewhere.
		at("/w", closed), at("/w/store", shut), at("/w/store/deep", shut), at("/w/store/plain", along), at("/w/store/shut", along),
		at("/w/shopping", open), at("/w/site", open),
	}
	if !Same(now, want) {
		t.Errorf("%s\nwant\n%s", shown(now), shown(want))
	}
	if again := Rename(now, "/w/shop", "/w/store"); !Same(again, now) {
		t.Errorf("the second time: %s", shown(again))
	}
	if !Wider(Rename(now, "/w/store", "/w/shop"), was) {
		t.Error("back again it is open")
	}

	// Without such an opening nothing changes but the paths, in either system.
	for _, c := range [][3]string{{"/w", "/work", "/work/a"}, {`D:\W`, `D:\w`, `D:\w\a`}} {
		sep := c[0][len(c[0])-2 : len(c[0])-1]
		list := []wire.Folder{at(c[0], closed), at(c[0]+sep+"a", along), at(c[0]+sep+"a"+sep+"b", nil)}
		now := Rename(list, c[0], c[1])
		if now[0].Path != c[1] || now[1].Path != c[2] {
			t.Errorf("%s", shown(now))
		}
		for i := range now {
			now[i].Path = list[i].Path
		}
		if !Same(now, list) {
			t.Errorf("more than the paths changed:\n%s\n%s", shown(list), shown(now))
		}
	}
}
