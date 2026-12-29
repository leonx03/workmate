package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// The closed sandbox of a private thread: see "The sandbox of a private thread" in the plan.
// Nothing asks for one yet: no request of the server, page or window, and no tool, leads to
// StartPrivate.
//
// A private thread is no session of this app. It is not in works, boxes or the agents of
// Options.Agent, and it has no folder, rules, notes or outbox. So what goes over those, such as
// taking commits out, an update, the list of sandboxes and cleaning up, does not meet it.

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

	// Hear is the only one that hears what happens in it. The app writes none of that down.
	Hear func(wire.Event)
}

var (
	errPrivateHere  = errors.New("this thread is open already")
	errPrivateOver  = errors.New("this thread is closed")
	errPrivateBegin = errors.New("this is not how such a thread begins")
	errPrivateTook  = errors.New("the sandbox of this thread does not end")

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
	done    chan struct{} // closed when it is closed
	once    sync.Once

	saying sync.Mutex // held while a message is on its way
	mu     sync.Mutex
	box    *box.Box // the last one
	unused bool     // no agent is in it yet
	talk   string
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

func (p *privateThreads) close() {
	p.mu.Lock()
	list := []*PrivateThread{}
	for _, t := range p.all {
		list = append(list, t)
	}
	p.mu.Unlock()
	for _, t := range list {
		t.Close()
	}
}

// StartPrivate opens a private thread, in a sandbox that shares nothing with another one. It
// refuses a model that no person switched on, and a computer without Docker. If a new one
// fails halfway, all of it goes again; what a crash leaves is in PrivatesLeft.
func (a *App) StartPrivate(ctx context.Context, s PrivateStart) (*PrivateThread, error) {
	if s.ID.String() == "" || s.Hear == nil || s.Again && len(s.Files) > 0 || s.Talk != "" && !(s.Again && aTalk.MatchString(s.Talk)) || len(s.Tools) > 0 && s.Call == nil {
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
	t := &PrivateThread{On: on, app: a, id: s.ID.String(), model: s.Model, path: at.Path, key: x.Key, size: a.holdsOf(s.Account, s.Model),
		way: way, hear: s.Hear, talk: s.Talk, done: make(chan struct{})}
	// The agent asks for its model at the gate, which knows where that is. So what runs it
	// gets no address to ask something at by itself, and no key.
	t.account = agent.Account{ID: x.ID, Name: x.Name, Kind: wire.Own, URL: at.Path}
	t.host = &agent.Host{Private: true, Mark: a.opt.Agent.Mark, Tools: s.Tools, Decide: t.decide, Emit: t.heard,
		Call: func(_, tool string, input json.RawMessage) agent.Reply {
			if !slices.ContainsFunc(s.Tools, func(x agent.Tool) bool { return x.Name == tool }) {
				return agent.Reply{Text: noTool(tool)}
			}
			return s.Call(tool, input)
		}}
	if !a.threads.add(t) {
		return nil, errPrivateHere
	}
	if err := t.begin(ctx, s); err != nil {
		t.Close()
		return nil, err
	}
	go func() {
		select {
		case <-way.Over:
			t.host.End(t.id, errPrivateOff.Error())
			for i := 0; i < 100 && t.host.Has(t.id, t.account.ID); i++ { // until it told that
				pause(context.Background(), 50*time.Millisecond)
			}
			t.Close()
		case <-t.done:
		}
	}()
	return t, nil
}

func (t *PrivateThread) begin(ctx context.Context, s PrivateStart) error {
	a := t.app
	if err := a.haveImage(ctx); err != nil {
		return err
	}
	if why := a.noRoom(ctx, true); why != "" {
		return errors.New(why)
	}
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	if s.Again {
		return t.open(ctx)
	}
	if err := a.opt.Sandbox.MakePrivate(ctx, t.id); err != nil {
		return err // what is there under its ID is of another one, and stays
	}
	err := t.first(ctx, s.Files)
	if err != nil {
		short, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err = errors.Join(err, t.end(short), a.opt.Sandbox.ForgetPrivate(short, t.id))
	}
	return err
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
	if !b.HasBegun(ctx) {
		b.Close()
		return box.ErrNotWhole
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
	return &box.Gate{Private: &box.Answers{Path: t.path, Model: t.model}, Own: t.way.To, OwnKey: t.key, OwnWay: t.way}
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

// Say gives it a message. What comes of that goes to Hear.
func (t *PrivateThread) Say(ctx context.Context, text string) error {
	t.saying.Lock()
	defer t.saying.Unlock()
	if t.closed() {
		return errPrivateOver
	} else if err := t.way.May(); err != nil {
		return err
	}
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
	err := t.host.Send(job, text)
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
func (t *PrivateThread) Stop() { t.host.Interrupt(t.id) }

// Talk is how its agent calls the conversation, always in the form of aTalk.
func (t *PrivateThread) Talk() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.talk
}

// Close ends its agent and its sandbox. What is in there stays, until DropPrivate.
func (t *PrivateThread) Close() {
	t.once.Do(func() {
		close(t.done)
		t.host.Close()
		short, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		t.end(short)
		t.app.threads.mu.Lock()
		defer t.app.threads.mu.Unlock()
		delete(t.app.threads.all, t.id)
	})
}

func (t *PrivateThread) heard(_ string, ev wire.Event) {
	if ev.Kind == wire.Agent {
		if !aTalk.MatchString(ev.ID) {
			return
		}
		t.mu.Lock()
		t.talk = ev.ID
		t.mu.Unlock()
	}
	t.hear(ev)
}

// decide says what its agent may do. In the sandbox that is all, except where the agent keeps
// its own things. Nobody is asked anything: what would need that is refused.
func (t *PrivateThread) decide(_ string, act agent.Action) string {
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
// that a crash left halfway. Without Docker it is an error, and nobody knows.
func (a *App) PrivatesLeft(ctx context.Context) (list []store.PrivateID, err error) {
	all, err := a.opt.Sandbox.Privates(ctx)
	for _, s := range all {
		if id, ok := store.ReadPrivateID(s); ok {
			list = append(list, id)
		}
	}
	return list, err
}

// DropPrivate ends a private thread and removes all that PrivatePlaces names. After an error
// something can still be there, and it can be done again.
func (a *App) DropPrivate(ctx context.Context, id store.PrivateID) error {
	if t := a.threads.get(id.String()); t != nil {
		t.Close()
	}
	return a.opt.Sandbox.ForgetPrivate(ctx, id.String())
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
