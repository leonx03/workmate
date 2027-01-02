// Package replace puts a new version of Workmate in place while sessions are at
// work: the app, the server or both. If the new one does not work, the old one
// comes back. It is all of the program workmate-update.
//
// Two things hold at each moment, also after a power cut. At the place of the app
// is a whole version, the old or the new one. And what is there to do is on disk
// before it is done, so a next start of this program knows how to go on.
package replace

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

const usage = `workmate-update replaces Workmate while sessions are at work, and goes back if the
new version does not work. Start it in a window of your own, never from a session.

  -app FILE       the app in use
  -new FILE       the new app
  -replace "..."  the command that replaces the server
  -back "..."     the command that puts the old server back
  -server "..."   the command that reaches workmate-server, for example
                  "docker compose exec -T server workmate-server"
  -computer NAME  the computer whose sessions have to rest, if that is not this one,
                  or its ID if two have the same name
  -settings DIR   the settings of the app, if they are not in the usual place
  -apart          go on without this window and without questions
  -ready          replace nothing yet, but put this version ready. The window of
                  Workmate then has a button for it. Your own build script can do this
  -commit NAME    with -ready: the commit of the new version, if the app does not say so
  -release FILE   with -ready, and instead of -new: the release.signed of a release.
                  Its files are beside it. It is proved before anything of it is used.
                  Without -server it finds a server in Docker on this computer by itself,
                  if compose.yaml of Workmate made it, and that is replaced too
  -running NAME   the release that the app in use is. The app itself says this. Without
                  it, the time of the commit in the file of the app decides what is newer
  -go ID          replace with what was put ready under this ID. The button does this

Give -app and -new, or -replace and -back, or all four. What you leave out stays as
it is. Without -server it asks the app itself, if that is its own server.

A command is a program and its words. Words with spaces stand between quotes, and no
shell reads them. For more than one command, give a script, with its full path.

It ends with 0 if the new version is there, 1 if it was called off, 2 if it cannot
begin, and 5 if the old version is back. The same is in replace.json in the settings.
If it was cut off, start it again with the same words: it first repairs that.
`

// Exit codes.
const (
	exitDone   = 0
	exitOff    = 1
	exitCannot = 2
	exitBack   = 5
)

// apartMark is set for the part that goes on without a window. That one looks anew
// whether a session started it, so setting it is no way around.
const apartMark = "WORKMATE_UPDATE_APART"

// inSession is only another function in tests, which a session can run.
var inSession = agent.InSession

// times are fields, so that a test can make them short.
type times struct {
	Look    time.Duration // between two looks at how far it is
	Ask     time.Duration // for one answer
	Lost    time.Duration // without any answer while sessions come to rest
	Answer  time.Duration // for a server that was replaced
	Link    time.Duration // for an app to link
	Silent  time.Duration // the same for an app that is its own server, as long as nothing answers there
	Relink  time.Duration // for an app that is away for a moment only, when a version is put ready
	Settle  time.Duration // a new app has to stay that long
	Close   time.Duration // for an app to close by itself
	End     time.Duration // for a program that the system does not let us end
	Gone    time.Duration // for one that was ended to be gone, which takes long on a busy computer
	InUse   time.Duration // for a file that something else still uses
	Command time.Duration // for a command that replaces the server
}

var usual = times{Look: 2 * time.Second, Ask: 30 * time.Second, Lost: time.Minute, Answer: time.Minute, Link: 2 * time.Minute, Relink: 15 * time.Second, Silent: 5 * time.Minute,
	Settle: 5 * time.Second, Close: 20 * time.Second, End: 10 * time.Second, Gone: 5 * time.Minute, InUse: 30 * time.Second, Command: 15 * time.Minute}

type options struct {
	reach, renew, back []string // commands, as words
	app, fresh         string   // full names
	settings           string
	moved              bool   // the settings are not where the app looks by itself
	computer           string // by its name or ID, if the person gave that
	name               string // of this computer, as its app calls it
	apart              bool
	release            string       // the release.signed to put ready
	running            string       // the release that the app in use is, if that is known
	ready              *ready.Offer // only write this down
	offer              *ready.Offer // do what this says
	key                string       // of this computer, as its app shows it to the server
	docker             bool         // the server is in Docker, and is replaced without commands
	dock               *dock        // that one, once it was found to put a version ready
}

// Main is the whole program. It gives the exit code.
func Main(args []string, in io.Reader, out io.Writer) int { return run(args, in, out, usual) }

func run(args []string, in io.Reader, out io.Writer, t times) int {
	alone := os.Getenv(apartMark) != ""
	os.Unsetenv(apartMark) // not for what this starts
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return exitCannot
	}
	o, err := parse(args, out)
	if errors.Is(err, flag.ErrHelp) {
		return exitDone
	}
	if err == nil && inSession() { // also to put a version ready
		err = errors.New("a session cannot start this, because its own agent is stopped for it; use a window of your own")
	}
	if err == nil && o.apart && !alone {
		return goApart(out)
	}
	// Whoever started the part without a window waits for one word: it goes on, or
	// why not. After that nobody listens any more.
	first := func(code int, text string) {
		if alone {
			fmt.Fprintf(out, "%d%s\n", code, text)
			if f, ok := out.(*os.File); ok {
				f.Close()
			}
			out = io.Discard
		} else if text != "" {
			fmt.Fprintln(out, text)
		}
	}
	if err != nil {
		first(exitCannot, err.Error())
		return exitCannot
	}
	if o.ready != nil {
		return o.putReady(out, t)
	}
	free, err := lock(filepath.Join(o.settings, "replace.lock"))
	if err != nil {
		if errors.Is(err, errTaken) {
			err = errors.New("another workmate-update is at work already")
		}
		first(exitCannot, err.Error())
		return exitCannot
	}
	defer free()
	r := &runner{o: o, t: t, dir: o.settings}
	if alone {
		first(0, "It goes on without this window. How it went will be in "+r.file())
	} else if in != nil {
		r.in = bufio.NewReader(in)
		r.person = true
	}
	r.out = out
	r.reaches()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		for range signals {
			if r.busy.Load() {
				r.say("Not now: something is being replaced. It ends by itself.")
			} else {
				cancel()
			}
		}
	}()
	return r.do(ctx)
}

