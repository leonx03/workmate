package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// The closed sandbox of a private thread: see "The sandbox of a private thread" in the plan.
// Who asks for one is in privateorders.go.
//
// A private thread is no session of this app. It is not in works, boxes or the agents of
// Options.Agent, and it has no folder, rules or notes. What it says waits in memory alone, in
// privateEnds.unsent. So what goes over those, such as taking commits out, the list of sandboxes and
// cleaning up, does not meet it. How it ends is in privateends.go.

// PrivateStart is what a private thread works with.
type PrivateStart struct {
	ID      store.PrivateID
	Account string
	Model   string // its full name, which a person switched on

	Files []box.Chosen // for a new one
	Again bool         // it was here before, and goes on with what is in its sandbox
	Talk  string       // then: the conversation, as PrivateThread.Talk gave it

	// Tools are all that it gets of Workmate. Call carries out these and no others.
	Tools []agent.Tool
	Call  func(tool string, input json.RawMessage) agent.Reply

	// Key is for a key change. Then the tools are all that its agent has, and there are no files.
	Key bool

	// Hear can hear what happens in it, besides the server. The app writes none of that down.
	Hear func(wire.Event)
	// Told is the word that a person saw, if that has to count until its sandbox and both volumes are
	// gone and not only until it is over: see helpLeft.
	Told string
	// Over hears why it ended for good, once. By then it is written down that all of it has to go.
	// When the app stops nobody hears that.
	Over func(why error)
}

var (
	errPrivateHere  = errors.New("this thread is open already")
	errPrivateOver  = errors.New("this thread is closed")
	errPrivateBegin = errors.New("this is not how such a thread begins")
	errPrivateTook  = errors.New("the sandbox of this thread does not end")
	errPrivateModel = errors.New("the server of its model stopped by itself. Start its file by hand once to see why")

	errNoFile      = errors.New("this is not a file that can be read")
	errLinkedFile  = errors.New("this is a link and not a file; choose the file itself")
	errLargeFile   = errors.New("this file is too large for such a thread")
	errAnotherFile = errors.New("this file changed since it was chosen")
)

// aTalk is the form in which Claude Code calls a conversation. The name comes from inside the
// sandbox and is kept outside it, so one of another form is not taken.
var aTalk = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// PrivateThread is one that is open: it can be at work, or wait for a message.
type PrivateThread struct {
	On string // the other computer that its model is on; whoever starts one has to name it
	ID store.PrivateID

	app     *App
	id      string
	account agent.Account // without the address and the key, which only the gate has
	model   string
	path    string // of the server
	key     string
	size    int
	way     *box.Way
	host    *agent.Host
	hear    func(wire.Event)
	ends    func(error)
	told    sync.Once     // that it ended
	to      privateHome   // the server that has its conversation
	done    chan struct{} // closed when it is closed
	once    sync.Once

	says, signs       atomic.Int64 // how many messages it got, and how much happened in it
	silent, unsent    time.Duration
	sawSigns, sawSent int64 // for lookPrivates, with the lock of privateEnds
	shut              bool  // with that lock: it was closed, and nothing that still comes of it counts

	saying sync.Mutex // held while a message is on its way
	mu     sync.Mutex
	box    *box.Box // the last one
	unused bool     // no agent is in it yet
	talk   string

	word    string      // Told of its start
	refused atomic.Bool // its gate did not let a question through since the last message
}

// privateThreads are those that are open, by ID.
type privateThreads struct {
	mu  sync.Mutex
	all map[string]*PrivateThread
}

func (p *privateThreads) has(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.all[id] != nil
}

func (p *privateThreads) get(id string) *PrivateThread {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.all[id]
}

func (p *privateThreads) add(t *PrivateThread) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.all[t.id] != nil {
		return false
	}
	if p.all == nil {
		p.all = map[string]*PrivateThread{}
	}
	p.all[t.id] = t
	return true
}

func (p *privateThreads) list() []*PrivateThread {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Collect(maps.Values(p.all))
}

// uses says whether one that is open has its model with this account.
func (p *privateThreads) uses(account string) bool {
	return slices.ContainsFunc(p.list(), func(t *PrivateThread) bool { return t.account.ID == account })
}

