package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// sandboxes is what the app knows of the sandboxes on this computer.
type sandboxes struct {
	mu      sync.Mutex
	all     map[string]*box.Box // by session
	hosts   map[string]*answer  // by session and host
	signing map[string]*signing // by account
	making  *making             // of the image, while that goes on
	waits   map[string]bool     // accounts of which the sign-in waits for the image
	problem error
	ready   bool
	give    sync.Mutex // one at a time takes commits out
}

// making is one time that the image is looked for, and made if it is not there.
type making struct {
	begins chan struct{} // closed once it really has to be made
	done   chan struct{}
	err    error
}

// answer is what a person said about a host. Whoever asks for the same one
// meanwhile, waits for the same answer.
type answer struct {
	done chan struct{}
	ok   bool
	why  string // of a no, if no person gave it
	at   time.Time
}

// refusedFor is how long a refused host is not asked for again.
const refusedFor = 2 * time.Minute

func (a *App) boxOf(session string) *box.Box {
	a.boxes.mu.Lock()
	defer a.boxes.mu.Unlock()
	if b := a.boxes.all[session]; b != nil && !b.Over() {
		return b
	}
	delete(a.boxes.all, session)
	return nil
}

// readyAhead makes the image before it is needed, where every session needs it.
// Elsewhere the sandbox is an option, and Workmate looks for Docker only when
// somebody uses it.
func (a *App) readyAhead() {
	if a.mode() == wire.ModeSandbox && slices.ContainsFunc(a.Config().Folders, func(f wire.Folder) bool { return f.Sandbox }) {
		go a.haveImage(context.Background())
	}
}

// image gives the making of the image of the sandbox, or nothing if the image is
// there. Whoever comes while that goes on, gets the same. It also goes on when
// nobody waits any more, so that it is there the next time.
func (a *App) image() *making {
	s := &a.boxes
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready {
		return nil
	}
	if s.making == nil {
		s.making = &making{begins: make(chan struct{}), done: make(chan struct{})}
		go a.makeImage(s.making)
	}
	return s.making
}