// reaches looks each time which way it is: what was cut off can have had another one.
func (r *runner) reaches() {
	r.ask = func(ctx context.Context, out io.Writer, args ...string) int {
		switch {
		case r.st.Docker != nil:
			return r.st.Docker.asks(ctx, out, args...)
		case r.o.docker: // it was not found yet
			return server.UpdateNoServer
		case len(r.o.reach) > 0:
			return r.command(ctx, out, args...)
		}
		return r.socket(ctx, out, args...)
	}
}

func parse(args []string, out io.Writer) (o options, err error) {
	var reach, renew, back, commit, goes string
	puts := false
	f := flag.NewFlagSet("workmate-update", flag.ContinueOnError)
	f.SetOutput(io.Discard) // it would show the words that it does not know
	f.StringVar(&o.app, "app", "", "")
	f.StringVar(&o.fresh, "new", "", "")
	f.StringVar(&renew, "replace", "", "")
	f.StringVar(&back, "back", "", "")
	f.StringVar(&reach, "server", "", "")
	f.StringVar(&o.computer, "computer", "", "")
	f.StringVar(&o.settings, "settings", "", "")
	f.BoolVar(&o.apart, "apart", false, "")
	f.BoolVar(&puts, "ready", false, "")
	f.StringVar(&commit, "commit", "", "")
	f.StringVar(&goes, "go", "", "")
	f.StringVar(&o.release, "release", "", "")
	f.StringVar(&o.running, "running", "", "")
	if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(out, usage)
		return o, err
	} else if err != nil || f.NArg() > 0 {
		return o, errors.New("there is a word that it does not know, or a command without quotes around it; without any words it says what it takes")
	}
	if err := o.finds(); err != nil {
		return o, err
	}
	if goes != "" {
		given := false
		f.Visit(func(x *flag.Flag) {
			given = given || !slices.Contains([]string{"go", "settings", "apart", "running"}, x.Name)
		})
		if given {
			return o, errors.New("with -go all the rest was said when the version was put ready")
		}
		x, err := ready.Read(o.settings)
		if err != nil {
			return o, fmt.Errorf("what was put ready cannot be read: %w", err)
		} else if x == nil || x.ID != goes {
			return o, errNotReady
		} else if err := ready.Same(x.All()...); err != nil {
			return o, err
		} else if err := os.Chdir(x.Dir); err != nil { // its commands count from there
			return o, err
		}
		o.offer, o.app, o.fresh, o.computer = x, x.App.Path, x.New.Path, x.Computer
		reach, renew, back, o.docker = x.Reach, x.Replace, x.Back, x.Docker
	}
	switch {
	case puts && (o.apart || o.app == ""):
		return o, errors.New("-ready needs -app and -new, and only writes them down")
	case commit != "" && !puts:
		return o, errors.New("-commit belongs to -ready")
	case o.release != "" && (!puts || o.fresh != "" || commit != ""):
		return o, errors.New("-release belongs to -ready, and takes the place of -new and -commit")
	case o.running != "" && o.release == "" && goes == "":
		return o, errors.New("-running belongs to -release")
	case o.release == "" && (o.app == "") != (o.fresh == ""):
		return o, errors.New("-app and -new belong together")
	case (renew == "") != (back == ""):
		return o, errors.New("-replace and -back belong together")
	case o.app == "" && renew == "":
		return o, errors.New("nothing to replace: give -app and -new, or -replace and -back")
	case renew != "" && reach == "":
		return o, errors.New("to replace the server, -server has to say how to reach it")
	}
	for _, c := range []struct {
		name, text string
		to         *[]string
	}{{"-server", reach, &o.reach}, {"-replace", renew, &o.renew}, {"-back", back, &o.back}} {
		if c.text == "" {
			continue
		}
		if *c.to, err = words(c.text); err != nil {
			return o, fmt.Errorf("%s: %w", c.name, err)
		}
		if _, err := exec.LookPath((*c.to)[0]); err != nil {
			return o, fmt.Errorf("%s: that program is not there: %w", c.name, err)
		}
	}
	if _, err := release.Number(o.running); o.running != "" && err != nil {
		return o, fmt.Errorf("-running: %w", err)
	}
	var cfg struct{ Name, Home, Key string }
	if b, err := os.ReadFile(filepath.Join(o.settings, "config.json")); err != nil {
		return o, fmt.Errorf("no app has its settings there: %w", err)
	} else if json.Unmarshal(b, &cfg) == nil {
		o.name, o.key = cfg.Name, cfg.Key // else whose says so; what was cut off can still be repaired
	}
	if o.release != "" && reach == "" {
		// An app that is its own server has that in its settings. An older version drops the
		// choice of the person, and then the folder tells.
		inside := cfg.Home == homeHere || cfg.Home == "" && is(o.settings, "server")
		o.docker = !inside && cfg.Home != homeAsk
	}
	for _, p := range []*string{&o.app, &o.fresh, &o.release} {
		if *p == "" {
			continue
		}
		if *p, err = filepath.Abs(*p); err != nil {
			return o, err
		}
		if real, err := filepath.EvalSymlinks(*p); err == nil {
			*p = real // what stands there is replaced, and not a link to it
		}
	}
	for _, ext := range []string{newExt, oldExt} { // before anything is tidied
		if o.app != "" && sameFile(o.fresh, o.app+ext) {
			return o, fmt.Errorf("%s is a file of this program itself; give the new version another name", o.fresh)
		}
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		return o, errors.New("this works on Windows and Linux only")
	}
	if puts {
		o.ready, err = o.offers(commit, reach, renew, back)
	}
	return o, err
}

