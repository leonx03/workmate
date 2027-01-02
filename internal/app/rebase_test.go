package app

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/replace"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// stay lists what still names the old place after rebase, with the reason. Whoever adds a
// field that can hold a path or a name finds it here: rebase changes it, or it stands in
// this list. The keys of a map have [key] behind the name, and a map in a map has [in]. A
// field with kinds in it has the kind behind the name: see forms.
var stay = map[string][]string{
	"no path is ever in it": {
		"Config.Home", "Config.Server", "Config.Name", "Config.Key", "Config.Mode", "Config.Apart", "Config.Made", "Config.ByPhone[in][key]", "Config.Updates", "VPN.Name",
		"Deleted.ID", "Deleted.Repo", "Deleted.Sessions",
		"Folder.OnlyFor", "Folder.Known", "Folder.Repos", "Folder.Set", "Rule.Use", "Rule.Write", "Rule.Run", "Rule.Net", "Rule.Push", "Rule.Desk", "Off.By",
		"Folder.Who[key]", "Folder.Models[in]", "Folder.Models[in][key]", "Folder.Models[key]", "Folder.Known[key]", "Folder.Always[key]", "Folder.Off[key]", "Folder.Set[key]",
		"tied.Works[key]", "work.Account", "work.Real", "work.Uses", "work.Out", "work.Wide", "work.Place", "work.Base", "work.Put", "work.Branch", "work.Repos", "work.Branches", "work.Added",
		"work.Role", "work.Model", "work.Told", "work.Told[key]", "work.First", "work.First[key]", "work.Packed[key]", "work.Hosts", "work.Been[key]", "Went.ID", "Went.Back", "Went.Tools", "Hold.ID", "Hold.As",
		"repoCopy.Repo", "repoCopy.Start", "repoCopy.Base", "repoCopy.Repos", "repoCopy.Branches",
		"Kept.ID", "Kept.Tool",
		"PR.Repo", "PR.Title", "PR.State", "PR.Checks", "PR.Commit", "PR.Merge", "Check.Name", "Check.State",
		"toLand.Method", "Land.ID", "Land.Repo", "Land.Commit", "Land.Base", "Land.State", "Land.Why", "Land.With", "Land.Failed",
		"tied.Files[in]", "Offer.ID", "Offer.Version", "Offer.Computer", "File.Sum",
		"sessionTool.Tool", "sessionTool.Group", "sessionTool.Account", "sessionTool.Real", "sessionTool.Sums", "askedCard.Name",
		"Vault.ID", "Vault.Kind", "Vault.Name", "Vault.Reads", "Vault.Token", "Note.Name", "Note.New", "Key.Number", "Key.Name", "Key.Made", "Key.Used",
	},
	"it is a path from the folder on, and not of the folder":                                              {"work.Seen", "work.Seen[key]", "tied.Files[in][key]"},
	"it is where the conversation still thinks that it is, until the session hears of the new place":      {"work.Been", "work.Was"},
	"the temporary folder of the person is no linked folder, and each start of an agent says it anew":     {"work.Temp"},
	"it is what an earlier setup, and one that is put back, follow":                                       {"Went.From", "Went.To", "Went.Was", "Went.Now"},
	"it is a place in the sandbox, that the session keeps":                                                {"work.Box"},
	"a command that was approved can name a path, but then that is what was approved, and no other place": {"Folder.Always", "work.Allow[run]", "Kept.Kinds[run]"},
	"it is a hash of what was shown. If the old place was in that, the question comes again":              {"Kept.Hash"},
	"the sign-in or the server of an account is in the folder: then it is not moved": {
		"Account.ID", "Account.Name", "Account.Kind", "Account.Dir", "Account.URL", "Account.Key", "Account.Sees", "Account.Start", "Account.Args", "Account.Sum", "Outcome.Model", "Outcome.Way",
		"PrivateModel.Account", "PrivateModel.Model", "PrivateModel.URL", "PrivateModel.Start", "PrivateModel.Args", "PrivateModel.Sum", "PrivateModel.Why", "PrivateModel.Yes",
	},
	"it is what the server was asked to hold, and goes when that is over": {"Hold.From", "Hold.To"},
	"it is the ID of a network or of a device on it":                      {"PrivateModel.Network", "PrivateModel.Device"},
	"narrowings go to the server first, under the old name": {
		"Cut.By", "Cut.Folder", "Cut.Path", "Cut.Kind", "Cut.Account", "Cut.Model", "Cut.Repo", "Cut.Allow", "Cut.What", "Cut.To",
	},
	"it is a command as a person gave it, and goes from Offer.Dir": {"Offer.Reach", "Offer.Replace", "Offer.Back"},
}