// haveImage makes sure that the image of the sandbox is there.
func (a *App) haveImage(ctx context.Context) error {
	m := a.image()
	if m == nil {
		return nil
	}
	select {
	case <-m.done:
		return m.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startBox starts the sandbox of an ordinary session.
func (a *App) startBox(ctx context.Context, session, account string, g *box.Gate, image func(context.Context) error) (*box.Box, error) {
	return a.withImage(ctx, image, func() (*box.Box, error) { return a.opt.Sandbox.Start(ctx, session, account, g) })
}

// withImage starts a sandbox, once image says that its image is there. Somebody can
// have taken that away since, and then it is made again.
func (a *App) withImage(ctx context.Context, image func(context.Context) error, start func() (*box.Box, error)) (*box.Box, error) {
	for again := false; ; again = true {
		if err := image(ctx); err != nil {
			return nil, err
		}
		b, err := start()
		if !errors.Is(err, box.ErrGone) {
			return b, err
		}
		a.boxes.mu.Lock()
		a.boxes.ready = false
		a.boxes.mu.Unlock()
		a.keep(func(c *Config) { c.Made = "" })
		if again {
			return nil, err
		}
	}
}

func (a *App) makeImage(m *making) {
	ctx, s := context.Background(), &a.boxes
	m.err = a.opt.Sandbox.Prepare(ctx, func() { close(m.begins) })
	if image := a.opt.Sandbox.Latest(); m.err == nil && a.Config().Made != image {
		if err := a.keep(func(c *Config) { c.Made = image }); err != nil {
			log.Printf("the window may say that the sandbox still has to be made: %v", err)
		}
	}
	s.mu.Lock()
	s.making, s.ready, s.problem = nil, m.err == nil, m.err
	s.mu.Unlock()
	close(m.done)
	if m.err == nil {
		a.opt.Sandbox.Clean(ctx) // what stays now is tried again after the next start
	}
}

// imageFor does that for a session. Its conversation shows it, if the image has
// to be made, which takes some minutes. A stop ends the waiting, and not the
// making. An update of Workmate does not wait for it.
func (a *App) imageFor(ctx context.Context, session string) error {
	m := a.image()
	if m == nil {
		return nil
	}
	a.update.leave(session)
	defer a.update.enter(ctx, session)
	step, begins, look := "", m.begins, time.NewTicker(time.Second)
	defer look.Stop()
	begin := func() {
		step, begins = store.NewID(), nil
		a.record(session, wire.Event{Kind: wire.Tool, ID: step, Tool: wire.Self, Text: "make the sandbox", At: time.Now().UnixMilli(),
			Detail: "This takes some minutes, only the first time and after some updates of Workmate. The session goes on by itself after that. Stop takes the message back."})
	}
	end := func(ok bool, text string) {
		if step != "" {
			a.record(session, wire.Event{Kind: wire.Result, ID: step, OK: ok, Text: text, At: time.Now().UnixMilli()})
			step = ""
		}
	}
	for {
		select {
		case <-begins:
			begin()
		case <-m.done:
			select {
			case <-begins: // it was over before anybody looked
				begin()
			default:
			}
			if m.err != nil {
				end(false, m.err.Error())
			} else {
				end(true, "The sandbox is ready.")
			}
			return m.err
		case <-ctx.Done():
			end(false, "Stopped before the sandbox was ready.")
			return ctx.Err()
		case <-look.C:
			if a.update.held() { // the same message comes again if this app is replaced
				end(true, "Workmate is being updated. This goes on after that.")
				err := a.update.enter(ctx, session)
				a.update.leave(session)
				if err != nil {
					return err // it was stopped meanwhile, so nothing begins again
				}
				begins = m.begins
			}
		}
	}
}

// provider lists the hosts that the agent itself needs, to work and to sign in.
func provider(kind string) []string {
	switch kind {
	case wire.Claude:
		return []string{"api.anthropic.com", "platform.claude.com", "console.anthropic.com", "claude.ai"}
	case wire.OpenAI:
		return []string{"chatgpt.com", "api.openai.com", "auth.openai.com"}
	}
	return nil
}

func (a *App) gate(session string, x agent.Account) *box.Gate {
	g := &box.Gate{Hosts: provider(x.Kind), OwnKey: x.Key}
	if x.URL != "" {
		if u, err := url.Parse(x.URL); err == nil {
			g.Own = &url.URL{Scheme: u.Scheme, Host: u.Host}
		}
	}
	g.Route = func(agent bool) (*box.Route, error) { return a.routeFor(session, agent) }
	if session != "" {
		g.Allow = func(ctx context.Context, host string) (bool, string) { return a.mayReach(session, host) }
		g.GitHub = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.gitHub(session, w, r) })
	}
	return g
}

// mayReach decides about a command that wants to reach a host on the internet. If
// nobody answered, why says that.
func (a *App) mayReach(session, host string) (ok bool, why string) {
	reach := []string{kinds.Reach + host}
	level := a.decide(session, agent.Action{What: wire.Net, Host: host})
	if w := a.works.get(session); level == wire.Asks && (a.granted(w, reach) || slices.Contains(w.Hosts, host)) {
		return true, ""
	}
	switch level {
	case wire.Yes:
		return true, ""
	case wire.No:
		return false, ""
	}
	s, key := &a.boxes, session+" "+host
	s.mu.Lock()
	x := s.hosts[key]
	if x != nil && !x.ok && !x.at.IsZero() && time.Since(x.at) > refusedFor {
		x = nil
	}
	if x != nil {
		s.mu.Unlock()
		<-x.done
		return x.ok, x.why
	}
	x = &answer{done: make(chan struct{})}
	s.hosts[key] = x
	s.mu.Unlock()
	got := a.opt.Agent.AskWithin(session, wire.Event{Tool: "the internet", Text: host, At: time.Now().UnixMilli(),
		Kinds: reach, Why: a.whyWaits(a.works.get(session), false),
		Detail: "A command in the sandbox wants to reach:\n\n" + host + "\n\nWhat it can read in the sandbox, it can also send there. If you approve, this session may reach it from now on, also after Workmate starts again."})
	if ok = got.OK; got.Nobody {
		why = wire.NobodyText
	}
	s.mu.Lock()
	x.ok, x.why, x.at = ok, why, time.Now()
	if ok && a.granted(a.works.get(session), reach) {
		delete(s.hosts, key) // what is kept elsewhere can be taken back
	} else if ok {
		a.works.change(session, func(w *work) {
			if !slices.Contains(w.Hosts, host) {
				w.Hosts = append(slices.Clone(w.Hosts), host)
			}
		})
	}
	s.mu.Unlock()
	close(x.done)
	return ok, why
}