// finds looks where the settings are.
func (o *options) finds() (err error) {
	o.moved = o.settings != ""
	if !o.moved {
		o.settings = os.Getenv("WORKMATE_DIR")
	}
	if o.settings == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		o.settings = filepath.Join(base, "workmate")
	}
	o.settings, err = filepath.Abs(o.settings)
	return err
}

// words splits a command. Quotes keep words together, and nothing else counts, so
// a path of Windows is what it says.
func words(s string) (out []string, err error) {
	var b strings.Builder
	quote, in := rune(0), false
	for _, c := range s {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			b.WriteRune(c)
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == ' ' || c == '\t':
			if in {
				out = append(out, b.String())
				b.Reset()
			}
			in = false
		default:
			b.WriteRune(c)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote does not close")
	}
	if in {
		out = append(out, b.String())
	}
	if len(out) == 0 || out[0] == "" {
		return nil, errors.New("there is no command in it")
	}
	return out, nil
}

// goApart starts this program once more, so that it lives on without the one that
// started it, and passes on its first word.
func goApart(out io.Writer) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(out, err)
		return exitCannot
	}
	from, to, err := os.Pipe()
	if err != nil {
		fmt.Fprintln(out, err)
		return exitCannot
	}
	defer from.Close()
	_, err = startApart(func() *exec.Cmd {
		c := exec.Command(self, os.Args[1:]...)
		c.Env = append(os.Environ(), apartMark+"=1")
		c.Stdout = to
		return c
	})
	to.Close()
	if err != nil {
		fmt.Fprintln(out, err)
		return exitCannot
	}
	b, _ := io.ReadAll(io.LimitReader(from, 8<<10))
	if len(b) < 2 || b[0] < '0' || b[0] > '9' {
		fmt.Fprintln(out, "it did not begin")
		return exitCannot
	}
	out.Write(b[1:])
	return int(b[0] - '0')
}

// runner is one start of it.
type runner struct {
	o      options
	t      times
	dir    string // with the settings
	st     state
	out    io.Writer
	in     *bufio.Reader
	typed  <-chan string // the lines of the person, once the first was asked
	person bool          // somebody is there to choose
	leads  bool          // this update is ours, so we may call it off
	stays  bool          // the new server does not go back
	leaves bool          // the old app was asked to close and ended, and was not gone yet
	busy   atomic.Bool   // something is half done, so nobody can stop it now

	// ask gives workmate-server a word of an update. It gives the exit code of that,
	// and 5 if nothing answers.
	ask func(ctx context.Context, out io.Writer, args ...string) int

	// Only a test sets these: what runs from the place of the app, and what ends it.
	looks func() ([]int, error)
	ends  func(pid int) error
}

func (r *runner) runs() ([]int, error) {
	if r.looks != nil {
		return r.looks()
	}
	return runsFrom(r.st.Place)
}

func (r *runner) end(pid int) error {
	if r.ends != nil {
		return r.ends(pid)
	}
	return end(pid)
}

func (r *runner) say(format string, a ...any) {
	fmt.Fprintf(r.out, time.Now().Format("15:04:05 ")+format+"\n", a...)
}

func (r *runner) alone() bool {
	return len(r.o.reach) == 0 && !r.o.docker && r.st.Docker == nil
}

// renews reports whether the server is replaced too.
func (r *runner) renews() bool { return len(r.o.renew) > 0 || r.st.Docker.renews() }

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// ---- Asking the server ----

// command asks by a command that the person gave.
func (r *runner) command(ctx context.Context, out io.Writer, args ...string) int {
	c := exec.CommandContext(ctx, r.o.reach[0], slices.Concat(r.o.reach[1:], []string{"update"}, args)...)
	c.Stdout, c.WaitDelay = out, 5*time.Second
	if r.person {
		c.Stderr = r.out
	} else {
		hide(c)
	}
	var no *exec.ExitError
	if err := c.Run(); errors.As(err, &no) && no.ExitCode() > 0 {
		return no.ExitCode()
	} else if err != nil {
		return server.UpdateNoServer
	}
	return 0
}

// socket asks the app itself, if it is its own server.
func (r *runner) socket(ctx context.Context, out io.Writer, args ...string) int {
	g, code := &gate{w: out}, make(chan int, 1)
	go func() { code <- server.UpdateCommand(server.AdminSocket(filepath.Join(r.dir, "server")), args, g) }()
	select {
	case c := <-code:
		return c
	case <-ctx.Done():
		g.shut()
		return server.UpdateNoServer
	}
}