// close is for when the app stops. One that is at work then stays written down as that.
func (p *privateThreads) close() {
	for _, t := range p.list() {
		t.close(true)
	}
}

// StartPrivate opens a private thread, in a sandbox that shares nothing with another one. It
// refuses a model that no person switched on, a computer without Docker, and a server that does not
// know private threads. It waits until what an earlier run of the app left was cleared up, as far as
// that can be done now. One that goes on starts the server of its model if Workmate can and that is
// off, and waits until it answers. If a new one fails halfway, it is over and all of it goes; before
// that point nothing is here, and who made it at the server tries again or calls DropPrivate.
func (a *App) StartPrivate(ctx context.Context, s PrivateStart) (*PrivateThread, error) {
	kind := wire.PrivateReading
	if s.Key {
		kind = wire.PrivateKeys
	}
	if !wire.PrivatesOpen(kind) {
		return nil, errPrivateShut
	}
	if s.Key && (len(s.Files) > 0 || s.Again || len(s.Tools) == 0) || s.ID.String() == "" || s.Again && len(s.Files) > 0 || s.Talk != "" && !(s.Again && aTalk.MatchString(s.Talk)) || len(s.Tools) > 0 && s.Call == nil {
		return nil, errPrivateBegin
	}
	x, err := a.accountOf(s.Account)
	if err != nil {
		return nil, err
	}
	way, on, err := a.privateWay(s.Account, s.Model)
	if err != nil {
		return nil, err
	}
	at, err := url.Parse(x.URL)
	if p, _ := a.Config().Privates.of(s.Account, s.Model); err != nil || p.URL != x.URL { // another account than the way is of
		return nil, errPrivateAnew
	}
	if a.threads.has(s.ID.String()) {
		return nil, errPrivateHere
	} else if err := a.privateBook(); err != nil {
		return nil, err
	} else if err := beginAgain(a.ends.book.Is(s.ID), s.Again); err != nil {
		return nil, err
	}
	to := a.privateServer()
	if to == (privateHome{}) {
		return nil, errPrivateServer
	}
	select {
	case <-a.ends.first:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	t := &PrivateThread{On: on, ID: s.ID, to: to, ends: s.Over, app: a, id: s.ID.String(), model: s.Model, path: at.Path, key: x.Key, size: a.holdsOf(s.Account, s.Model),
		way: way, word: s.Told, hear: s.Hear, talk: s.Talk, done: make(chan struct{})}
	// The agent asks for its model at the gate, which knows where that is. So what runs it
	// gets no address to ask something at by itself, and no key.
	t.account = agent.Account{ID: x.ID, Name: x.Name, Kind: wire.Own, URL: at.Path}
	t.host = &agent.Host{Private: true, Bare: s.Key, Mark: a.opt.Agent.Mark, Tools: s.Tools, Decide: t.decide, Emit: t.heard,
		Call: func(_, _, tool string, input json.RawMessage) agent.Reply {
			if !slices.ContainsFunc(s.Tools, func(x agent.Tool) bool { return x.Name == tool }) {
				return agent.Reply{Text: noTool(tool)}
			}
			return s.Call(tool, input)
		}}
	leave, err := a.enters(s.ID)
	if err != nil {
		return nil, err
	}
	if !a.threads.add(t) {
		leave()
		return nil, errPrivateHere
	}
	halfway, err := t.begin(ctx, s)
	leave()
	if err != nil {
		t.Close()
		if halfway {
			short, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			err = errors.Join(err, a.DropPrivate(short, s.ID))
		}
		return nil, err
	}
	a.ends.mu.Lock()
	if !a.ends.over(s.ID) {
		a.ends.known[t.id] = t
	}
	a.ends.mu.Unlock()
	a.ends.unsent.rings()
	go func() {
		select {
		case <-way.Over:
			a.privateOver(t.ID) // first, for if the app stops now
			t.host.End(t.id, errPrivateOff.Error())
			for i := 0; i < 100 && t.host.Has(t.id, t.account.ID); i++ { // until it told that
				pause(context.Background(), 50*time.Millisecond)
			}
			t.over(errPrivateOff)
		case <-t.done:
		}
	}()
	return t, nil
}

// begin says with an error whether something of a new thread can be there.
func (t *PrivateThread) begin(ctx context.Context, s PrivateStart) (halfway bool, err error) {
	a := t.app
	if err := a.haveImage(ctx); err != nil {
		return false, err
	}
	if why := a.noRoom(ctx, true); why != "" {
		return false, errors.New(why)
	}
	if s.Again {
		if err := t.wakes(ctx); err != nil {
			return false, err
		}
	}
	a.runs.private(t.account.ID, true)
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	if s.Again {
		return false, t.open(ctx)
	}
	if err := t.begins(); err != nil { // before anything is there, or a crash would leave what nobody knows
		return false, err
	}
	if err := a.opt.Sandbox.MakePrivate(ctx, t.id); errors.Is(err, box.ErrTaken) {
		a.neverHere(s.ID) // what is there under its ID is of another one, and stays
		return false, err
	} else if err != nil {
		return true, err
	}
	return true, t.first(ctx, s.Files)
}

func (t *PrivateThread) first(ctx context.Context, files []box.Chosen) error {
	b, err := t.start(ctx)
	if err != nil {
		return err
	}
	if err := b.Fill(ctx, files); err != nil {
		return err
	}
	return b.Begun(ctx)
}

// open starts the sandbox of a thread that began before.
func (t *PrivateThread) open(ctx context.Context) error {
	b, err := t.start(ctx)
	if err != nil {
		return err
	}
	if begun, err := b.HasBegun(ctx); err != nil || !begun {
		b.Close()
		return cmp.Or(err, box.ErrNotWhole)
	}
	return nil
}

func (t *PrivateThread) start(ctx context.Context) (*box.Box, error) {
	if err := t.end(ctx); err != nil { // the name of its sandbox is taken until then
		return nil, err
	}
	b, err := t.app.withImage(ctx, t.app.haveImage, func() (*box.Box, error) {
		return t.app.opt.Sandbox.StartPrivate(ctx, t.id, t.gate())
	})
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.box, t.unused = b, true
	t.mu.Unlock()
	if t.closed() { // meanwhile, and that did not see this one
		b.Close()
		return nil, errPrivateOver
	}
	return b, b.Folder(ctx, box.PrivateFolder)
}

// gate is the only way out of its sandbox: the answers of its model.
func (t *PrivateThread) gate() *box.Gate {
	g := &box.Gate{Private: &box.Answers{Path: t.path, Model: t.model}, Own: t.way.To, OwnKey: t.key, OwnWay: t.way,
		Refused: func() { t.refused.Store(true) }}
	if !t.host.Bare {
		g.Site = func() *box.Site { return t.app.siteOf(t.id) }
	}
	return g
}

// end ends its sandbox, and waits until it is gone. Its files stay.
func (t *PrivateThread) end(ctx context.Context) error {
	t.mu.Lock()
	b := t.box
	t.mu.Unlock()
	if b == nil {
		return nil
	}
	b.Close()
	for !b.Over() {
		if ctx.Err() != nil {
			return errPrivateTook
		}
		pause(ctx, 50*time.Millisecond)
	}
	return nil
}

func (t *PrivateThread) closed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// Say gives it a message. What comes of that goes to its store at the server, and to Hear. During an
// update it is refused.
func (t *PrivateThread) Say(ctx context.Context, text string) (err error) {
	t.saying.Lock()
	defer t.saying.Unlock()
	if t.closed() {
		return errPrivateOver
	} else if err := t.way.May(); err != nil {
		return err
	}
	leave, err := t.app.enters(t.ID)
	if err != nil {
		return err
	}
	defer leave()
	t.refused.Store(false)
	t.says.Add(1)
	if err := t.begins(); err != nil { // after a crash nobody would know that its answer is not whole
		return err
	}
	t.app.siteTurn(t.id, true)
	defer func() {
		if err != nil {
			t.app.siteTurn(t.id, false)
		}
	}()
	t.app.runs.private(t.account.ID, true)
	job := agent.Job{Session: t.id, Message: store.NewID(), Folder: box.Work + "/" + box.PrivateFolder, Account: t.account, Model: t.model,
		Conversation: t.Talk(), Boxed: true, Room: wire.Room{Size: t.size}}
	take := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.unused {
			job.Box, t.unused = t.box, false
		}
	}
	take()
	err = t.host.Send(job, text)
	if !errors.Is(err, agent.ErrNoBox) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, copyTime) // its agent went for want of work
	defer cancel()
	if err := t.open(ctx); err != nil {
		return err
	}
	take()
	return t.host.Send(job, text)
}