// openBox starts the sandbox of a session, with its own copy of the
// repository in it. It returns the folder of that copy.
func (a *App) openBox(ctx context.Context, c wire.Command, job agent.Job) (*box.Box, string, error) {
	x := job.Account
	name := plainName(c.Folder)
	if known := a.works.get(c.Session).Box; known != "" {
		name = filepath.Base(known)
	}
	b, err := a.startBox(ctx, c.Session, x.ID, a.gate(c.Session, x), func(ctx context.Context) error {
		err := a.imageFor(ctx, c.Session)
		if err == nil {
			a.needVPN(c.Folder)
		}
		return err
	})
	if err != nil {
		return nil, "", err
	}
	dir := box.Work + "/" + name
	branch := "workmate/" + c.Session[:min(len(c.Session), 8)]
	from := ""
	if a.withRepos(ctx, c) {
		if err := a.fillRepos(ctx, b, c, name, branch); err != nil {
			b.Close()
			return nil, "", err
		}
	} else if a.isLoose(ctx, c) {
		if !b.Has(ctx, name) {
			if err := a.fillLoose(ctx, b, c.Session, name, branch); err != nil {
				b.Close()
				return nil, "", errors.New("this session could not get its own copy of the folder. " + err.Error())
			}
		}
		branch = "" // there is nothing to show of it
	} else if !b.Has(ctx, name) {
		if !git.HasBranch(ctx, c.Folder, branch) {
			from = git.At(ctx, c.Folder)
		}
		base, err := a.fill(ctx, b, c.Folder, x.ID, a.works.get(c.Session).Real, name, branch)
		if err != nil {
			b.Close()
			return nil, "", errors.New("this session could not get its own copy of the folder. " + err.Error())
		}
		a.works.change(c.Session, func(w *work) { w.Base = base })
	}
	a.boxes.mu.Lock()
	a.boxes.all[c.Session] = b
	a.boxes.mu.Unlock()
	if err := job.Files(ctx, b); err != nil { // no turn runs in a new sandbox, and so the first one begins at once
		b.Close()
		return nil, "", err
	}
	a.works.change(c.Session, func(w *work) { w.Box = dir })
	a.onBranch(c.Session, branch, c.Branch, dir, c.Dir, from)
	return b, dir, nil
}

// boxable says why a repository cannot go in a sandbox, if it cannot: all of it goes there, and a
// part of it is closed to the model. The function holds tells whether git has a folder in it.
func (a *App) boxable(list []wire.Folder, folder, account, model string, holds func(path string) (bool, error)) error {
	for _, h := range a.hidden(list, folder, account, model) {
		if in, err := holds(h); err != nil {
			return err
		} else if in {
			return errors.New("this account may not work in " + h + ", and that is part of the same repository")
		}
	}
	return nil
}

// fill puts the repository in a sandbox, and returns the commit it is at.
func (a *App) fill(ctx context.Context, b *box.Box, folder, account, model, name, branch string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	ready, err := git.Ready(ctx, folder)
	if err != nil {
		return "", err
	} else if !ready {
		return "", errors.New("the sandbox gets what is committed in git, so this folder needs git and a first commit")
	}
	from := "HEAD"
	if git.HasBranch(ctx, folder, branch) { // the sandbox was lost, its commits were not
		from = "refs/heads/" + branch
	}
	if err := a.boxable(a.rules(work{Account: account, Real: model}), folder, account, model, func(path string) (bool, error) { return git.Holds(ctx, folder, from, path) }); err != nil {
		return "", err
	}
	commit, err := git.Commit(ctx, folder, from)
	if err != nil {
		return "", err
	}
	who, email, origin := git.About(ctx, folder)
	return commit, b.TakeIn(ctx, name, commit, branch, who, email, origin, func(w io.Writer) error { return git.Bundle(ctx, folder, from, w) })
}

