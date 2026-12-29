package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	speak "github.com/leonx03/workmate/internal/keeper/talk"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// All of these are made up. The word behind ops_ says what the made-up keeper does.
const (
	goodToken = "ops_works-made-up-51be02c04d88"
	vaultWord = "a made-up password"
	trialNote = "workmate-aaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// actsAsVaultKeeper is this test program under the name of the keeper. It writes down what it
// was asked, without the sign-in, beside itself.
func actsAsVaultKeeper() int {
	lines, say, n := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout), 0
	next := func() (o speak.Order) {
		if !lines.Scan() {
			os.Exit(1)
		}
		json.Unmarshal(lines.Bytes(), &o)
		return o
	}
	tell := func(s speak.Say) speak.Order {
		n++
		s.N = n
		say.Encode(s)
		if s.Say == speak.End {
			return speak.Order{}
		}
		return next()
	}
	task := next().Task
	dir := filepath.Dir(os.Args[0])
	if b, err := os.ReadFile(filepath.Join(dir, playsFile)); err == nil && task.Do != speak.Try {
		return playsAKeyChange(dir, b, task, lines, say)
	}
	f, _ := os.OpenFile(filepath.Join(dir, "asked"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintf(f, "%s %s,%s args %d env %q\n", task.Do, task.Vault.Name, task.Vault.Reads, len(os.Args)-1, os.Environ())
	f.Close()
	kind, _, _ := strings.Cut(strings.TrimPrefix(task.Vault.Token.Reveal(), "ops_"), "-")
	stopped, _ := laiddown.StoppedAt(1)
	note := &speak.Note{Step: 1, Name: trialNote}
	if kind == "refused" {
		tell(speak.Say{Say: speak.Refused})
		return 0
	}
	if task.Do == speak.Mend {
		if task.Note == nil || task.Note.Name != trialNote {
			return 1
		}
		tell(speak.Say{Say: speak.End, End: stopped, Why: speak.Stopped, Note: note})
		return 0
	}
	if o := tell(speak.Say{Say: speak.About, Step: 1, Note: note}); o.Do != speak.Go || o.To != n {
		tell(speak.Say{Say: speak.End, End: stopped, Why: speak.Stopped, Note: note})
		return 0
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "wait")); err != nil {
			break
		}
	}
	switch kind {
	case "works":
		tell(speak.Say{Say: speak.End, End: laiddown.AtWork, Note: note})
	case "wide":
		tell(speak.Say{Say: speak.End, End: stopped, Why: speak.VaultTooWide, Note: note})
	case "away": // the keeper then says that it was stopped, and that something is left
		tell(speak.Say{Say: speak.Ask, Step: 1, Ask: laiddown.NoVault, Why: speak.VaultAway})
		tell(speak.Say{Say: speak.End, End: stopped, Why: speak.Stopped, Note: note, Left: true})
	case "nonsense":
		os.Stdout.WriteString(task.Vault.Token.Reveal() + "\n")
	}
	return 3 // as after a crash
}