// Stop ends the answer that it works on.
func (t *PrivateThread) Stop() {
	t.app.shutSitesOf(t.id)
	t.host.Interrupt(t.id)
}

// Talk is how its agent calls the conversation, always in the form of aTalk.
func (t *PrivateThread) Talk() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.talk
}

// Close ends its agent and its sandbox. What is in there stays, until DropPrivate. If it was at work,
// its answer breaks off, and it rests once the server has all of it.
func (t *PrivateThread) Close() { t.close(false) }

func (t *PrivateThread) close(stops bool) {
	t.once.Do(func() {
		close(t.done)
		t.shuts(false)
		t.host.Close()
		short, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		t.end(short)
		for t.host.Has(t.id, t.account.ID) && short.Err() == nil { // it can still say something
			pause(short, 5*time.Millisecond)
		}
		t.shuts(true)
		t.app.siteTurn(t.id, false)
		t.app.threads.mu.Lock()
		delete(t.app.threads.all, t.id)
		t.app.threads.mu.Unlock()
		if !stops {
			t.app.lookPrivates(t.app.ends.now()) // so that it rests at once if all is told
		}
		t.app.ends.rings() // the server of its model can still have to go off for an end before this
	})
}

// shuts lets nothing more in of a closed thread: at once if it was at rest, and else once its agent
// is gone. So what comes late does not put it back at work, where nobody would look at it any more.
func (t *PrivateThread) shuts(gone bool) {
	e := &t.app.ends
	e.mu.Lock()
	defer e.mu.Unlock()
	if gone || e.book.Is(t.ID) == privateRests {
		t.shut = true
	}
}