// gate passes on what is written, until nobody wants it any more.
type gate struct {
	mu sync.Mutex
	w  io.Writer
}

func (g *gate) Write(b []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.w.Write(b)
}

func (g *gate) shut() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.w = io.Discard
}

var errSilent = errors.New("the server does not answer")

func (r *runner) status(ctx context.Context) (x server.UpdateState, err error) {
	ctx, cancel := context.WithTimeout(ctx, r.t.Ask)
	defer cancel()
	var b strings.Builder
	r.ask(ctx, &b, "status") // its code says nothing that is not in there
	return readState(b.String())
}

// act asks for something that is done at once, and gives why not.
func (r *runner) act(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), r.t.Ask)
	defer cancel()
	var b strings.Builder
	switch code := r.ask(ctx, &b, args...); code {
	case 0:
		return nil
	case server.UpdateCannot:
		return errors.New(clip(b.String(), 300))
	default:
		return errSilent
	}
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if x := []rune(s); len(x) > n {
		s = string(x[:n]) + "…"
	}
	return s
}

// errOff is an update that somebody called off, or that ended before its time.
type errOff struct{ why string }

func (e errOff) Error() string { return e.why }

// ready brings all sessions to a safe point. Each way out without an error means
// that the server said so just now.
func (r *runner) ready(ctx context.Context) error {
	for range 5 {
		x, err := r.status(ctx)
		if err == nil && r.st.mine(x) && x.Phase == wire.UpdateReady {
			r.leads = true
			r.st.know(x)
			return nil
		}
		if err := r.act("prepare", cmp.Or(r.st.ComputerID, r.st.Computer)); err != nil {
			return err
		}
		r.leads = true
		r.say("The sessions come to a safe point. This can take long.")
		switch r.wait(ctx) {
		case server.UpdateReadyNow: // or the app started anew meanwhile, and then once more
		case server.UpdateOffNow:
			why := "it was called off"
			if x, err := r.status(ctx); err == nil && !r.st.mine(x) {
				why = errNotOurs.Error()
			} else if err == nil && x.Why != "" {
				why = x.Why
			}
			return errOff{why}
		default:
			if ctx.Err() != nil {
				return errOff{"you stopped it"}
			}
			return errSilent
		}
	}
	return errOff{"the app starts anew again and again"}
}

var errNotOurs = errors.New("the update of another computer goes on there now")

// wait gives the code of the end. Without a person here it only looks: then the
// choice of what takes long is for the page, and nothing here may say to wait on.
func (r *runner) wait(ctx context.Context) int {
	lost := r.t.Lost
	if r.alone() {
		lost = r.t.Silent // the server goes and comes with the app
	}
	for heard := time.Now(); r.person && ctx.Err() == nil; {
		began := time.Now()
		code := r.ask(ctx, r.out, "wait")
		if code != server.UpdateChoose {
			if code != server.UpdateNoServer || !r.alone() {
				return code
			}
			if _, err := r.status(ctx); err == nil {
				heard = time.Now()
			} else if time.Since(heard) > lost {
				return code
			}
			pause(ctx, r.t.Look-time.Since(began))
			continue
		}
		heard = time.Now()
		if x, err := r.status(ctx); err == nil && !r.st.mine(x) {
			return server.UpdateOffNow // that choice is not for here
		}
		r.choose(ctx)
	}
	for heard := time.Now(); ctx.Err() == nil; pause(ctx, r.t.Look) {
		x, err := r.status(ctx)
		if err == nil {
			heard = time.Now()
			if !r.st.mine(x) {
				return server.UpdateOffNow
			} else if x.Code == server.UpdateReadyNow || x.Code == server.UpdateOffNow {
				return x.Code
			}
		} else if time.Since(heard) > lost {
			return server.UpdateNoServer
		}
	}
	return server.UpdateNoServer
}

// choose lets the person choose, until that is not needed any more or they want to
// wait on. Asking wait once more says that to the server.
func (r *runner) choose(ctx context.Context) {
	for {
		fmt.Fprint(r.out, "Type w to wait on, c to call it off, or the ID of what has to end: ")
		line, ok, chosen := r.line(ctx)
		if chosen {
			fmt.Fprintln(r.out)
			r.say("That was chosen on the page.")
			return
		} else if !ok {
			if r.person = false; ctx.Err() == nil {
				r.say("Nobody is here to choose, so that is for the page of Workmate now.")
			}
			return
		}
		switch strings.ToLower(line) {
		case "":
			continue
		case "w":
			return
		case "c":
			if err := r.callOff(); err != nil {
				r.say("That did not work: %v", err)
			}
			return
		}
		if err := r.act("stop", line); err != nil {
			r.say("That did not work: %v", err)
			continue
		}
		r.say("It is being ended.")
		pause(ctx, 2*r.t.Look)
		// What is left is a choice of its own: waiting on for that is not said yet.
		x, err := r.status(ctx)
		if err != nil || x.Code != server.UpdateChoose {
			return
		}
		fmt.Fprint(r.out, x.Text())
	}
}

