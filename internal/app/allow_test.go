package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// direct gives a session directly on the computer, where commands may run.
func direct(t *testing.T) (a *App, dir string, run func(command string) string) {
	a, home := newApp(t)
	dir = folder(t, home, "work")
	a.LinkFolder(dir)
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	return a, dir, func(command string) string {
		return a.decide("s", agent.Action{What: wire.Run, Command: command})
	}
}

func always(dir, kind, to string) wire.Change {
	return wire.Change{Folder: dir, Account: "o", What: wire.Always, Allow: kind, To: to}
}

func TestAKindIsApprovedForGood(t *testing.T) {
	a, dir, run := direct(t)
	if got := run("git fetch"); got != wire.Asks {
		t.Fatal(got)
	}
	if err := a.Change("phone", false, false, always(dir, "run git fetch", wire.Yes)); err != errWider {
		t.Errorf("from a phone: %v", err)
	}
	if err := a.Change("me", true, false, always(dir, "run git fetch", wire.Yes)); err != nil {
		t.Fatal(err)
	}
	secret := folder(t, filepath.Dir(dir), ".ssh")
	os.WriteFile(filepath.Join(secret, "id"), nil, 0o600)
	for command, want := range map[string]string{
		"git fetch origin":                 wire.Yes,
		"cd sub && git fetch":              wire.Yes,
		"git fetch && git status":          wire.Asks,
		"git fetch; $(x)":                  wire.Asks,
		"git fetch /etc/other":             wire.Asks,
		"git fetch " + slash(secret, "id"): wire.Asks,
		"git push":                         wire.Asks,
	} {
		if got := run(command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
	if text := strings.Join(a.History(1)[0].Text, "\n"); !strings.Contains(text, "commands that begin with git fetch") {
		t.Errorf("the history says %q", text)
	}
	// Another account did not get it, and neither did another session of it elsewhere.
	a.works.change("s", func(w *work) { w.Account = "c" })
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
	if got := run("git fetch"); got != wire.Asks {
		t.Errorf("another account: %s", got)
	}
	a.works.change("s", func(w *work) { w.Account = "o" })
	// Commands on no is no, whatever was approved.
	a.Change("phone", false, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.No})
	if got := run("git fetch"); got != wire.No {
		t.Errorf("after no: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Yes})
	// Taking it back is possible from everywhere.
	if err := a.Change("phone", false, false, always(dir, "run git fetch", wire.No)); err != nil {
		t.Fatal(err)
	}
	if got := run("git fetch"); got != wire.Asks {
		t.Errorf("taken back: %s", got)
	}
}

func slash(p ...string) string { return filepath.ToSlash(filepath.Join(p...)) }

func TestAllCommandsWithoutAQuestion(t *testing.T) {
	a, dir, run := direct(t)
	home := filepath.Dir(dir)
	folder(t, home, ".ssh")
	if err := a.Change("me", true, false, always(dir, kinds.Any, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]string{
		"./anything $(x)":              wire.Yes,
		"gh pr merge 3":                wire.Asks,
		"git push":                     wire.Asks,
		"cat ~/.ssh/id":                wire.Asks,
		"cat " + slash(home, ".ssh/x"): wire.Asks,
	} {
		if got := run(command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
	// It does not make more of the rights than they are.
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Asks})
	if got := run("ls $x"); got != wire.Asks {
		t.Errorf("with commands on ask: %s", got)
	}
}

func TestAKindForASession(t *testing.T) {
	a, dir, run := direct(t)
	a.works.change("s", func(w *work) { w.Allow = []string{"o run ls", "o write"} })
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Write, To: wire.Asks})
	if got := run("ls -l"); got != wire.Yes {
		t.Errorf("approved for the session: %s", got)
	}
	inner := folder(t, dir, "client")
	a.LinkFolder(inner)
	for path, want := range map[string]string{filepath.Join(dir, "x"): wire.Yes, filepath.Join(filepath.Dir(dir), "x"): wire.Asks, filepath.Join(inner, "x"): wire.Asks, filepath.Join(dir, ".git", "hooks", "x"): wire.Asks} {
		if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{path}}); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	a.works.change("s2", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	if got := a.decide("s2", agent.Action{What: wire.Run, Command: "ls"}); got != wire.Asks {
		t.Errorf("another session: %s", got)
	}
	// Only an open question has kinds to approve, whatever the server says.
	if err := a.allow("s2", "made-up", wire.ThisSession); err == nil || len(a.works.get("s2").Allow) > 0 {
		t.Errorf("without a question: %v", err)
	}
}

// Links to elsewhere do not count as the folder.
func TestAKindStopsAtALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the right to make links")
	}
	a, dir, _ := direct(t)
	os.Symlink("/etc", filepath.Join(dir, "link"))
	if got := a.kindsOf("s", agent.Action{What: wire.Run, Command: "cat link/passwd"}); got != nil {
		t.Errorf("%q", got)
	}
	if got := a.kindsOf("s", agent.Action{What: wire.Run, Command: "cat x"}); !slices.Equal(got, []string{"run cat"}) {
		t.Errorf("%q", got)
	}
}

func TestTheInternetByKind(t *testing.T) {
	a, dir, _ := direct(t)
	read := agent.Action{What: wire.Net, URL: "https://docs.example.com/x"}
	if got := a.decide("s", read); got != wire.Asks {
		t.Fatal(got)
	}
	a.Change("me", true, false, always(dir, "site docs.example.com", wire.Yes))
	if got := a.decide("s", read); got != wire.Yes {
		t.Error(got)
	}
	for _, u := range []string{"https://docs.example.com.evil.example/x", "https://docs.example.com@evil.example/", "file:///etc/passwd", ""} {
		if got := a.decide("s", agent.Action{What: wire.Net, URL: u}); got != wire.Asks {
			t.Errorf("%s: %s", u, got)
		}
	}
	curl := agent.Action{What: wire.Run, Command: "curl -s https://docs.example.com/x"}
	if got := a.decide("s", curl); got != wire.Yes {
		t.Error(got)
	}
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.No})
	if a.decide("s", read) != wire.No || a.decide("s", curl) != wire.Asks {
		t.Error("no internet, and still")
	}
}