// wakes starts the server of its model if that is off and Workmate can, and waits until it answers.
// It went off if another private thread ended while this one was closed.
func (t *PrivateThread) wakes(ctx context.Context) error {
	a := t.app
	x, err := a.accountOf(t.account.ID)
	if err != nil || x.Start == "" {
		return err
	}
	a.runs.busy.Lock() // so also after one that stops it just now
	off := answering(ctx, x.URL) == ""
	if off {
		err = a.startServer(x)
	}
	a.runs.busy.Unlock()
	if off {
		go a.tellAccounts(context.Background())
	}
	for err == nil && answering(ctx, x.URL) != wire.RunsOn {
		switch {
		case ctx.Err() != nil:
			err = ctx.Err()
		case t.closed() || t.unticked():
			err = errPrivateOver
		case !a.runs.ours(x.ID) && answering(ctx, x.URL) == "":
			err = errPrivateModel
		}
		pause(ctx, 200*time.Millisecond)
	}
	return err
}

func (t *PrivateThread) heard(_ string, ev wire.Event) {
	switch ev.Kind {
	case wire.Done, wire.Stopped:
		t.app.siteTurn(t.id, false)
	case wire.Text, wire.Tool, wire.Result: // also of a message that waited, and of an answer that its agent began by itself
		if !t.closed() {
			t.app.siteTurn(t.id, true)
		}
	}
	if ev.Kind == wire.Agent {
		if !aTalk.MatchString(ev.ID) {
			return
		}
		t.mu.Lock()
		t.talk = ev.ID
		t.mu.Unlock()
	}
	t.signs.Add(1)
	if t.hear != nil {
		t.hear(ev)
	}
	e := &t.app.ends
	e.mu.Lock()
	defer e.mu.Unlock()
	if ev.Kind == wire.Delta || t.shut || e.over(t.ID) {
		return
	}
	if e.book.Is(t.ID) == privateRests {
		e.book.Put(t.ID, privateWorks) // what it left running said something
	}
	if !e.unsent.add(t.id, ev) {
		go t.over(errPrivateLine) // who calls has the lock of its agent
	}
}