// apartFrom names what else the app writes with a path in it, and why rebase has nothing to
// do with it.
var apartFrom = map[string]any{
	"earlier setups stay as they were; to put one back takes the moves since then into account":        Changed{},
	"a start from GitHub that waits is in the way":                                                     arrival{},
	"what the server still has to hear goes there first":                                               wire.Posted{},
	"it says how a replacement of the app went. One that was cut off ends at the place where it began": replace.Written{},
	"a step on a screen names a program, and nothing goes by it":                                       point{},
	"it has a word and times, and nothing of a folder":                                                 halt{},
	"a server with own models is known by its process and its account":                                 map[string]proc{},
	"the temporary folder of the person is no linked folder, and does not move":                        map[string]tempsOf{},
}

// inSettings names all that the app keeps in its settings folder, as the code writes it, with
// what a move does with it. A new one fails the test until it stands here.
var inSettings = map[string][]string{
	"it is in tied, so rebase changes it":                                                 {"config.json", "work.json", "files.json", "offer.json"},
	"its type is in apartFrom":                                                            {"setup.jsonl", "arrivals.json", "outbox.jsonl", "replace.json", "clicks.jsonl", "halts.jsonl", "servers.json", "temps.json"},
	"the server keeps it, and gets the new name too":                                      {"server"},
	"it goes by the ID of a session or an account":                                        {"loose", "skills", "accounts", "admin.json", "privateBookFile"},
	"it has yeses for a folder by its name, and toolsFollow gives them the new one":       {"toolbox.json"},
	"it is what an agent hears at its start, and each start that needs it writes it anew": {"closed"},
	"it is what an agent was told, by its hash, and what was told stays as it was":        {"told"},
	"it tells a person what happened, at the place where that was":                        {"workmate.log"},
	"it is a copy of config.json, that goes back only if the new app never linked":        {"before"},
	"it has numbers, a program or a setting of the network, and nothing of a folder":      {"triesFile", "keepersFile", "keyChangesFile", "renamed.json", "vpn.conf", "deskdive", "holderDir", "keeperDir", "releases", "replace.lock"},
	"it says what the move itself does, and goes with its end":                            {"move.json"},
	"only a crash leaves it, and after a move git clears that folder aside by itself":     {"outNote"},
	"it is there only while something goes on, and nothing reads it after a new start":    {"addedTemp", "commits-*.bundle", "shared-*", ".new-*"},
}

// writes finds those in the code: a name right behind the settings folder.
var writes = map[string]*regexp.Regexp{
	"../app":     regexp.MustCompile(`(?:Join|CreateTemp|MkdirTemp)\((?:a\.)?opt\.Dir, (?:"([^"]+)"|(\w+))`),
	"../ready":   regexp.MustCompile(`Join\(dir, "([^"]+)"()`),
	"../replace": regexp.MustCompile(`Join\((?:dir|r\.dir|o\.settings), "([^"]+)"()`),
}