// comesBack reports whether what a session made in its sandbox may come to its folder.
func (a *App) comesBack(w work) bool {
	list := a.rules(w)
	f := rights.Around(list, w.Folder)
	return f != nil && may(list, w) == nil && rights.Least(rights.Of(f, w.Account).Write, wire.Yes) != wire.No
}

// bring takes the new commits of a session out of its sandbox, to its own
// branch in the linked folder. Nothing else ever comes out.
func (a *App) bring(ctx context.Context, session string) error {
	b, w := a.boxOf(session), a.works.get(session)
	if b == nil || w.Box == "" {
		return nil
	}
	if !a.comesBack(w) {
		return nil
	}
	a.boxes.give.Lock()
	defer a.boxes.give.Unlock()
	w = a.works.get(session)
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	_, branch := ownBranch(session)
	if len(w.Copies) > 0 {
		return a.bringRepos(ctx, b, session, branch, w)
	}
	if w.Put != "" {
		_, err := a.bringLoose(ctx, b, session)
		return err
	}
	now, err := a.bringOne(ctx, b, w.Folder, filepath.Base(w.Box), w.Base, branch)
	if err != nil || now == "" {
		return err
	}
	repos, _ := git.GitHub(ctx, w.Folder)
	a.works.change(session, func(w *work) { w.Base, w.Repos, w.Branches = now, repos, []string{branch} })
	return nil
}

// bringOne does that for one repository, and returns the last commit, or
// nothing if there is no news.
func (a *App) bringOne(ctx context.Context, b *box.Box, repo, name, base, branch string) (string, error) {
	file, err := os.CreateTemp(a.opt.Dir, "commits-*.bundle")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	some, err := b.GiveBack(ctx, name, base, file)
	if err = errors.Join(err, file.Close()); err != nil || !some {
		return "", err
	}
	if err := git.Take(ctx, repo, file.Name(), branch); err != nil {
		return "", err
	}
	return git.Commit(ctx, repo, "refs/heads/"+branch)
}

// bringAndTell does the same after a turn, and shows it if that fails. The sandbox can
// also be gone by then, because its agent had to go at once. What was made in it is still
// there, but nobody would hear why the branch does not have it.
func (a *App) bringAndTell(ctx context.Context, session string) {
	a.works.mu.Lock()
	waits := a.works.bring[session]
	a.works.mu.Unlock()
	was := a.boxOf(session) != nil
	err := a.bring(ctx, session)
	closed, text := a.boxOf(session) == nil, ""
	switch {
	case ctx.Err() != nil:
		return
	case err != nil && !closed:
		text = err.Error() + "\n\nThe work is still in the sandbox. Workmate tries again after the next turn."
	case waits && closed && (err != nil || !was):
		text = "The sandbox closed before Workmate could look for new commits in it. If this session made any, they are still there, and not on its branch yet. Workmate looks again after the next turn."
	default:
		return
	}
	id, now := store.NewID(), time.Now().UnixMilli()
	a.record(session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: "take the commits out of the sandbox", At: now})
	a.record(session, wire.Event{Kind: wire.Result, ID: id, Text: text, At: now})
}

// mayPush says whether a session may send its work out, as the folder says now.
func (a *App) mayPush(w work) string {
	if w.guest() { // the folder that a command pushes from has the say, and where it runs
		return wire.Yes
	}
	list := a.rules(w)
	if may(list, w) != nil || rights.Local(list, w.Folder) {
		return wire.No
	}
	r := rights.Of(rights.Around(list, w.Folder), w.Account)
	return rights.Least(r.Push, rights.Least(r.Write, wire.Yes))
}