// line is what the person types. It gives up once nobody has to choose any more,
// because somebody did that on the page.
func (r *runner) line(ctx context.Context) (s string, ok, chosen bool) {
	if r.typed == nil {
		c := make(chan string)
		r.typed = c
		go func() {
			defer close(c)
			for {
				s, err := r.in.ReadString('\n')
				if err == nil || s != "" {
					c <- strings.TrimSpace(s)
				}
				if err != nil {
					return
				}
			}
		}()
	}
	for {
		select {
		case s, ok := <-r.typed:
			return s, ok, false
		case <-ctx.Done():
			return "", false, false
		case <-time.After(r.t.Look):
			if x, err := r.status(ctx); err == nil && x.Code != server.UpdateChoose {
				return "", true, true
			}
		}
	}
}

// ---- The steps ----

func (r *runner) do(ctx context.Context) int {
	if err := r.load(); err != nil {
		r.say("replace.json in the settings cannot be read, so nobody knows how the last time ended: %v", err)
		return exitCannot
	}
	switch r.st.Step {
	case stepServer, stepApp, stepBack:
		code, was := r.repair(), r.st.Offer
		// Another version was put ready since then. The person wants that one.
		if r.o.offer == nil || r.st.Step != stepOver || was == r.o.offer.ID {
			return code
		}
		r.busy.Store(false)
		r.leads, r.stays = false, false
	case stepOver:
		if _, err := os.Stat(r.st.Place + oldExt); r.st.Place != "" && err == nil {
			r.tidy() // it was cut off just before that
		}
	}
	r.st = state{Began: time.Now().UnixMilli(), Step: stepWait, Alone: r.alone()}
	if r.o.offer != nil {
		r.st.Offer = r.o.offer.ID
	}
	if err := r.begin(ctx); err != nil {
		return r.nothing(exitCannot, err)
	}
	if err := r.ready(ctx); err != nil {
		return r.never(ctx, err)
	}
	if err := r.same(); err != nil {
		return r.never(ctx, err)
	}
	if r.busy.Store(true); ctx.Err() != nil {
		return r.never(ctx, errOff{"you stopped it"})
	}
	if r.renews() {
		r.st.Step, r.st.Server = stepServer, partBegun
		if err := r.save(); err != nil {
			r.st.Server = ""
			return r.never(ctx, err)
		}
		r.say("Replacing the server.")
		if err := r.renewed(true); err != nil {
			return r.goBack("the new server does not work: " + err.Error())
		}
		r.st.Server = partNew
	}
	if r.o.app == "" {
		r.letGo() // the app is the same one, so nothing else tells the sessions to go on
		return r.over(exitDone, outcomeNew, "")
	}
	if r.st.Server != "" {
		// The new server knows of the update, but it can be too long ago.
		r.busy.Store(false)
		if err := r.ready(ctx); err != nil {
			return r.halfway(err)
		}
		if r.busy.Store(true); ctx.Err() != nil {
			return r.halfway(errOff{"you stopped it"})
		}
	}
	r.st.Step, r.st.App = stepApp, partBegun
	if err := r.save(); err != nil {
		if r.st.App = ""; r.st.Server == "" {
			return r.never(ctx, err)
		}
		return r.goBack(err.Error())
	}
	r.say("Replacing the app.")
	if err := r.renewApp(); errors.As(err, &errOff{}) { // it was not touched
		if r.st.App = ""; r.st.Server == "" {
			return r.never(ctx, err)
		}
		return r.halfway(err)
	} else if err != nil {
		return r.goBack(err.Error())
	}
	r.st.App = partNew
	return r.over(exitDone, outcomeNew, "")
}

// same makes sure that all is still what the person put ready. It comes once the
// sessions of this computer are stopped, so none of them can change it after this.
func (r *runner) same() error {
	if r.o.offer == nil {
		return nil
	}
	if err := ready.Same(r.o.offer.Files...); err != nil || r.st.Docker == nil {
		return err
	}
	return r.sameDocker()
}

// halfway leaves a new server that works with the app from before it.
func (r *runner) halfway(err error) int {
	r.letGo()
	return r.over(exitOff, outcomeServer, "the server is new and the app is not: "+err.Error())
}

// letGo lets the sessions go on in the app that runs.
func (r *runner) letGo() {
	r.until(r.t.Answer, func() bool { return !errors.Is(r.callOff(), errSilent) })
}

// callOff ends the update of this computer, and never that of another one.
func (r *runner) callOff() error {
	if x, err := r.status(context.Background()); err != nil {
		return err
	} else if !r.st.mine(x) {
		return nil
	}
	return r.act("cancel")
}

// begin looks whether all is there, and lays the new app and a copy of the old one
// beside its place. A disk that is full shows here, when nothing was touched yet.
func (r *runner) begin(ctx context.Context) error {
	if r.o.docker {
		d, err := r.o.inDocker()
		if err != nil {
			return err
		}
		r.st.Docker = d
	}
	if err := r.knows(ctx); err != nil {
		return err
	}
	if r.o.app == "" {
		return r.save()
	}
	if err := r.o.newer(); err != nil {
		return err
	}
	if r.o.docker {
		if err := r.loads(); err != nil {
			return err
		}
	}
	r.st.Place = r.o.app
	if now, err := sumOf(r.o.app); err != nil {
		return fmt.Errorf("the app is not there: %w", err)
	} else if fresh, err := sumOf(r.o.fresh); err == nil && fresh == now {
		if !r.renews() {
			return errors.New("this version of the app is there already")
		}
		r.say("This version of the app is there already, so only the server is replaced.")
		r.tidy()
		r.o.app, r.st.Place = "", ""
		return r.save()
	}
	if err := r.lay(r.o.fresh); err != nil {
		return err
	}
	// The copy has this hash, and only that copy is put there; see swap.
	if r.o.offer != nil && r.st.NewSum != r.o.offer.New.Sum {
		r.tidy()
		return fmt.Errorf("the new app: %w", ready.ErrChanged)
	}
	if err := r.layHelper(); err != nil {
		r.tidy()
		return err
	}
	return r.save()
}