// decide says what its agent may do. In the sandbox that is all, except where the agent keeps
// its own things. Nobody is asked anything: what would need that is refused.
func (t *PrivateThread) decide(_ string, act agent.Action) string {
	if t.host.Bare {
		return wire.No
	}
	switch act.What {
	case wire.Run:
		return wire.Yes
	case wire.Write, "Read":
		t.mu.Lock()
		b := t.box
		t.mu.Unlock()
		if b == nil || len(act.Paths) == 0 {
			return wire.No
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, p := range act.Paths {
			if !strings.HasPrefix(p, "/") {
				return wire.No
			}
			if real, err := b.Real(ctx, p); err != nil || !strings.HasPrefix(real, box.Work+"/") {
				return wire.No
			}
		}
		return wire.Yes
	}
	return wire.No // its commands can look elsewhere in there
}

// holdsOf gives how much text a model can hold, if its server said so when Workmate last looked.
func (a *App) holdsOf(account, model string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range a.usage[account].Models {
		if m.ID == model {
			return m.Size
		}
	}
	return 0
}

// PrivatePlaces names all that belongs to a private thread on this computer, whether it is
// there or not: its sandbox while it runs, and the volumes with its files and with what its
// agent keeps. The app has nothing of it in its own folder.
func (a *App) PrivatePlaces(id store.PrivateID) (sandbox string, volumes []string) {
	return a.opt.Sandbox.PrivateNames(id.String())
}

// PrivatesLeft gives the private threads of which something is on this computer, also of those
// that a crash left halfway and of those that rest. It names no thread that is open, and none that
// is not in the book of this app: another one can use the same Docker. Without Docker, or if that
// book cannot be read, it is an error, and nobody knows.
func (a *App) PrivatesLeft(ctx context.Context) (list []store.PrivateID, err error) {
	if err := a.privateBook(); err != nil {
		return nil, err
	}
	all, err := a.opt.Sandbox.Privates(ctx)
	for _, s := range all {
		if id, ok := store.ReadPrivateID(s); ok && a.ends.book.Is(id) != "" && !a.threads.has(s) {
			list = append(list, id)
		}
	}
	return list, err
}

// ChoosePrivateFile takes a file of this computer as it is now. It goes to a private thread only
// if it still has the same in it by then. No error has its name.
func ChoosePrivateFile(path string) (box.Chosen, error) {
	in, err := openChosen(path)
	if err != nil {
		return box.Chosen{}, err
	}
	defer in.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(in, box.MaxChosen+1))
	if err != nil {
		return box.Chosen{}, errNoFile
	} else if n > box.MaxChosen {
		return box.Chosen{}, errLargeFile
	}
	want := string(sum.Sum(nil))
	return box.Chosen{Name: filepath.Base(path), Size: n, Open: func() (io.ReadCloser, error) {
		in, err := openChosen(path)
		if err != nil {
			return nil, err
		}
		return &chosen{File: in, sum: sha256.New(), want: want}, nil
	}}, nil
}

func openChosen(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, errNoFile
	} else if st.Mode()&fs.ModeSymlink != 0 {
		return nil, errLinkedFile
	} else if !st.Mode().IsRegular() {
		return nil, errNoFile
	}
	in, err := os.Open(path)
	if err != nil {
		return nil, errNoFile
	}
	if now, err := in.Stat(); err != nil || !os.SameFile(st, now) { // another one came just now
		in.Close()
		return nil, errAnotherFile
	}
	return in, nil
}

// chosen gives an error in the place of its end, if it is not what the person chose.
type chosen struct {
	*os.File
	sum  hash.Hash
	want string
}

func (c *chosen) Read(b []byte) (int, error) {
	n, err := c.File.Read(b)
	c.sum.Write(b[:n])
	if err == io.EOF && string(c.sum.Sum(nil)) != c.want {
		err = errAnotherFile
	} else if err != nil && err != io.EOF {
		err = errNoFile // what the system says has the name in it
	}
	return n, err
}

// WriteTo hides that of the file, which would not look at what goes by.
func (c *chosen) WriteTo(w io.Writer) (int64, error) {
	return io.Copy(w, struct{ io.Reader }{c})
}