// whyPushes says why sending work out from a folder asks. That can be a clone,
// which follows the folder that it is linked to.
func (a *App) whyPushes(w work, from string) string {
	list := a.rules(w)
	if a.mayPush(w) == wire.Yes {
		asks := slices.DeleteFunc(copyRules(list, from), func(f *wire.Folder) bool { return pushSays(f, w.Account) == wire.Yes })
		if len(asks) > 0 { // it names those where somebody set that, or else says how this computer is set
			return a.whyInto(w, slices.DeleteFunc(asks, func(f *wire.Folder) bool { return rights.MergeAsks(list, f, w.Account) == nil })...)
		}
	}
	if f := rights.Around(list, w.Folder); f != nil && rights.Of(f, w.Account).Push == wire.Yes {
		return a.whyAsks(w, wire.Write) // pushing never gets more than that
	}
	return a.whyAsks(w, wire.Push)
}

// pushAsks reports whether sending work out from a folder asks first, with the tool for that, a
// command or at GitHub. Auto mode goes by the folder of the session, and has no say where pushing
// asks for a clone: in the folder that it is linked to, or in its own rules.
func (a *App) pushAsks(w work, from, level string) bool {
	if level != wire.Asks || !a.auto(w) {
		return level == wire.Asks
	}
	return rights.CopyAsks(a.rules(w), filepath.Dir(from), from, w.Account)
}

// push sends the branch of a session to where its repository came from. The
// app does that itself, so the sign-in never reaches the agent.
func (a *App) push(session string, w work, input json.RawMessage) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), copyTime)
	defer cancel()
	p, err := a.pushFrom(ctx, session, w, input)
	if err != nil {
		return err.Error(), false
	}
	at := []string{w.Folder, p.folder} // these have a say about it; another copy of the session has not
	if len(w.Copies) > 0 {
		at = append(at, filepath.Dir(p.folder))
	}
	if err := a.settleOpened(ctx, at...); err != nil {
		return err.Error(), false
	}
	if p.level() == wire.No {
		return "Pushing is " + wire.NotAllowed + "." + a.wasOnly(at...), false
	}
	if err := a.bring(ctx, session); err != nil {
		return err.Error(), false
	}
	if p.branch == "" || !git.HasBranch(ctx, p.folder, p.branch) {
		return "There are no commits of this session to push.", false
	}
	commit, err := git.Commit(ctx, p.folder, "refs/heads/"+p.branch)
	if err != nil {
		return err.Error(), false
	}
	if commit == p.start {
		return "There are no commits of this session to push.", false
	}
	_, _, origin := git.About(ctx, p.folder)
	if origin == "" {
		return "This repository has no origin to push to.", false
	}
	if err := a.leadsOnly(ctx, p.folder, at...); err != nil { // nobody is asked for what cannot be
		return err.Error(), false
	}
	if a.pushAsks(a.works.get(session), p.folder, p.level()) {
		if _, no := a.asksOr(session, w.use, wire.Event{Tool: "Push", Text: p.branch, At: time.Now().UnixMilli(), Why: a.whyPushes(w, p.folder),
			Detail: "branch: " + p.branch + "\ncommit: " + commit + "\nto: " + origin}, "The user did not approve this push."); no != "" {
			return no, false
		}
	}
	if err := a.settleOpened(ctx, at...); err != nil { // a person can take a while
		return err.Error(), false
	}
	if now, err := git.Commit(ctx, p.folder, "refs/heads/"+p.branch); err != nil || now != commit || p.level() == wire.No {
		return "This changed in the meantime. Try again.", false
	}
	out, err := a.pushTo(ctx, p.folder, p.branch, at...)
	if err != nil {
		return err.Error(), false
	}
	return "Pushed " + p.branch + ".\n" + out, true
}

// errLater says that something of a deleted session stays that has to go, and
// that another try can help, such as when Docker runs again.
var errLater = errors.New("Workmate tries again at its next start")