// knows asks the server how it is, and finds this computer there. Without that no
// update can begin.
func (r *runner) knows(ctx context.Context) error {
	x, err := r.status(ctx)
	if err != nil && r.alone() {
		return errors.New("no server can be asked to bring the sessions to rest. Give -server, with the command that reaches workmate-server. " +
			"Without it only an app that is its own server can be replaced, and nothing answers at " + server.AdminSocket(filepath.Join(r.dir, "server")) + ": that app does not run, or it is a version that cannot do this yet")
	} else if err != nil {
		return fmt.Errorf("%w to the command of -server", err)
	}
	r.st.OldServer = x.Server
	return r.whose(x)
}

// errNotLinked comes behind the name of a computer.
var errNotLinked = errors.New("is linked to that server now")

// whose finds out which computer it is about. That is this one, by the name in the
// settings of its app: another one can be on the same server, with sessions and an
// update of its own. Only where no app is replaced a person can name another one.
func (r *runner) whose(x server.UpdateState) error {
	if r.o.name == "" {
		return errors.New("the settings of the app do not say what this computer is called")
	}
	var all []server.UpdateApp
	for _, a := range x.Apps {
		if want := cmp.Or(r.o.computer, r.st.Docker.device(), r.o.name); a.Name == want || a.ID != "" && a.ID == want {
			all = append(all, a)
		}
	}
	if r.o.app != "" && r.o.computer != "" && r.o.computer != r.o.name && !slices.ContainsFunc(all, func(a server.UpdateApp) bool { return a.Name == r.o.name }) {
		return fmt.Errorf("the app is replaced on this computer, which is called %q, and -computer names another one", r.o.name)
	}
	switch len(all) {
	case 0:
		return fmt.Errorf("no app of the computer %q %w", cmp.Or(r.o.computer, r.o.name), errNotLinked)
	case 1:
		r.st.Computer, r.st.ComputerID = all[0].Name, all[0].ID
		return nil
	}
	ids := []string{}
	for _, a := range all {
		ids = append(ids, a.ID)
	}
	return fmt.Errorf("more than one computer is called %q; give the ID of this one with -computer: %s", all[0].Name, strings.Join(ids, ", "))
}

// renewed puts the new server there, or the old one back, and waits until the one that is
// there then answers. To the new one the app has to link too.
func (r *runner) renewed(fresh bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), r.t.Command)
	defer cancel()
	if d := r.st.Docker; d != nil {
		if err := d.puts(ctx, fresh); err != nil {
			return err
		}
		return r.answers(fresh)
	}
	command := r.o.back
	if fresh {
		command = r.o.renew
	}
	if err := r.carriesOut(ctx, command); err != nil {
		return err
	}
	return r.answers(fresh)
}

// carriesOut carries out a command that a person gave for the server.
func (r *runner) carriesOut(ctx context.Context, command []string) error {
	c := exec.CommandContext(ctx, command[0], command[1:]...)
	c.WaitDelay = 5 * time.Second
	if r.person {
		c.Stdout, c.Stderr, c.Stdin = r.out, r.out, os.Stdin
	} else {
		hide(c)
	}
	if err := c.Run(); ctx.Err() != nil {
		return errors.New("the command did not end")
	} else if err != nil {
		return fmt.Errorf("the command failed: %w", err)
	}
	passed("ran a command")
	return nil
}

func (r *runner) answers(links bool) error {
	heard := false
	for began := time.Now(); ; pause(context.Background(), r.t.Look) {
		x, err := r.status(context.Background())
		if err == nil {
			if heard = true; !links || slices.ContainsFunc(x.Apps, r.st.ours) {
				r.st.NewServer = x.Server
				return nil
			}
		}
		if !heard && time.Since(began) > r.t.Answer {
			return errors.New("it does not answer")
		} else if time.Since(began) > r.t.Link {
			return errors.New("the app cannot link to it")
		}
	}
}

// renewApp closes the old app, puts the new one there and sees whether it works.
func (r *runner) renewApp() error {
	if err := r.closeApp(); err != nil {
		return err
	}
	if err := r.keepSettings(); err != nil {
		return fmt.Errorf("the settings could not be kept: %w", err)
	}
	if err := r.swap(r.st.Place+newExt, r.st.NewSum); err != nil {
		return fmt.Errorf("the new app could not be put in place: %w", err)
	}
	gone, _, err := r.start()
	if err != nil {
		return fmt.Errorf("the new app does not start: %w", err)
	}
	return r.works(gone)
}

// closeApp asks the app to close, and ends it if it does not. Never while its
// sessions are at work.
func (r *runner) closeApp() error {
	rests := func() error {
		if x, err := r.status(context.Background()); err == nil && !(r.st.mine(x) && x.Phase == wire.UpdateReady) {
			return errOff{"the sessions are at work again, so the old app was left alone"}
		}
		return nil
	}
	if err := rests(); err != nil {
		return err
	}
	if err := r.act("quit"); err != nil { // an older server does not know it
		if err := rests(); err != nil {
			return err
		}
	}
	if r.until(r.t.Close, r.closed) {
		passed("closed")
		return nil
	}
	if err := rests(); err != nil {
		return err
	}
	err := r.endApp()
	r.leaves = err != nil
	return err
}