func TestNoFileIsForgotten(t *testing.T) {
	reasons, found := map[string]string{}, map[string]string{}
	for why, list := range inSettings {
		for _, name := range list {
			if reasons[name] != "" {
				t.Errorf("%s stands there twice", name)
			}
			reasons[name] = why
		}
	}
	for dir, is := range writes {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		ok(t, err)
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			code, err := os.ReadFile(file)
			ok(t, err)
			for _, m := range is.FindAllStringSubmatch(string(code), -1) {
				found[m[1]+m[2]] = file
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if reasons[name] == "" {
			t.Errorf("%s in %s: say in inSettings what a move of a folder does with it", name, found[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(reasons)) {
		if found[name] == "" {
			t.Errorf("%s stands in inSettings, and nothing in the code names it", name)
		}
	}
}

// forms are the ways in which a field holds a path, if that is not just the path: what is
// before it, by kind.
var forms = map[string]map[string]string{
	"work.Allow": {"folder": "c folder ", "run": "c run "},
	"Kept.Kinds": {"folder": "folder ", "run": "run "},
}

// fill puts a text in each field that can hold one, and goes through all types itself.
func fill(t *testing.T, v reflect.Value, name string, path string) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(path)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint64:
		v.SetUint(1)
	case reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), name, path)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			v.SetBytes([]byte(path))
			return
		}
		if f := forms[name]; f != nil {
			for _, kind := range slices.Sorted(maps.Keys(f)) {
				v.Set(reflect.Append(v, reflect.ValueOf(f[kind]+path)))
			}
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(t, v.Index(0), name, path)
	case reflect.Array:
		for i := range v.Len() {
			fill(t, v.Index(i), name, path)
		}
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(t, key, name+"[key]", path)
		fill(t, value, valueOf(v, name), path)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			return
		}
		for _, f := range goesToDisk(v) {
			fill(t, v.FieldByIndex(f.Index), v.Type().Name()+"."+f.Name, path)
		}
	default:
		t.Fatalf("%s is a %s, and this test does not know how to fill that", name, v.Kind())
	}
}

func valueOf(v reflect.Value, name string) string {
	if v.Type().Elem().Kind() == reflect.Map {
		return name + "[in]"
	}
	return name
}

// goesToDisk gives the fields of a struct that go to the disk.
func goesToDisk(v reflect.Value) (out []reflect.StructField) {
	for i := range v.NumField() {
		if f := v.Type().Field(i); (f.IsExported() || f.Anonymous) && f.Tag.Get("json") != "-" {
			out = append(out, f)
		}
	}
	return out
}

// named gives the fields in which a path still is.
func named(v reflect.Value, name string, path string, out map[string]bool) {
	switch v.Kind() {
	case reflect.String:
		if strings.Contains(strings.ToLower(v.String()), strings.ToLower(path)) {
			for kind, before := range forms[name] {
				if strings.HasPrefix(v.String(), before) {
					name += "[" + kind + "]"
					break
				}
			}
			out[name] = true
		}
	case reflect.Pointer:
		if !v.IsNil() {
			named(v.Elem(), name, path, out)
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			v = reflect.ValueOf(string(v.Bytes()))
			named(v, name, path, out)
			return
		}
		for i := range v.Len() {
			named(v.Index(i), name, path, out)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			named(k, name+"[key]", path, out)
			named(v.MapIndex(k), valueOf(v, name), path, out)
		}
	case reflect.Struct:
		for _, f := range goesToDisk(v) {
			named(v.FieldByIndex(f.Index), v.Type().Name()+"."+f.Name, path, out)
		}
	}
}