// emptyBox removes the files of a session from the sandbox, unless they hold
// work that is nowhere else.
func (a *App) emptyBox(ctx context.Context, session string, w work) (err error) {
	b, err := a.startBox(ctx, session, w.Account, a.gate("", agent.Account{}), a.haveImage)
	if err != nil {
		return fmt.Errorf("%w; %w", err, errLater)
	}
	defer b.Close()
	// What people added is not work of the session. It goes also if that stays,
	// and what else is in that folder stays with it.
	if bad := b.Drop(ctx, strings.TrimSuffix(boxShared, "/"), w.Added); bad != nil {
		log.Printf("files that were added to a deleted session stay for now: %v", bad)
		defer func() {
			if err != nil { // else they went with the whole sandbox
				err = fmt.Errorf("%w; %w", err, errLater)
			}
		}()
	}
	clean := true
	if w.Put != "" {
		var now string
		var list []git.Changed
		if now, err = a.bringLoose(ctx, b, session); err == nil {
			list, err = git.Changes(ctx, a.looseAt(session), w.Put, now)
		}
		clean = len(list) == 0
	} else if len(w.Copies) == 0 {
		clean, err = b.Clean(ctx, filepath.Base(w.Box), w.Base)
	} else {
		names := []string{}
		for _, x := range w.Copies {
			names = append(names, path.Base(x.Dir))
			if clean && err == nil {
				clean, err = b.Clean(ctx, strings.TrimPrefix(x.Dir, box.Work+"/"), x.Base)
			}
		}
		if clean && err == nil { // files beside the copies are in no commit
			clean, err = b.Only(ctx, filepath.Base(w.Box), names)
		}
	}
	if err == nil && !clean {
		err = git.ErrWork
	}
	if err != nil {
		return err
	}
	b.Close()
	for !b.Over() && ctx.Err() == nil {
		pause(ctx, 50*time.Millisecond)
	}
	if err := a.opt.Sandbox.Forget(ctx, session); err != nil {
		return fmt.Errorf("%w; %w", err, errLater)
	}
	return nil
}

// ---- Signing in ----

// signing is a sign-in inside the sandbox that is not finished. The agent
// does it itself, and keeps the result where its commands cannot read it.
// Workmate passes on the address of the page and the code, and no more.
type signing struct {
	URL     string `json:"url"`
	Code    string `json:"code,omitempty"` // to type on that page
	Paste   bool   `json:"paste"`          // the page gives a code to type here
	Problem string `json:"problem,omitempty"`
	stdin   io.WriteCloser
	stop    context.CancelFunc
}

var (
	anURL  = regexp.MustCompile(`https://[^\s\x1b]+`)
	aCode  = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)
	signAt = []string{"claude.ai", "claude.com", "platform.claude.com", "auth.openai.com"}
)