func (r *runner) closed() bool {
	list, err := r.runs()
	return err == nil && len(list) == 0
}

// endApp ends it hard. What the system took the order for does go, so then it waits
// longer: giving up would leave the new version in place while going back.
func (r *runner) endApp() error {
	ended := map[int]bool{}
	var refused time.Time // since then each look went wrong
	for began := time.Now(); ; time.Sleep(min(r.t.Look, 200*time.Millisecond)) {
		list, why := r.runs()
		if why == nil && len(list) == 0 {
			return nil
		}
		for _, pid := range list {
			if err := r.end(pid); err == nil {
				ended[pid] = true
			} else if !ended[pid] { // one that is on its way out refuses it too
				why = err
			}
		}
		if why == nil {
			refused = time.Time{}
		} else if refused.IsZero() {
			refused = time.Now()
		} else if time.Since(refused) > r.t.End {
			return fmt.Errorf("the app does not end: %w", why)
		}
		if time.Since(began) > r.t.Gone {
			return errors.New("the app does not end")
		}
	}
}

func (r *runner) until(d time.Duration, ok func() bool) bool {
	for began := time.Now(); !ok(); time.Sleep(min(r.t.Look, 200*time.Millisecond)) {
		if time.Since(began) > d {
			return false
		}
	}
	return true
}

// start starts the app that is in place, so that it lives on without this program. It
// tries again for a while, because Windows starts no file that something else has open to
// write or for itself. Before each try it looks whether one runs, which a person can have
// started meanwhile: there are never two. Then began is false.
func (r *runner) start() (gone chan struct{}, began bool, err error) {
	var c *exec.Cmd
	if err := patient(r.t.InUse, func() error {
		list, err := r.runs()
		if c = nil; err != nil || len(list) > 0 {
			return err
		}
		c, err = startApart(func() *exec.Cmd {
			c := exec.Command(r.st.Place)
			c.Dir = filepath.Dir(r.st.Place)
			if c.Env = os.Environ(); r.o.moved {
				c.Env = append(c.Env, "WORKMATE_DIR="+r.dir)
			}
			return c
		})
		return err
	}); err != nil {
		return nil, false, err
	}
	if c != nil {
		gone, began = make(chan struct{}), true
		go func() { c.Wait(); close(gone) }()
	}
	passed("started")
	return gone, began, nil
}

// linkedAnew reports whether another start of the app than before is linked. The
// server ends the update at that moment, and that of another computer can begin.
func (r *runner) linkedAnew(x server.UpdateState) bool {
	over := x.Phase == wire.UpdateDone || x.Phase == wire.UpdateOff || !r.st.mine(x)
	return over && slices.ContainsFunc(x.Apps, func(a server.UpdateApp) bool {
		return r.st.ours(a) && a.Run != "" && !slices.Contains(r.st.Runs, a.Run)
	})
}

// works waits until the app that was started is linked, and stays so for a moment.
// If the app is its own server, that is gone until then: silence there is no failure
// yet.
func (r *runner) works(gone <-chan struct{}) error {
	began, limit, heard := time.Now(), r.t.Link, false
	if r.alone() {
		limit = r.t.Silent
	}
	var since time.Time // it is linked
	for {
		select {
		case <-gone:
			return fmt.Errorf("the new app ended by itself after %s", time.Since(began).Round(time.Second/10))
		case <-time.After(min(r.t.Look, r.t.Settle)):
		}
		x, err := r.status(context.Background())
		if err == nil && !heard {
			if heard = true; r.alone() {
				limit = time.Since(began) + r.t.Link
			}
		}
		if err == nil && r.linkedAnew(x) {
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) >= r.t.Settle {
				if r.st.Step != stepBack {
					r.st.learn(x)
				}
				return nil
			}
			continue
		}
		since = time.Time{}
		if time.Since(began) > limit {
			if !heard {
				return errors.New("nothing answers since the new app was started")
			}
			return errors.New("the new app does not link")
		}
	}
}

// ---- Going back ----

// repair goes on after this program was cut off.
func (r *runner) repair() int {
	r.busy.Store(true)
	r.say("The last time was cut off. First that is repaired.")
	if r.st.Server != "" && len(r.o.back) == 0 && r.st.Docker == nil {
		r.say("The server was being replaced too. Start this again with the same words as then.")
		return exitCannot
	}
	if r.st.Alone != r.alone() {
		r.say("Give -server, or leave it out, as it was then.")
		return exitCannot
	}
	if r.o.docker && r.st.Docker == nil { // it was begun with own commands, and only the app was touched
		d, err := r.o.inDocker()
		if err != nil {
			r.say("The server cannot be asked: %v.", err)
			return exitCannot
		}
		r.st.Docker = d
	}
	if r.st.App != "" && !r.isNew() {
		// It can have been asked to close just before the cut, and still be at that.
		r.until(r.t.Close, r.closed)
	}
	if r.st.Step == stepBack {
		return r.goBack(r.st.Why)
	}
	if r.st.App != "" && r.isNew() && !r.closed() && r.works(nil) == nil {
		r.st.App = partNew // somebody started it, and all is well
		return r.over(exitDone, outcomeNew, "")
	}
	if r.st.Server == partNew && !r.isNew() {
		r.stays = true // that one works, and can be in use with the old app for days
	}
	return r.goBack("the program was cut off before the new version was known to work")
}

