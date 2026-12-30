package app

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- Apps of a test that carry the real holder ----

// With this set, an app in a process of its own carries the holder of that folder.
const carriesHolder = "WORKMATE_TEST_HOLDER"

func init() {
	if dir := os.Getenv(carriesHolder); dir != "" {
		opened = carried(dir).into
	}
}

var pack = sync.OnceValues(func() ([]byte, error) {
	program, err := packed.Build("../..")
	if err != nil {
		return nil, err
	}
	return packed.Pack(program)
})

// carried is a folder with the holder that apps of this test carry, and with what they tell.
type carried string

func (c carried) into(a *App) {
	b, err := os.ReadFile(filepath.Join(string(c), "pack"))
	if err != nil {
		panic(err)
	}
	job, _ := os.ReadFile(filepath.Join(string(c), "job"))
	a.opt.Holder = func() []byte { return b }
	if _, err := os.Stat(filepath.Join(string(c), "on")); err == nil {
		a.cfg.Through = true
	}
	a.openThrough()
	h := &a.opt.Agent.Holder
	h.Sessions = string(job)
	file, says := h.File, h.Says
	h.File = func() (string, func(), error) { c.tell("starts", "one"); return file() }
	h.Says = func(why string) {
		if why != "" {
			c.tell("problems", why)
		}
		says(why)
	}
}