// SignInSandbox starts to sign an account in for the sandbox, and returns the
// page to open.
func (a *App) SignInSandbox(id string) (string, error) {
	cfg := a.Config()
	i := slices.IndexFunc(cfg.Accounts, func(x agent.Account) bool { return x.ID == id && x.Kind != wire.Own })
	if i < 0 {
		return "", errors.New("this account needs no sign-in for the sandbox")
	}
	x, s := cfg.Accounts[i], &a.boxes
	waits := func(on bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.waits == nil {
			s.waits = map[string]bool{}
		}
		if s.waits[id] = on; !on {
			delete(s.waits, id)
		}
	}
	waits(true)
	err := a.haveImage(context.Background())
	waits(false)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	b, err := a.startBox(ctx, "", id, a.gate("", x), a.haveImage)
	if err != nil {
		cancel()
		return "", err
	}
	args := []string{"claude", "auth", "login"}
	if x.Kind == wire.OpenAI {
		args = []string{"codex", "login", "--device-auth"}
	}
	job := agent.Job{Account: x, Folder: box.Login, Boxed: true, Box: b}
	c, err := job.Command(ctx, args...)
	if err != nil {
		b.Close()
		cancel()
		return "", err
	}
	in, err := c.StdinPipe()
	if err != nil {
		b.Close()
		cancel()
		return "", err
	}
	r, w := io.Pipe()
	c.Stdout, c.Stderr = w, w
	if err := c.Start(); err != nil {
		b.Close()
		cancel()
		return "", err
	}
	now := &signing{stdin: in, stop: cancel, Paste: x.Kind == wire.Claude}
	s.mu.Lock()
	if old := s.signing[id]; old != nil {
		old.stop()
	}
	s.signing[id] = now
	s.mu.Unlock()
	go func() { c.Wait(); w.Close() }()
	page := make(chan string, 1)
	go func() {
		defer cancel()
		defer b.Close()
		said := ""
		read := bufio.NewReader(r)
		for {
			line, err := read.ReadString('\n')
			said += line
			s.mu.Lock()
			if u, err := url.Parse(anURL.FindString(line)); now.URL == "" && err == nil && slices.Contains(signAt, u.Host) {
				now.URL = u.String()
				page <- now.URL
			}
			if now.Code == "" && now.URL != "" && !now.Paste {
				now.Code = aCode.FindString(line)
			}
			s.mu.Unlock()
			if err != nil {
				break
			}
		}
		// Only the agent itself knows whether it worked.
		check := []string{"claude", "auth", "status"}
		if x.Kind == wire.OpenAI {
			check = []string{"codex", "login", "status"}
		}
		done := false
		if c, err := job.Command(ctx, check...); err == nil {
			done = c.Run() == nil
		}
		close(page)
		if done {
			a.keep(func(cfg *Config) {
				cfg.Accounts = slices.Clone(cfg.Accounts)
				for i := range cfg.Accounts {
					if cfg.Accounts[i].ID == id {
						cfg.Accounts[i].Sandbox = true
					}
				}
			})
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.signing[id] != now {
			return
		}
		if done {
			delete(s.signing, id)
			return
		}
		lines := strings.Split(strings.TrimSpace(said), "\n")
		now.stdin, now.URL, now.Code = nil, "", ""
		now.Problem = "The sign-in did not finish. " + strings.TrimSpace(lines[len(lines)-1])
	}()
	select {
	case u := <-page:
		if u == "" {
			s.mu.Lock()
			defer s.mu.Unlock()
			return "", errors.New(now.Problem)
		}
		return u, nil
	case <-time.After(time.Minute):
		cancel()
		return "", errors.New("the agent gave no page to sign in")
	}
}

// PasteCode gives the agent the code that the page showed.
func (a *App) PasteCode(id, code string) error {
	a.boxes.mu.Lock()
	defer a.boxes.mu.Unlock()
	s := a.boxes.signing[id]
	if s == nil || s.stdin == nil {
		return errors.New("this sign-in is over; start it again")
	}
	if code = strings.TrimSpace(code); code == "" || strings.ContainsAny(code, "\r\n") {
		return errors.New("paste the code from the page")
	}
	_, err := io.WriteString(s.stdin, code+"\n")
	return err
}

// sandboxState tells the window how the sandbox is doing.
func (a *App) sandboxState() map[string]any {
	s := &a.boxes
	s.mu.Lock()
	defer s.mu.Unlock()
	sign := map[string]signing{}
	for id, x := range s.signing {
		sign[id] = signing{URL: x.URL, Code: x.Code, Paste: x.Paste, Problem: x.Problem}
	}
	done, cfg, problem := map[string]bool{}, a.Config(), ""
	for _, x := range cfg.Accounts {
		done[x.ID] = x.Sandbox || x.Kind == wire.Own
	}
	if s.problem != nil {
		problem = s.problem.Error()
	}
	// made is what the app remembers, and ready what Docker said since it started.
	waits := []string{} // only while it is made, which can take minutes
	if s.making != nil {
		waits = slices.Sorted(maps.Keys(s.waits))
	}
	return map[string]any{"waits": waits, "ready": s.ready, "made": s.ready || cfg.Made == a.opt.Sandbox.Latest(), "busy": s.making != nil, "problem": problem,
		"noDocker": errors.Is(s.problem, box.ErrNone), "signing": sign, "signedIn": done}
}