// goBack puts all back that was touched. It can be done again at each point where it
// was cut off.
func (r *runner) goBack(why string) int {
	r.busy.Store(true)
	r.say("Going back: %s.", why)
	r.st.Step, r.st.Why = stepBack, why
	if err := r.save(); err != nil {
		r.say("That could not be written down: %v", err) // it matters more to go back
	}
	left := []string{}
	if r.st.App != "" {
		if err := r.oldApp(); err != nil {
			left = append(left, "the old app is not back: "+err.Error())
		} else if err := r.untilGone(); err != nil {
			left = append(left, err.Error())
		}
	}
	if r.st.Server != "" && !r.stays {
		r.say("Putting the old server back.")
		if err := r.renewed(false); err != nil {
			left = append(left, "the old server is not back: "+err.Error())
		}
	}
	if x, err := r.status(context.Background()); err == nil {
		if r.st.App != "" {
			r.st.know(x) // the app that did not work can still be on its list
		}
		if x.Phase == wire.UpdateReady {
			r.wentBack(left) // the pages only show it once the old app links, because that ends the update
		}
	}
	var gone chan struct{}
	began := false
	if r.st.App != "" {
		var err error
		if gone, began, err = r.start(); err != nil {
			left = append(left, "the app does not start: "+err.Error())
		}
	}
	r.wentBack(left)
	if !began {
		r.letGo() // what is there still runs, so the sessions go on in there
	} else if r.works(gone) != nil {
		r.say("The old app was started, but is not linked yet.")
	}
	r.wentBack(left) // an app that is its own server only hears it now
	if len(left) > 0 {
		r.st.Left, r.st.Ended, r.st.Code = strings.Join(left, "; "), time.Now().UnixMilli(), exitBack
		r.save() // still going back, so the next start tries again
		r.say("Not all is back: %s. Start this again to try once more.", r.st.Left)
		return exitBack
	}
	r.st.Left = ""
	if r.st.Server != "" && !r.stays {
		r.st.Server = partOld
	}
	if r.st.App != "" {
		r.st.App = partOld
	}
	return r.over(exitBack, outcomeBack, why)
}

// untilGone waits for the old app if it was still on its way out when the update went
// back, or nobody would start it again. If it does not go in all that time, it only
// counts as one that goes on if it is linked.
func (r *runner) untilGone() error {
	if !r.leaves || r.closed() {
		return nil
	}
	r.say("The old app is still closing. Once it is gone, it is started again.")
	if r.until(r.t.Gone, r.closed) {
		return nil
	}
	if x, err := r.status(context.Background()); err == nil && slices.ContainsFunc(x.Apps, r.st.ours) {
		return nil
	}
	return errors.New("the old app was asked to close, and it neither ends nor goes on")
}

// wentBack lets the pages say so, or what is not back. An older server does not know
// that, and says that Workmate was replaced.
func (r *runner) wentBack(left []string) {
	if x, err := r.status(context.Background()); err != nil || !r.st.mine(x) {
		return
	}
	if len(left) > 0 {
		r.act("unfinished", clip(r.st.Why, 300), clip(strings.Join(left, "; "), 300))
	} else {
		r.act("back", clip(r.st.Why, 300))
	}
}

// never ends it before anything was replaced.
func (r *runner) never(ctx context.Context, err error) int {
	if r.leads {
		r.callOff()
	}
	code := exitCannot
	if off := (errOff{}); errors.As(err, &off) || ctx.Err() != nil {
		code = exitOff
	}
	return r.nothing(code, err)
}

func (r *runner) nothing(code int, err error) int {
	return r.over(code, outcomeNothing, err.Error())
}

// dropOffer takes away what was put ready, once it is in place. One that a person put ready
// meanwhile stays: that is another version.
func (r *runner) dropOffer() {
	if err := ready.Drop(r.dir, func(x ready.Offer) bool {
		if r.st.Offer != "" {
			return x.ID == r.st.Offer
		}
		return r.o.app != "" && x.At < r.st.Began
	}); err != nil {
		r.say("What was put ready could not be taken away: %v", err)
	}
}

func (r *runner) over(code int, outcome, why string) int {
	r.st.Step, r.st.Outcome, r.st.Why, r.st.Ended, r.st.Code = stepOver, outcome, why, time.Now().UnixMilli(), code
	if outcome == outcomeNew {
		r.putHelper()
	}
	if err := r.save(); err != nil {
		r.say("How it went could not be written down: %v", err)
	} else {
		if outcome == outcomeNew {
			r.dropOffer() // not sooner: cut off before it was written down, -go needs it once more
		}
		r.tidy() // only now nothing needs it any more
		if outcome == outcomeNew && r.st.Docker != nil {
			r.st.Docker.tidy()
		}
	}
	switch outcome {
	case outcomeNew:
		r.say("Done. The new version is there, and the sessions go on.")
	case outcomeBack:
		r.say("The old version is back: %s.", why)
	case outcomeServer:
		r.say("Stopped halfway: %s.", why)
	default:
		r.say("Nothing was replaced: %s.", why)
	}
	return code
}