func TestNoPathIsForgotten(t *testing.T) {
	reasons := map[string]string{}
	for why, list := range stay {
		for _, name := range list {
			if reasons[name] != "" {
				t.Errorf("%s stands there twice", name)
			}
			reasons[name] = why
		}
	}
	for _, c := range [][2]string{{"/srv/work/shop", "/srv/clients/store"}, {`D:\Work\Shop`, `D:\Clients\Store`}} {
		var x tied
		fill(t, reflect.ValueOf(&x).Elem(), "tied", c[0])
		all := map[string]bool{}
		if named(reflect.ValueOf(x), "tied", c[0], all); len(all) < 80 {
			t.Fatalf("the test filled only %d fields", len(all))
		}
		left := map[string]bool{}
		named(reflect.ValueOf(rebase(c[0], c[1], x)), "tied", c[0], left)
		for _, name := range slices.Sorted(maps.Keys(left)) {
			if reasons[name] == "" {
				t.Errorf("%s still names the old place. Change it in rebase, or write in stay why it has to be so", name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(reasons)) {
			if !left[name] {
				t.Errorf("%s stands in stay, and it does not name the old place, or is not there any more", name)
			}
		}
	}
	for why, x := range apartFrom {
		v := reflect.New(reflect.TypeOf(x)).Elem()
		fill(t, v, "", "/srv/work/shop")
		left := map[string]bool{}
		if named(v, "", "/srv/work/shop", left); len(left) == 0 {
			t.Errorf("there is no path in %T: %s", x, why)
		}
	}
}

func asJSON(t *testing.T, x any) string {
	t.Helper()
	b, err := json.MarshalIndent(x, "", " ")
	ok(t, err)
	return string(b)
}

func TestRebase(t *testing.T) {
	who := func() map[string]wire.Rule { return map[string]wire.Rule{"c": rights.Default} }
	for _, slash := range []string{"/", `\`} {
		at := func(path string) string {
			if slash == "/" {
				return "/srv/" + path
			}
			return `D:\` + strings.ReplaceAll(path, "/", `\`)
		}
		// In the folder, and beside it: one that only begins with the same name.
		with := func(shop string) tied {
			return tied{
				Config: Config{
					Folder: at(shop), Accounts: []agent.Account{{ID: "c", Dir: at("home/c")}},
					Folders: []wire.Folder{
						{Path: at("work"), Root: true, Local: true, Who: who()},
						{Path: at(shop), Who: who(), Repos: []string{"me/site"}, Always: map[string][]string{"c": {"run make"}}},
						{Path: at(shop + "/deep/er"), Local: true, LocalAround: true, Who: who()},
						{Path: at("work/shopping"), OnlyFor: "me/shopping", Who: who()},
					},
					Deleted: []Deleted{
						{ID: "1", Path: at(shop + "/old"), Dir: at("work/.workmate/deleted/1"), Rules: []wire.Folder{{Path: at(shop + "/old/x"), Who: who()}}},
						{ID: "2", Path: at("work/other"), Dir: at(shop + "/.workmate/deleted/2"), Of: at("work"), Repo: "me/other"},
						{ID: "3", Path: at(shop + "/site"), Dir: at(shop + "/.workmate/deleted/3"), Of: at(shop), Repo: "me/site"},
					},
					Closing: []string{at(shop + "/gone"), at("work/shopping/gone")},
				},
				Works: map[string]*work{
					"in": {Folder: at(shop), Dir: at(shop + "/.workmate/in"), Place: wire.Direct, Account: "c", Allow: []string{"c folder " + at(shop+"/deep/er"), "c folder " + at("work/shopping"), "c run make"},
						Reads: []string{at(shop + "/notes"), at("work/shopping")}, Places: []string{at(shop)}, Seen: map[string]string{"shop/a.txt": "1"},
						Kept: []agent.Kept{{ID: "q", Hash: "h", Kinds: []string{"folder " + at(shop+"/deep/er"), "run make"}}}},
					"copies": {Folder: at(shop + "/deep"), Dir: at(shop + "/deep/.workmate/copies"), Place: wire.Direct, Copies: []repoCopy{
						{Repo: "me/site", Clone: at(shop + "/site"), Dir: at(shop + "/deep/.workmate/copies/site"), Start: "1"}}},
					"box":    {Folder: at(shop), Place: wire.Sandbox, Box: "/work/shop", Copies: []repoCopy{{Repo: "me/site", Clone: at(shop + "/site"), Dir: "/work/shop/site"}}},
					"beside": {Folder: at("work/shopping"), Dir: at("work/shopping/.workmate/beside"), Place: wire.Direct},
					"gone":   nil,
				},
				Files: map[string]map[string]string{at(shop): {"memory/shop.md": "1"}, at("work/shopping"): {"instructions.md": "2"}},
				Offer: &ready.Offer{ID: "o", App: ready.File{Path: at("programs/workmate")}, New: ready.File{Path: at(shop + "/bin/workmate"), Sum: "1"},
					Program: ready.File{Path: at(shop + "/bin/update")}, Dir: at(shop), Files: []ready.File{{Path: at(shop + "/compose.yaml")}, {Path: at("work/shopping/x")}},
					Release: &ready.File{Path: at(shop + "/release.signed"), Sum: "2"}},
			}
		}
		was, before := with("work/shop"), asJSON(t, with("work/shop"))
		from := at("work/shop")
		for _, to := range []string{"work/store", "clients/new/shop", "work/Shop"} {
			want := with(to)
			want.Config.Folders, want.Config.Deleted = rights.Clone(want.Config.Folders), slices.Clone(want.Config.Deleted)
			for i := range want.Config.Deleted {
				want.Config.Deleted[i].Rules = rights.Clone(want.Config.Deleted[i].Rules)
			}
			for _, id := range []string{"in", "copies"} { // the others are beside it, or in a sandbox
				want.Works[id].Been = map[string]string{"": was.Works[id].Folder}
			}
			now := rebase(from, at(to), was)
			if got, want := asJSON(t, now), asJSON(t, want); got != want {
				t.Errorf("to %s:\n%s\nwant\n%s", at(to), got, want)
			}
			if asJSON(t, was) != before {
				t.Fatal("it changed what it was given")
			}
			if again := rebase(from, at(to), now); asJSON(t, again) != asJSON(t, now) {
				t.Errorf("to %s, the second time:\n%s", at(to), asJSON(t, again))
			}
			if back := rebase(at(to), from, now); asJSON(t, back) != asJSON(t, rebase(from, from, was)) {
				t.Errorf("to %s and back:\n%s", at(to), asJSON(t, back))
			}
		}
	}
	if x := rebase("/a", "/b", tied{}); x.Offer != nil || x.Works != nil || x.Files != nil {
		t.Errorf("nothing became %+v", x)
	}
}

// In the sandbox a copy has a path that looks like one of this computer.
func TestRebaseLeavesTheSandbox(t *testing.T) {
	x := tied{Works: map[string]*work{
		"box":  {Folder: "/work/shop", Place: wire.Sandbox, Box: "/work/shop", Copies: []repoCopy{{Clone: "/work/shop/site", Dir: "/work/shop/site"}}},
		"here": {Folder: "/work/shop", Place: wire.Direct, Copies: []repoCopy{{Clone: "/work/shop/site", Dir: "/work/shop/.workmate/here/site"}}},
	}}
	now := rebase("/work/shop", "/work/store", x)
	if c := now.Works["box"].Copies[0]; c.Clone != "/work/store/site" || c.Dir != "/work/shop/site" || now.Works["box"].Box != "/work/shop" {
		t.Errorf("%+v", now.Works["box"])
	}
	if c := now.Works["here"].Copies[0]; c.Dir != "/work/store/.workmate/here/site" {
		t.Errorf("%+v", c)
	}
}

// A folder that was open for one repository closes, also in what is written down of it, and
// in the rules of a deleted one.
func TestRebaseOpensNothing(t *testing.T) {
	open := func(path string) wire.Folder { return wire.Folder{Path: path, OnlyFor: "me/shop"} }
	now := rebase("/w/shop", "/w/store", tied{Config: Config{
		Folders: []wire.Folder{{Path: "/w", Local: true}, open("/w/shop"), open("/w/site")},
		Deleted: []Deleted{{Path: "/w/shop/a", Rules: []wire.Folder{open("/w/shop/a")}}},
		Opened:  []string{"/w/shop", "/w/shop/a", "/w/site"},
	}}).Config
	if f := rights.Find(now.Folders, "/w/store"); f == nil || !f.Local || f.LocalAround || f.OnlyFor != "me/shop" {
		t.Errorf("%+v", f)
	}
	if f := rights.Find(now.Folders, "/w/site"); f == nil || f.Local {
		t.Errorf("another one closed too: %+v", f)
	}
	if f := now.Deleted[0].Rules[0]; f.Path != "/w/store/a" || !f.Local {
		t.Errorf("%+v", f)
	}
	if !slices.Equal(now.Opened, []string{"/w/site"}) {
		t.Errorf("open are %q", now.Opened)
	}
}