func (c carried) tell(file, line string) {
	f, err := os.OpenFile(filepath.Join(string(c), file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

func (c carried) told(file string) string {
	b, _ := os.ReadFile(filepath.Join(string(c), file))
	return string(b)
}

// carrying lets the apps of this test carry the holder, switched on or not.
func carrying(t *testing.T, on bool) carried {
	t.Helper()
	b, err := pack()
	if err != nil {
		t.Fatal(err)
	}
	c := carried(t.TempDir())
	files := map[string]string{"pack": string(b)}
	if agent.InSession() { // then the holder lets nobody in who is in the real job object
		files["job"] = fmt.Sprintf(`Local\workmate-test-%x`, rand.Uint64())
	}
	if on {
		files["on"] = ""
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(string(c), name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	was := opened
	t.Cleanup(func() { opened = was })
	opened = c.into
	t.Setenv(carriesHolder, string(c))
	return c
}

// running are the programs of this user with this name that a parent started, or all if it is 0.
func running(t *testing.T, name string, parent uint32) (pids []uint32) {
	t.Helper()
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(all)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(all, &p); err == nil; err = windows.Process32Next(all, &p) {
		if windows.UTF16ToString(p.ExeFile[:]) == name && (parent == 0 || p.ParentProcessID == parent) {
			pids = append(pids, p.ProcessID)
		}
	}
	return pids
}

// holdersOf are the holders that run from the settings in this folder. More than one is a
// failure by itself.
func holdersOf(t *testing.T, dir string) (pids []uint32) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "app", holderDir, holderName+"*"))
	for _, f := range files {
		for _, pid := range running(t, filepath.Base(f), 0) {
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
			if err != nil {
				continue // it just ended
			}
			path := make([]uint16, windows.MAX_LONG_PATH)
			n := uint32(len(path))
			err = windows.QueryFullProcessImageName(h, 0, &path[0], &n)
			windows.CloseHandle(h)
			a, _ := os.Stat(f)
			if b, _ := os.Stat(windows.UTF16ToString(path[:n])); err == nil && a != nil && b != nil && os.SameFile(a, b) {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

// agentsOf are the made-up agents that this program started itself.
func agentsOf(t *testing.T, parent uint32) []uint32 {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return running(t, filepath.Base(self), parent)
}

// theHolder waits for the holder of an app, with this many agents in it.
func theHolder(t *testing.T, dir string, agents int) (pid uint32, in []uint32) {
	t.Helper()
	eventually(t, fmt.Sprintf("a holder with %d agents", agents), func() bool {
		all := holdersOf(t, dir)
		if len(all) != 1 {
			return false
		}
		pid, in = all[0], agentsOf(t, all[0])
		return len(in) == agents
	})
	return pid, in
}

// allEnded waits until these programs are gone, at most five seconds.
func allEnded(t *testing.T, watched []windows.Handle) {
	t.Helper()
	began := time.Now()
	for _, h := range watched {
		if x, err := windows.WaitForSingleObject(h, uint32(max(0, 5*time.Second-time.Since(began)).Milliseconds())); err != nil || x != windows.WAIT_OBJECT_0 {
			t.Errorf("something still runs after 5 seconds: %v", err)
		}
	}
}

func watch(t *testing.T, pids ...uint32) (all []windows.Handle) {
	t.Helper()
	for _, pid := range pids {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		all = append(all, h)
	}
	return all
}

func (k *keeper) files() (names []string) {
	list, _ := os.ReadDir(filepath.Join(k.dir, "app", holderDir))
	for _, f := range list {
		names = append(names, f.Name())
	}
	return names
}

func (k *keeper) turns(on bool) {
	k.t.Helper()
	if code, text := press(k.app, http.MethodPost, "/app/through", map[string]bool{"on": on}); code != http.StatusNoContent {
		k.t.Fatal(code, text)
	}
}

func (k *keeper) answers(text string) {
	k.t.Helper()
	n := k.count(wire.Done)
	if k.id == "" {
		k.begin(text)
	} else {
		k.say(text)
	}
	eventually(k.t, "an answer to "+text, func() bool { return k.count(wire.Done) == n+1 })
}

// ---- What the switch does ----

// The switch counts for agents that start after it, both ways and without a restart. Off is
// as it was before there was a holder: no file, no folder, no program.
func TestTheSwitchOfTheHolder(t *testing.T) {
	carrying(t, false)
	k := newKeeper(t)
	nothing := func(when string) {
		t.Helper()
		eventually(t, when+" there is nothing of a holder", func() bool {
			_, err := os.Stat(filepath.Join(k.dir, "app", holderDir))
			return os.IsNotExist(err) && len(holdersOf(t, k.dir)) == 0
		})
	}
	before := len(agentsOf(t, uint32(os.Getpid())))
	direct := func() int { return len(agentsOf(t, uint32(os.Getpid()))) - before }
	k.answers("one")
	nothing("with the switch off")
	if x := throughIn(t, k.app); !x.Has || x.On || x.Problem != "" || direct() != 1 {
		t.Errorf("%+v, with %d agents of its own", x, direct())
	}

	k.turns(true)
	theHolder(t, k.dir, 0)
	k.answers("two") // the agent that ran already stays where it is
	theHolder(t, k.dir, 0)
	if x := throughIn(t, k.app); !x.On || x.Problem != "" || direct() != 1 {
		t.Errorf("%+v, with %d agents of its own", x, direct())
	}
	k.app.opt.Agent.Stop(k.id)
	k.answers("three")
	pid, _ := theHolder(t, k.dir, 1)
	if direct() != 0 || len(k.files()) != 1 {
		t.Errorf("%d agents of its own, and the files %q", direct(), k.files())
	}

	k.turns(false)
	k.answers("four")
	if now, _ := theHolder(t, k.dir, 1); now != pid {
		t.Error("the agent does not go on where it was")
	}
	k.app.opt.Agent.Stop(k.id)
	nothing("once the last agent ended")
	k.answers("five")
	nothing("switched off")
	if direct() != 1 {
		t.Errorf("%d agents of its own", direct())
	}

	// It stays as it was chosen after a restart.
	k.turns(true)
	k.stopApp()
	k.boot()
	if !k.app.Config().Through || !k.app.through.on.Load() {
		t.Error("the choice is lost")
	}
	k.answers("six")
	theHolder(t, k.dir, 1)
}

// A file that is not the holder of this app is never started. It is replaced, and if that
// cannot be done, the agent starts the usual way and the settings say why.
func TestAWrongHolderIsNeverStarted(t *testing.T) {
	carrying(t, true)
	k := newKeeper(t)
	_, name, err := k.app.carries()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder(t, k.dir, "app", holderDir), name)
	wrong, err := os.ReadFile(filepath.Join(os.Getenv("SystemRoot"), "System32", "where.exe")) // a real program, that ends at once
	if err != nil {
		t.Fatal(err)
	}
	puts := func() {
		t.Helper()
		if err := os.WriteFile(file, wrong, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	puts()
	k.answers("one")
	theHolder(t, k.dir, 1)
	if b, err := os.ReadFile(file); err != nil || string(b) == string(wrong) {
		t.Errorf("the wrong file is still there: %v", err)
	}

	k.turns(false)
	k.app.opt.Agent.Stop(k.id)
	eventually(t, "the holder is gone", func() bool { return len(k.files()) == 0 })
	k.app.through.disk.Lock() // or the app tidies up between these
	folder(t, filepath.Dir(file))
	puts()
	p, _ := windows.UTF16PtrFromString(file)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	k.app.through.disk.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { windows.CloseHandle(h) }()
	k.turns(true)
	k.answers("two")
	if x := throughIn(t, k.app); !x.On || x.Problem == "" {
		t.Errorf("the settings say %+v", x)
	}
	if n := len(holdersOf(t, k.dir)); n != 0 {
		t.Errorf("%d programs run from the wrong file", n)
	}
	if b, _ := os.ReadFile(filepath.Join(k.dir, "app", "workmate.log")); !strings.Contains(string(b), "agents start the usual way: ") {
		t.Errorf("the log says %q", b)
	}

	// Off and on tries again.
	windows.CloseHandle(h)
	h = 0
	k.turns(false)
	k.turns(true)
	theHolder(t, k.dir, 0)
	if x := throughIn(t, k.app); x.Problem != "" {
		t.Errorf("the settings still say %+v", x)
	}
}

// The program that is started is the one that was looked at.
func TestTheHolderThatStartsIsTheOneThatWasLookedAt(t *testing.T) {
	carrying(t, true)
	k := newKeeper(t)
	program, name, err := k.app.carries()
	if err != nil {
		t.Fatal(err)
	}
	at, one, two := filepath.Join(k.dir, "app", holderDir), folder(t, k.dir, "one"), folder(t, k.dir, "two")
	putFile(t, filepath.Join(two, name))
	leads := links()["junction"]
	leads(t, one, at)
	path, letGo, err := k.app.holderFile()
	if err != nil {
		t.Fatal(err)
	}
	defer letGo()
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	leads(t, two, at)
	if b, err := os.ReadFile(filepath.Join(at, name)); err != nil || string(b) != "x" {
		t.Fatalf("the folder leads nowhere else, so this says nothing: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(program) {
		t.Errorf("another file would start: %d bytes, %v", len(b), err)
	}
}

// Nobody can change, replace or remove the file while it is looked at and started.
func TestTheHolderStaysTheSameWhileItStarts(t *testing.T) {
	carrying(t, true)
	k := newKeeper(t)
	path, letGo, err := k.app.holderFile()
	if err != nil {
		t.Fatal(err)
	}
	other := putFile(t, filepath.Join(k.dir, "other"))
	ways := map[string]func() error{
		"written": func() error {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err == nil {
				f.Close()
			}
			return err
		},
		"replaced": func() error { return os.Rename(other, path) },
		"removed":  func() error { return os.Remove(path) },
	}
	for how, try := range ways {
		if try() == nil {
			t.Errorf("it can be %s", how)
		}
	}
	letGo()
	for _, how := range []string{"written", "replaced", "removed"} {
		if err := ways[how](); err != nil {
			t.Errorf("it cannot be %s after that, so this says nothing: %v", how, err)
		}
	}
}

// Files of other versions go when the app starts. One that is in use stays, and does not
// keep the app waiting, and neither goes what is not of the holder.
func TestOldHoldersGo(t *testing.T) {
	carrying(t, true)
	k := newKeeper(t)
	k.answers("one")
	_, now, _ := k.app.carries()
	k.stopApp()
	dir := filepath.Join(k.dir, "app", holderDir)
	old, used, half, other := holderName+"0000000000000000.exe", holderName+"1111111111111111.exe", ".new-1", "notes.txt"
	for _, f := range []string{old, used, half, other} {
		putFile(t, filepath.Join(dir, f))
	}
	p, _ := windows.UTF16PtrFromString(filepath.Join(dir, used))
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	k.boot()
	want := []string{now, used, other}
	slices.Sort(want)
	eventually(t, "the old ones are gone", func() bool { return slices.Equal(k.files(), want) })
	k.stopApp()
	windows.CloseHandle(h)
	k.boot()
	eventually(t, "the last one is gone too", func() bool { return len(k.files()) == 2 })
	k.answers("two")
	theHolder(t, k.dir, 1)
}

// If the holder is ended, its agents are ended with it. For a session that is an agent that
// ended by itself: nothing goes on without a person, and no question is answered.
func TestTheHolderEndsUnderAnApp(t *testing.T) {
	carrying(t, true)
	k := newKeeper(t)
	k.begin("run the command")
	eventually(t, "a command is asked", func() bool { return k.count(wire.Ask) == 1 })
	pid, in := theHolder(t, k.dir, 1)
	all := watch(t, append(in, pid)...)
	k.app.works.pending.Wait()
	if err := windows.TerminateProcess(all[1], 1); err != nil {
		t.Fatal(err)
	}
	allEnded(t, all)
	eventually(t, "it is marked", func() bool { return k.last(wire.Stopped).Cut == wire.CutOpen })
	k.app.works.pending.Wait()
	time.Sleep(300 * time.Millisecond)
	if k.times(cutText) != 0 || k.count(wire.Done) != 0 || k.last(wire.Answer).OK {
		t.Errorf("it went on without a person: %q", k.heard())
	}
	if code := k.goOn(); code != http.StatusNoContent {
		t.Errorf("a person lets it go on: %d", code)
	}
	eventually(t, "it goes on", func() bool { return k.count(wire.Done) == 1 && k.times(cutText) == 1 })
}

// However an app ends, nothing that it started runs after five seconds.
func TestNothingStaysOfAnAppWithAHolder(t *testing.T) {
	for _, hard := range []bool{false, true} {
		t.Run(map[bool]string{false: "it closes", true: "it is ended hard"}[hard], func(t *testing.T) {
			carrying(t, false)
			var u *updater
			one, two := "", ""
			if hard { // in a process of its own
				u = newAlone(t, false)
				if code, text := u.do(u.phone, "POST", "/app/through", map[string]bool{"on": true}, nil); code != http.StatusNoContent {
					t.Fatal(code, text)
				}
				one, two = u.startsAs("", "run slow a"), u.startsAs("", "run quick q")
			} else {
				u = newAsker(t)
				u.turns(true)
				one, two = u.starts("run slow a"), u.starts("run quick q")
			}
			u.replies("phone", one, u.asked(one, 1).ID, true)
			u.until("ran", "slow a")
			question := u.asked(two, 1)
			pid, in := theHolder(t, u.dir, 2)
			all := watch(t, append(in, pid)...)
			began := time.Now()
			u.stopApp()
			allEnded(t, all)
			t.Logf("all was gone after %v", time.Since(began).Round(time.Millisecond))
			if n := u.did("done", "slow a"); n != 0 {
				t.Error("the command went on")
			}
			if hard {
				u.starting()
			} else {
				u.boot()
			}
			eventually(t, "the question is there", func() bool { return u.asked(two, 1).ID != "" })
			if n := u.did("ran", "quick q"); n != 0 {
				t.Errorf("a question got an answer: %+v", question)
			}
		})
	}
}

// What holds for memory, stopping, restarts and updates holds for agents in the holder too, so
// those tests run once more. They are in three, because GitHub runs parts beside each other.
func inTheHolder(t *testing.T, tests map[string]func(*testing.T)) {
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			// An agent waits up to 10 seconds for the holder and 12 for its own start in there,
			// and all other sessions wait behind it. Who gives up sooner takes a message that is
			// on its way for one that is lost.
			was := inTime
			inTime = 30 * time.Second
			t.Cleanup(func() { inTime = was })
			c := carrying(t, true)
			t.Cleanup(func() { // after the test, or it says nothing
				if c.told("starts") == "" || c.told("problems") != "" {
					t.Errorf("the agents did not all start in the holder: %q %q", c.told("starts"), c.told("problems"))
				}
			})
			test(t)
		})
	}
}

func TestMemoryInTheHolder(t *testing.T) {
	inTheHolder(t, map[string]func(*testing.T){
		"many sessions wait for memory":    TestManySessionsWaitForMemory,
		"stop always ends":                 TestStopAlwaysEnds,
		"idle agents make room":            TestIdleAgentsMakeRoom,
		"work in the background goes last": TestWorkInTheBackgroundMakesRoomLast,
		"the largest stops":                TestTheLargestStopsWhenMemoryRunsOut,
		"a kept folder has none of before": TestAnAgentOfBeforeDoesNotStayInAKeptFolder,
	})
}

func TestRestartsInTheHolder(t *testing.T) {
	inTheHolder(t, map[string]func(*testing.T){
		"a waiting message survives its agent": TestAWaitingMessageSurvivesItsAgent,
		"a waiting message survives a restart": TestAWaitingMessageSurvivesARestart,
		"a cut turn goes on":                   TestACutTurnGoesOn,
		"a cut command waits for a person":     TestACutCommandWaitsForAPerson,
		"a crash waits for a person":           TestACrashWaitsForAPerson,
		"a stopped turn stays stopped":         TestAStoppedTurnStaysStopped,
		"an app that stops is no person":       TestAnAppThatStopsIsNoPerson,
		"a late stop leaves the next message":  TestALateStopLeavesTheNextMessage,
	})
}

func TestUpdatesInTheHolder(t *testing.T) {
	inTheHolder(t, map[string]func(*testing.T){
		"a held command runs once":              TestAHeldCommandRunsOnceAfterTheUpdate,
		"long work is for a person":             TestLongWorkIsForAPerson,
		"a person ends one piece":               TestAPersonEndsOnePiece,
		"a summary is not cut off":              TestASummaryIsNotCutOff,
		"an update is called off":               TestAnUpdateIsCalledOff,
		"memory runs out during an update":      TestMemoryRunsOutDuringAnUpdate,
		"a person updates at once":              TestAPersonUpdatesAtOnce,
		"messages arrive with an update":        TestMessagesArriveWhenAPersonUpdatesAtOnce,
		"an answer counts once":                 TestAnAnswerCountsOnceWhenAPersonUpdatesAtOnce,
		"an app that is alone and its replacer": TestAnAppAloneIsReplaced,
	})
}

// An agent that lives outside the app counts as well: at work it keeps its folder, and without
// work it goes before the folder does.
func TestAMoveWithTheHolder(t *testing.T) {
	inTheHolder(t, map[string]func(*testing.T){
		"at work":      TestWhatIsAtWorkKeepsAFolder,
		"a question":   TestAQuestionKeepsAFolder,
		"without work": TestAMessageInAMove,
	})
}

// The path that is started leads to the file that was looked at, whatever the folder of the
// settings is called. Windows reads some names in another way than they are on the disk:
// then nothing starts.
func TestThePathOfTheHolderLeadsToIt(t *testing.T) {
	want := sha256.Sum256([]byte("the holder"))
	for name, starts := range map[string]bool{
		"set": true, "in the middle": true, "réglages 設定": true, "set~1": true, "a.b": true,
		"set.": false, "set ": false, "set. .": false,
	} {
		t.Run(name, func(t *testing.T) {
			top, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			folder(t, top, "set") // where the short form of the odd ones leads
			if err := os.WriteFile(filepath.Join(top, "set", "holder.exe"), []byte("something else"), 0o600); err != nil {
				t.Fatal(err)
			}
			long := `\\?\` + top + `\` + name // or Windows would make the other one
			if err := os.MkdirAll(long, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(long) })
			if err := os.WriteFile(long+`\holder.exe`, []byte("the holder"), 0o600); err != nil {
				t.Fatal(err)
			}
			path, letGo, err := pinned(long+`\holder.exe`, want)
			if (err == nil) != starts {
				t.Errorf("it gives %q and %v", path, err)
			}
			if err != nil {
				// What does not start is not held either.
				if err := os.Remove(long + `\holder.exe`); err != nil {
					t.Errorf("it is still held: %v", err)
				}
				return
			}
			defer letGo()
			if b, err := os.ReadFile(path); err != nil || string(b) != "the holder" {
				t.Errorf("%s is %q: %v", path, b, err)
			}
		})
	}
}

// Other ways to the same folder give the path of the file itself.
func TestOtherWaysToTheHolder(t *testing.T) {
	want := sha256.Sum256([]byte("the holder"))
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := folder(t, top, "a long name of a folder")
	file := filepath.Join(real, "holder.exe")
	if err := os.WriteFile(file, []byte("the holder"), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(top, "junction")
	links()["junction"](t, real, junction)
	ways := map[string]string{"junction": junction}
	in, _ := windows.UTF16PtrFromString(real)
	b := make([]uint16, windows.MAX_LONG_PATH)
	if n, err := windows.GetShortPathName(in, &b[0], uint32(len(b))); err == nil && !strings.EqualFold(windows.UTF16ToString(b[:n]), real) {
		ways["short name"] = windows.UTF16ToString(b[:n])
	} else {
		t.Log("this disk makes no short names")
	}
	for how, dir := range ways {
		path, letGo, err := pinned(filepath.Join(dir, "holder.exe"), want)
		if err != nil {
			t.Errorf("%s: %v", how, err)
			continue
		}
		letGo()
		if path != file {
			t.Errorf("%s: %s, want %s", how, path, file)
		}
	}
}