// withVaults gives an app the made-up keeper, and tells where that one is.
func withVaults(t *testing.T, a *App) (dir string) {
	t.Helper()
	if !seal.Can {
		t.Skip("this system cannot lock a sign-in yet, so there are no vaults")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	program := filepath.Join(dir, keeperName+"test.exe")
	if os.Link(self, program) != nil {
		b, err := os.ReadFile(self)
		if err == nil {
			err = os.WriteFile(program, b, 0o700)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	a.vaults.run = func(context.Context) (string, func(), error) { return program, func() {}, nil }
	return dir
}

func addVault(a *App, token, word string) (int, string) {
	return press(a, http.MethodPost, "/app/vaults", map[string]string{"name": "Example keys", "reads": "Managers", "token": token, "password": word})
}

type vaultsShown struct {
	Has, Word bool
	Busy      string
	List      []struct {
		ID, Name, Reads, Problem string
		Word                     bool
		Tried                    int64
	}
	Runs []struct{ ID, Vault, Loses string }
}

func vaultsIn(t *testing.T, a *App) (x *vaultsShown) {
	t.Helper()
	_, text := press(a, http.MethodGet, "/app/status", nil)
	var status struct{ Vaults *vaultsShown }
	if err := json.Unmarshal([]byte(text), &status); err != nil {
		t.Fatal(err)
	}
	for _, no := range []string{goodToken, vaultWord, `"token"`} {
		if strings.Contains(text, no) {
			t.Errorf("the window gets %q", no)
		}
	}
	return status.Vaults
}

// nowhere looks for a sign-in in every file under a folder, also in the forms in which JSON
// writes bytes.
func nowhere(t *testing.T, dir string, secrets ...string) {
	t.Helper()
	looked := 0
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "lock" { // nobody can read that of a server that runs, and it is empty
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s cannot be read, so nobody knows: %v", path, err)
		}
		looked++
		for _, s := range secrets {
			for _, form := range []string{s, base64.StdEncoding.EncodeToString([]byte(s)), base64.StdEncoding.EncodeToString([]byte(s)[1:]), base64.StdEncoding.EncodeToString([]byte(s)[2:]), fmt.Sprintf("%x", s)} {
				if bytes.Contains(b, []byte(strings.TrimRight(form, "=")[:len(form)-4])) {
					t.Errorf("a sign-in or its password is in %s", path)
				}
			}
		}
		return nil
	})
	if looked == 0 {
		t.Error("there are no files")
	}
}

func TestNoKeeperNoVaults(t *testing.T) {
	a, _ := newApp(t)
	if keeperNow.version != "" {
		t.Fatal("this build has a keeper: take this test away, and look at what the page and the plan say")
	}
	if x := vaultsIn(t, a); x != nil {
		t.Errorf("the window shows %+v", x)
	}
	for _, path := range []string{"/app/vaults", "/app/vaults/x/try"} {
		if code, text := press(a, http.MethodPost, path, map[string]string{"name": "Example keys", "token": goodToken, "password": vaultWord}); code != http.StatusBadRequest || text != errNoKeeper.Error() {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	if len(a.Config().Vaults) > 0 {
		t.Error("there is a vault")
	}
}

func TestAVault(t *testing.T) {
	a, home := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	if x := vaultsIn(t, a); x == nil || !x.Has || !x.Word || len(x.List) > 0 {
		t.Fatalf("the window shows %+v", x)
	}
	for _, word := range []string{"", "too short"} {
		if code, text := addVault(a, goodToken, word); code != http.StatusBadRequest || !strings.Contains(text, "choose a password") {
			t.Errorf("password %q: %d %s", word, code, text)
		}
	}
	if code, text := addVault(a, " "+goodToken+"\n", vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	x := vaultsIn(t, a)
	if len(x.List) != 1 || x.List[0].Name != "Example keys" || x.List[0].Reads != "Managers" || !x.List[0].Word || x.List[0].Tried == 0 || x.List[0].Problem != "" || x.Busy != "" {
		t.Fatalf("the window shows %+v", x)
	}
	if v := a.Config().Vaults[0]; v.Note != nil {
		t.Errorf("it still thinks that something is in the vault: %+v", v.Note)
	}
	id := x.List[0].ID
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusBadRequest || !strings.Contains(text, "already") {
		t.Errorf("a second time: %d %s", code, text)
	}
	for word, want := range map[string]int{vaultWord: http.StatusNoContent, "": http.StatusBadRequest, vaultWord + "x": http.StatusBadRequest} {
		if code, text := press(a, http.MethodPost, "/app/vaults/"+id+"/try", map[string]string{"password": word}); code != want {
			t.Errorf("trying it with %q: %d %s", word, code, text)
		}
	}
	nowhere(t, home, goodToken, vaultWord)
	b, err := os.ReadFile(filepath.Join(dir, "asked"))
	if err != nil || strings.Count(string(b), "try Example keys,Managers args 0") != 2 {
		t.Errorf("the keeper was asked %q, %v", b, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") { // Windows adds none by itself
		if _, env, _ := strings.Cut(line, " env "); strings.Count(env, "=") > 1 || !strings.Contains(strings.ToLower(env), "systemroot=") {
			t.Errorf("the keeper gets %s", env)
		}
	}

	if code, text := press(a, http.MethodDelete, "/app/vaults/"+id, nil); code != http.StatusNoContent {
		t.Fatalf("removing it: %d %s", code, text)
	}
	if b, _ := os.ReadFile(filepath.Join(a.opt.Dir, "config.json")); bytes.Contains(b, []byte("vaults")) || bytes.Contains(b, []byte("Example keys")) {
		t.Errorf("after Remove it is still in the settings: %s", b)
	}
	if code, _ := press(a, http.MethodPost, "/app/vaults/"+id+"/try", map[string]string{"password": vaultWord}); code != http.StatusBadRequest {
		t.Errorf("trying one that is gone: %d", code)
	}
}

// What does not work is not kept, and the person hears why.
func TestAVaultThatDoesNotWork(t *testing.T) {
	a, home := newApp(t)
	withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	for token, want := range map[string]string{
		"ops_wide-made-up-51be02c0": "reaches more vaults than you named", "ops_away-made-up-51be02c0": "cannot be reached now", "ops_refused-made-up-51be0": "not the token of a service account",
		"ops_nonsense-made-up-51be": "stopped halfway", "ops_crash-made-up-51be02c": "stopped halfway", "made-up-without-its-start": "not the token of a service account", "ops_works made up": "not the token of a service account",
	} {
		code, text := addVault(a, token, vaultWord)
		if code != http.StatusBadRequest || !strings.Contains(text, want) || strings.Contains(text, token) {
			t.Errorf("%s: %d %s", token, code, text)
		}
		if left := strings.Contains(text, trialNote+"-try"); left != strings.Contains(want, "halfway") && !strings.Contains(want, "reached now") {
			t.Errorf("%s: it says %q of the made-up value", token, text)
		}
		if n := len(a.Config().Vaults); n > 0 {
			t.Fatalf("%s: %d vaults", token, n)
		}
		nowhere(t, home, token)
	}
}

// A try that broke off left a made-up value there. The next one first removes that.
func TestAValueThatWasLeft(t *testing.T) {
	a, _ := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	id := a.Config().Vaults[0].ID
	locked, err := seal.LockWithPassword([]byte("ops_crash-made-up"), vaultWord)
	if err != nil {
		t.Fatal(err)
	}
	good := a.Config().Vaults[0].Token
	a.noteVault(id, func(v *Vault) { v.Token = locked })
	if err := a.TryVault(id, vaultWord); !errors.Is(err, errKeeper) || a.Config().Vaults[0].Note == nil {
		t.Fatalf("%v, %+v", err, a.Config().Vaults[0].Note)
	}
	if x := vaultsIn(t, a); x.List[0].Problem != errKeeper.Error() {
		t.Errorf("the window shows %+v", x)
	}
	a.noteVault(id, func(v *Vault) { v.Token = good })
	os.Remove(filepath.Join(dir, "asked"))
	if err := a.TryVault(id, vaultWord); err != nil || a.Config().Vaults[0].Note != nil {
		t.Errorf("%v, %+v", err, a.Config().Vaults[0].Note)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "asked")); !strings.HasPrefix(string(b), "mend ") || !strings.Contains(string(b), "\ntry ") {
		t.Errorf("the keeper was asked %q", b)
	}
	if x := vaultsIn(t, a); x.List[0].Problem != "" {
		t.Errorf("the window shows %+v", x)
	}
}

// The app is gone, and its keeper is still busy. The next app sees that, also from the file of
// its settings, and mends only after that one ended.
func TestAKeeperThatStillRuns(t *testing.T) {
	a, _ := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	if runs := a.vaults.keepers.running(); len(runs) > 0 {
		t.Errorf("after its end: %+v", runs)
	}
	id, wait, asked := a.Config().Vaults[0].ID, filepath.Join(dir, "wait"), filepath.Join(dir, "asked")
	ok(t, os.WriteFile(wait, nil, 0o600))
	ok(t, os.Remove(asked))
	first := make(chan error, 1)
	go func() { first <- a.TryVault(id, vaultWord) }()
	for late := time.Now().Add(15 * time.Second); a.Config().Vaults[0].Note == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(late) {
			t.Fatal("the keeper does not begin")
		}
	}
	if runs := a.vaults.keepers.running(); len(runs) != 1 || !runs[0].Proc.alive() {
		t.Fatalf("it is not written down which keeper runs: %+v", runs)
	}
	next, err := Open(a.opt)
	ok(t, err)
	defer next.outbox.file.Close()
	next.vaults.run = a.vaults.run
	if err := next.TryVault(id, vaultWord); !errors.Is(err, errKeeperRuns) {
		t.Errorf("while it runs: %v", err)
	}
	if b, _ := os.ReadFile(asked); strings.Count(string(b), "\n") != 1 {
		t.Errorf("a second keeper was asked: %q", b)
	}
	ok(t, os.Remove(wait))
	ok(t, <-first)
	ok(t, next.TryVault(id, vaultWord))
	if b, _ := os.ReadFile(asked); !strings.HasPrefix(string(b), "try ") || !strings.Contains(string(b), "\nmend ") {
		t.Errorf("the keepers were asked %q", b)
	}

	// Its number can be of another program by now.
	ok(t, next.vaults.keepers.add(keeperRun{ID: "other", Proc: proc{PID: os.Getpid(), Born: born(os.Getpid()) + 1}}))
	if err := next.EndKeeper("other"); !errors.Is(err, errKeeperGone) {
		t.Errorf("another program with its number: %v", err)
	}
	ok(t, next.TryVault(id, vaultWord))
}

// leftBehind has a keeper that goes on for an app that is gone, and gives the next app.
func leftBehind(t *testing.T) (next *App, dir string) {
	t.Helper()
	a, _ := newApp(t)
	dir = withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	wait := filepath.Join(dir, "wait")
	ok(t, os.WriteFile(wait, nil, 0o600))
	first := make(chan error, 1)
	go func() { first <- a.TryVault(a.Config().Vaults[0].ID, vaultWord) }()
	eventually(t, "the keeper begins", func() bool { return a.Config().Vaults[0].Note != nil })
	t.Cleanup(func() { os.Remove(wait); <-first })
	next, err := Open(a.opt)
	ok(t, err)
	t.Cleanup(func() { next.outbox.file.Close() })
	next.vaults.run = a.vaults.run
	return next, dir
}

// Which keeper runs is not forgotten with its vault, or a second one could take back the key
// that the first one still holds.
func TestAKeeperOutlivesItsVault(t *testing.T) {
	next, dir := leftBehind(t)
	started := func() int { b, _ := os.ReadFile(filepath.Join(dir, "asked")); return strings.Count(string(b), "\n") }
	was := started()
	refused := func(when string) {
		t.Helper()
		if code, text := addVault(next, goodToken, vaultWord); code != http.StatusBadRequest || text != errKeeperRuns.Error() {
			t.Errorf("%s: %d %s", when, code, text)
		}
		if n := started(); n != was {
			t.Errorf("%s: a second keeper got a task", when)
		}
	}
	ok(t, next.RemoveVault(next.Config().Vaults[0].ID))
	refused("the vault was removed")
	mode(t, next, wire.ModeSandbox)
	mode(t, next, wire.ModeAsk)
	refused("direct work was switched on")
	third, err := Open(next.opt)
	ok(t, err)
	defer third.outbox.file.Close()
	if runs := third.vaults.keepers.running(); len(runs) != 1 {
		t.Errorf("after one more start it knows of %+v", runs)
	}
}

// A keeper that can never finish does not lock its vault for ever: a person ends it, and hears
// before that what is lost.
func TestEndingAKeeper(t *testing.T) {
	next, _ := leftBehind(t)
	runs := vaultsIn(t, next).Runs
	if len(runs) != 1 || runs[0].Loses != trialLoses || runs[0].Vault != "Example keys" {
		t.Fatalf("the window shows %+v", runs)
	}
	if (keeperRun{Change: "x"}).loses() != keeperLoses || !strings.Contains(keeperLoses, "that key is lost") {
		t.Error("it does not say that the only copy is lost")
	}
	end := func(id string) (int, string) { return press(next, http.MethodPost, "/app/keepers/"+id+"/end", nil) }
	if code, _ := end("x"); code != http.StatusBadRequest || len(next.vaults.keepers.running()) != 1 {
		t.Errorf("another number: %d", code)
	}
	next.desks.on.Add(1) // a session uses the desktop, and could press it
	if code, _ := end(runs[0].ID); code != http.StatusForbidden || len(next.vaults.keepers.running()) != 1 {
		t.Errorf("while a session uses the desktop: %d", code)
	}
	next.desks.on.Add(-1)
	if code, text := end(runs[0].ID); code != http.StatusNoContent || len(next.vaults.keepers.running()) != 0 {
		t.Errorf("%d %s", code, text)
	}
	id := next.Config().Vaults[0].ID
	if next.Config().Vaults[0].Note == nil {
		t.Error("what it left is forgotten")
	}
	ok(t, next.TryVault(id, vaultWord)) // which mends first
}

// Which keeper runs is written down before it gets its task. If that fails, it gets none.
func TestAKeeperThatIsNotWrittenDown(t *testing.T) {
	a, _ := newApp(t)
	dir := withVaults(t, a)
	program, _, _ := a.vaults.run(t.Context())
	no := errors.New("the disk is full")
	_, _, err := ask(t.Context(), program, speak.Task{Do: speak.Try}, func(p proc) error {
		if !p.alive() {
			t.Errorf("it does not run: %+v", p)
		}
		return no
	}, func(speak.Note) error { return nil })
	if !errors.Is(err, no) {
		t.Error(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "asked")); err == nil {
		t.Errorf("it was asked %q", b)
	}
}

// When direct work is switched on, each sign-in goes, whoever switches it on.
func TestDirectWorkTakesVaultsAway(t *testing.T) {
	a, home := newApp(t)
	withVaults(t, a)
	is := func(when string, want int) {
		t.Helper()
		if n := len(a.Config().Vaults); n != want {
			t.Errorf("%s: %d vaults, want %d", when, n, want)
		}
		if b, err := os.ReadFile(filepath.Join(a.opt.Dir, "config.json")); err != nil || bytes.Contains(b, []byte("Example keys")) != (want > 0) {
			t.Errorf("%s: the file says something else, %v", when, err)
		}
	}
	mode(t, a, wire.ModeSandbox)
	for _, to := range []string{wire.ModeAsk, wire.ModeAuto} {
		// Without direct work there is no password, also not if a page sends one.
		if code, text := addVault(a, goodToken, "x"); code != http.StatusNoContent || a.Config().Vaults[0].Word || vaultsIn(t, a).Word {
			t.Fatalf("%d %s", code, text)
		}
		if err := a.TryVault(a.Config().Vaults[0].ID, ""); err != nil {
			t.Error(err)
		}
		nowhere(t, home, goodToken)
		mode(t, a, wire.ModeSandbox)
		is("still only in the sandbox", 1)
		mode(t, a, to)
		is("after "+to, 0)
		mode(t, a, wire.ModeSandbox)
		is("back in the sandbox", 0)
	}

	// Put back does the same.
	mode(t, a, wire.ModeAsk)
	mode(t, a, wire.ModeSandbox)
	if code, text := addVault(a, goodToken, ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil {
		t.Fatal(err)
	}
	if a.Config().Mode == wire.ModeSandbox {
		t.Fatal("it did not put back direct work")
	}
	is("after Put back", 0)

	// One with a password was given while agents could work directly, so it stays with that.
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	mode(t, a, wire.ModeAuto)
	is("from one kind of direct work to the other", 1)
	mode(t, a, wire.ModeSandbox)
	is("with a password, in the sandbox", 1)
	mode(t, a, wire.ModeAsk)
	is("with a password, after the sandbox", 0)

	// A file that somebody changed, or an older version: the start looks too.
	mode(t, a, wire.ModeSandbox)
	if code, text := addVault(a, goodToken, ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	path := filepath.Join(a.opt.Dir, "config.json")
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Replace(b, []byte(`"mode": "sandbox"`), []byte(`"mode": "ask"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := Open(a.opt)
	if err != nil {
		t.Fatal(err)
	}
	defer next.outbox.file.Close()
	if n := len(next.Config().Vaults); n != 0 || next.Config().Mode != wire.ModeAsk {
		t.Errorf("after a start: %d vaults", n)
	}
}

// Any program of this user can lock a sign-in of its own without a password, and write it in
// the settings in the place of the real one. Where agents may work directly it is never used,
// whatever else stands there and whatever is typed.
func TestASignInThatSomebodyPutThere(t *testing.T) {
	a, _ := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	other, err := seal.LockWithoutPassword([]byte("ops_works-of-somebody-else"))
	if err != nil {
		t.Fatal(err)
	}
	asked := func() int {
		b, _ := os.ReadFile(filepath.Join(dir, "asked"))
		return strings.Count(string(b), "\n")
	}
	before, id := asked(), a.Config().Vaults[0].ID
	for _, says := range []bool{true, false} { // the settings can say too that it has no password
		a.mu.Lock()
		a.cfg.Vaults[0].Token, a.cfg.Vaults[0].Word = other, says
		a.mu.Unlock()
		for _, word := range []string{vaultWord, ""} {
			if code, text := press(a, http.MethodPost, "/app/vaults/"+id+"/try", map[string]string{"password": word}); code != http.StatusBadRequest {
				t.Errorf("with password %q, and the settings say %v: %d %s", word, says, code, text)
			}
		}
	}
	if n := asked(); n != before {
		t.Errorf("the keeper got it %d times", n-before)
	}
}

// The other settings are in the same file, so they can be changed too, alone or together. What
// counts is whether an agent can then still work directly here, as the start of one decides it.
func TestSettingsThatSomebodyChanged(t *testing.T) {
	a, home := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	ok(t, a.LinkFolder(folder(t, home, "work")))
	ok(t, a.SetApart([]string{"c"}))
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	other, err := seal.LockWithoutPassword([]byte("ops_works-of-somebody-else"))
	ok(t, err)
	path := filepath.Join(a.opt.Dir, "config.json")
	was, err := os.ReadFile(path)
	ok(t, err)
	asked := func() int {
		b, _ := os.ReadFile(filepath.Join(dir, "asked"))
		return strings.Count(string(b), "\n")
	}
	// direct asks what the start of an agent asks, for each account in and outside a folder,
	// and what a command of a session elsewhere asks.
	direct := func(a *App) bool {
		cfg := a.Config()
		for _, x := range cfg.Accounts {
			for _, f := range cfg.Folders {
				if allowed(cfg.Folders, f.Path, x.ID, "", wire.Direct) == nil {
					return true
				}
			}
			w := work{Folder: filepath.Join(home, apartDir, "new"), Account: x.ID, Place: wire.Direct, Apart: true}
			if allowed(a.rules(w), w.Folder, x.ID, "", wire.Direct) == nil {
				return true
			}
		}
		return cfg.Far
	}
	// Each of these is changed or stays as it was.
	changes := []struct {
		name string
		do   func(c, vault map[string]any)
	}{
		{"the mode", func(c, _ map[string]any) { c["mode"] = wire.ModeSandbox }},
		{"an unknown mode", func(c, _ map[string]any) { c["mode"] = "something new" }},
		{"no password", func(_, v map[string]any) { delete(v, "word") }},
		{"the folders", func(c, _ map[string]any) {
			for _, f := range c["folders"].([]any) {
				f.(map[string]any)["direct"] = false
			}
		}},
		{"use from sessions", func(c, _ map[string]any) { c["far"] = true }},
	}
	seen := map[bool]int{}
	for mask := range 1 << len(changes) {
		var c map[string]any
		ok(t, json.Unmarshal(was, &c))
		vault := c["vaults"].([]any)[0].(map[string]any)
		vault["token"] = other
		name := "the token"
		for i, x := range changes {
			if mask&(1<<i) != 0 {
				x.do(c, vault)
				name += ", " + x.name
			}
		}
		b, err := json.Marshal(c)
		ok(t, err)
		ok(t, os.WriteFile(path, b, 0o600))
		next, err := Open(a.opt)
		ok(t, err)
		next.vaults.run = a.vaults.run
		can, before := direct(next), asked()
		seen[can]++
		if can && !vaultsIn(t, next).Word {
			t.Errorf("%s: agents can work directly, and the window asks for no password", name)
		}
		for _, v := range next.Config().Vaults {
			for _, word := range []string{"", vaultWord} {
				if code, _ := press(next, http.MethodPost, "/app/vaults/"+v.ID+"/try", map[string]string{"password": word}); can && code != http.StatusBadRequest {
					t.Errorf("%s: agents can work directly, and with password %q it is used", name, word)
				}
			}
			ok(t, next.RemoveVault(v.ID))
		}
		if n := asked(); can && n != before {
			t.Errorf("%s: the keeper got it %d times", name, n-before)
		}
		// A new one goes by the same rule.
		if code, text := addVault(next, goodToken, ""); can != (code == http.StatusBadRequest) && next.Config().Mode == wire.ModeSandbox {
			t.Errorf("%s: a new one without a password while agents can work directly is %v: %d %s", name, can, code, text)
		} else if can && !strings.Contains(text, "choose a password") {
			t.Errorf("%s: a new one without a password: %d %s", name, code, text)
		}
		next.repos.pending.Wait()
		next.outbox.file.Close()
	}
	if seen[true] < 8 || seen[false] < 2 {
		t.Errorf("agents could work directly in %d cases, and not in %d", seen[true], seen[false])
	}
}

// Nobody works directly on this computer while a vault is in use, and none is used while
// somebody does.
func TestNobodyWorksDirectlyMeanwhile(t *testing.T) {
	a, _ := newApp(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	wait := filepath.Join(dir, "wait")
	os.WriteFile(wait, nil, 0o600)
	added := make(chan string, 1)
	go func() {
		_, text := addVault(a, goodToken, vaultWord)
		added <- text
	}()
	eventually(t, "it is tried", func() bool {
		return vaultsIn(t, a).Busy == "trying" && len(a.Config().Vaults) == 1 && a.Config().Vaults[0].Note != nil
	})
	if _, text := addVault(a, goodToken, vaultWord); text == "" {
		t.Error("a second one at the same time")
	}
	in := make(chan func(), 1)
	go func() {
		leave, _ := a.vaults.enter(context.Background())
		in <- leave
	}()
	select {
	case <-in:
		t.Error("somebody begins to work directly")
	case <-time.After(200 * time.Millisecond):
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := a.vaults.enter(ctx); err == nil {
		t.Error("who was stopped goes in")
	}
	os.Remove(wait)
	if text := <-added; text != "" {
		t.Fatal(text)
	}
	leave := <-in

	id := a.Config().Vaults[0].ID
	if err := a.TryVault(id, vaultWord); err != errAtWork {
		t.Errorf("while a command from elsewhere runs: %v", err)
	}
	leave()
	leave()
	if err := a.TryVault(id, vaultWord); err != nil {
		t.Error(err)
	}
	// A session directly here, also a new one of which nothing is known yet. One in the sandbox is no reason.
	for place, want := range map[string]error{wire.Direct: errAtWork, "": errAtWork, wire.Sandbox: nil} {
		if place != "" {
			a.works.change("s", func(w *work) { *w = work{Folder: "x", Account: "c", Place: place} })
		} else {
			a.works.change("s", func(w *work) { *w = work{} })
		}
		done := make(chan bool)
		a.works.inOrder("s", func() { <-done })
		if err := a.TryVault(id, vaultWord); !errors.Is(err, want) {
			t.Errorf("a session in %q at work: %v", place, err)
		}
		close(done)
		eventually(t, "it is done", func() bool { return len(a.working()) == 0 })
	}
}

// An agent without a turn can begin one by itself, once something that it left running ends. So
// a vault is refused as long as that runs, and one with nothing to do is let go first.
func TestAnAgentThatRestsWhileAVaultIsUsed(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	a := u.app
	dir := withVaults(t, a)
	id := u.starts("behind c")
	u.until("ran", "c")
	u.idle(id)
	eventually(t, "it has no turn", func() bool { return len(a.working()) == 0 })
	if code, text := addVault(a, goodToken, vaultWord); code != http.StatusBadRequest || !strings.Contains(text, errAtWork.Error()) {
		t.Errorf("while its command runs: %d %s", code, text)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "asked")); err == nil {
		t.Errorf("the keeper was asked %s", b)
	}
	u.lets("c")
	u.once("c", "quick after-c") // the refusal took nothing from it
	eventually(t, "it has no turn any more", func() bool { return len(a.working()) == 0 })

	wait := filepath.Join(dir, "wait")
	os.WriteFile(wait, nil, 0o600)
	added := make(chan string, 1)
	go func() {
		_, text := addVault(a, goodToken, vaultWord)
		added <- text
	}()
	eventually(t, "it is tried", func() bool { v := a.Config().Vaults; return len(v) == 1 && v[0].Note != nil })
	if a.opt.Agent.Has(id, "c") {
		t.Error("its agent is still there")
	}
	u.say("run quick d")
	time.Sleep(300 * time.Millisecond)
	if u.did("ran", "quick d") > 0 {
		t.Error("it works meanwhile")
	}
	os.Remove(wait)
	if text := <-added; text != "" {
		t.Fatal(text)
	}
	u.once("quick d")
}

// A message for a session directly here waits until the vault is free.
func TestAMessageWaitsForTheVault(t *testing.T) {
	c := newKeeper(t)
	free, err := c.app.aside(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.begin("answer me")
	time.Sleep(300 * time.Millisecond)
	if len(c.heard()) > 0 {
		t.Error("the agent has the message")
	}
	free()
	eventually(t, "it answers", func() bool { return c.count(wire.Done) == 1 })
}

// Only a person in the window of this computer adds one: not a phone, the server or a session.
func TestOnlyTheWindowHasVaults(t *testing.T) {
	c := newKeeper(t)
	withVaults(t, c.app)
	c.begin("answer me")
	eventually(t, "it answers", func() bool { return c.count(wire.Done) == 1 })
	body := map[string]string{"name": "Example keys", "token": goodToken, "password": vaultWord}
	for _, path := range []string{"/app/vaults", "/api/app/vaults", "/api/vaults"} {
		if code, _ := c.do(c.phone, http.MethodPost, path, body, nil); code/100 != 4 {
			t.Errorf("a phone at %s: %d", path, code)
		}
	}
	for _, here := range []bool{false, true} {
		if err := c.app.Change("someone", here, false, wire.Change{Folder: filepath.Join(c.dir, "work"), Account: "c", What: "vaults", To: wire.Yes}); err == nil {
			t.Error("it is a right that can be changed")
		}
	}
	w := c.app.works.get(c.id)
	if text, ok := c.app.propose(c.id, w, json.RawMessage(`{"reason":"x","changes":[{"what":"vaults","to":"yes"}]}`)); ok {
		t.Error("a session can propose it: " + text)
	}
	if n := len(c.app.Config().Vaults); n != 0 {
		t.Fatalf("there are %d vaults", n)
	}
	if code, text := press(c.app, http.MethodPost, "/app/vaults", body); code != http.StatusNoContent {
		t.Fatalf("in the window: %d %s", code, text)
	}

	// What a session gets to see of the setup says nothing of it, and neither does the server.
	text := fmt.Sprint(c.app.showSetup(w))
	b, err := json.Marshal(c.app.History(20))
	if err != nil {
		t.Fatal(err)
	}
	for _, all := range []string{text, string(b)} {
		for _, no := range []string{"Example keys", "\"vault", "1password", goodToken} {
			if strings.Contains(all, no) {
				t.Errorf("%q is in %s", no, all)
			}
		}
	}
	nowhere(t, c.dir, goodToken, vaultWord)
	var state json.RawMessage
	c.do(c.phone, http.MethodGet, "/api/me", nil, &state)
	if bytes.Contains(state, []byte("Example keys")) {
		t.Errorf("a phone gets %s", state)
	}
}

// The keeper comes from one release, and only if it is the file with those hashes.
func TestFetchingTheKeeper(t *testing.T) {
	if !seal.Can {
		t.Skip("there is no keeper for this system yet")
	}
	a, _ := newApp(t)
	was := keeperNow
	defer func() { keeperNow = was }()
	program := bytes.Repeat([]byte("made up "), 5000)
	pack, err := packed.Pack(program)
	if err != nil {
		t.Fatal(err)
	}
	of := func(b []byte) release.Content {
		c := release.Content{Size: int64(len(b)), Sum: fmt.Sprintf("%x", sha256.Sum256(b))}
		return c
	}
	asked, gives := 0, pack
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		if gives == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Write(gives)
	}))
	defer s.Close()
	keeperNow = keeperRelease{version: "2026.12.30", pack: of(pack), program: of(program), at: s.URL}
	dir := filepath.Join(a.opt.Dir, keeperDir)
	files := func() (names []string) {
		list, _ := os.ReadDir(dir)
		for _, f := range list {
			names = append(names, f.Name())
		}
		return names
	}

	other, _ := packed.Pack(bytes.Repeat([]byte("made UP "), 5000))
	for what, b := range map[string][]byte{"nothing": nil, "one byte more": append(slices.Clone(pack), 0), "one byte less": pack[:len(pack)-1], "another file": other, "one that is not packed": program} {
		gives = b
		if _, _, err := a.keeperFile(context.Background()); err == nil || !strings.Contains(err.Error(), "could not be fetched") || len(files()) > 0 {
			t.Errorf("%s: %v, %q", what, err, files())
		}
	}
	gives, keeperNow.pack = other, of(other) // the right pack with another program in it
	if _, _, err := a.keeperFile(context.Background()); err == nil || len(files()) > 0 {
		t.Errorf("another program in the pack: %v", err)
	}
	gives, keeperNow.pack, asked = pack, of(pack), 0

	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, keeperName+"0000000000000000.exe"), nil, 0o600) // of another version
	path, letGo, err := a.keeperFile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, program) || len(files()) != 1 {
		t.Errorf("%v, %q", err, files())
	}
	if os.WriteFile(path, []byte("x"), 0o600) == nil || os.Remove(path) == nil {
		t.Error("it can be changed before it starts")
	}
	letGo()
	if _, letGo, err = a.keeperFile(context.Background()); err != nil || asked != 1 {
		t.Fatalf("it is fetched %d times: %v", asked, err)
	}
	letGo()
	os.WriteFile(path, []byte("something else"), 0o600)
	if _, letGo, err = a.keeperFile(context.Background()); err != nil || asked != 2 {
		t.Fatalf("one that was changed: fetched %d times, %v", asked, err)
	}
	letGo()
	a.tidyKeeper("")
	if _, err := os.Stat(dir); err == nil {
		t.Errorf("after the last vault there is still %q", files())
	}
}

// The numbers of the keeper are all there, or none is.
func TestTheVersionOfTheKeeper(t *testing.T) {
	k := keeperNow
	if k.version == "" {
		if k != (keeperRelease{}) {
			t.Errorf("without a version there is %+v", k)
		}
		return
	}
	if _, err := release.Number(k.version); err != nil || k.at != "" || len(k.pack.Sum) != 64 || len(k.program.Sum) != 64 || k.pack.Size < 1<<20 || k.program.Size < k.pack.Size || k.program.Size >= 27_000_000 {
		t.Errorf("%+v: %v", k, err)
	}
}
