// Package app is what the Workmate app does, without its window: it connects
// out to the server and runs agents in the linked folder.
package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	silence   = 25 * time.Second
	pingEvery = 8 * time.Second
	knock     = 10 * time.Second // for the first answer, so that a person soon sees that there is none
)

// Config is what the app remembers.
type Config struct {
	Home   string `json:"home,omitempty"`   // where the work is: HomeAsk, HomeHere or HomeServer; an older version drops this
	Server string `json:"server"`           // name on the network
	Name   string `json:"name"`             // of this computer
	Folder string `json:"folder,omitempty"` // the one test folder of 0.2
	Key    string `json:"key"`

	Accounts []agent.Account `json:"accounts"`
	Folders  []wire.Folder   `json:"folders"`
	VPN      *VPN            `json:"vpn,omitempty"`
	Cut      *int64          `json:"cut,omitempty"`     // the last narrowing from the server; nothing before the first connection
	Asking   bool            `json:"asking,omitempty"`  // the rights know of asking first; before that, who was not in them might not work
	Mode     string          `json:"mode,omitempty"`    // how agents work here: wire.ModeAuto, ModeAsk or ModeSandbox; nothing from before there was a choice
	Chosen   bool            `json:"chosen,omitempty"`  // a person confirmed that
	Direct   bool            `json:"direct,omitempty"`  // Ask first gives direct work too; a computer from before that has it only after a person says so
	Far      bool            `json:"far,omitempty"`     // sessions elsewhere may ask things of this computer
	Apart    []string        `json:"apart,omitempty"`   // the accounts that may work without a linked folder; see Config.apart for who may now
	Desk     bool            `json:"desk,omitempty"`    // sessions may ask to use the desktop of this computer
	Deleted  []Deleted       `json:"deleted,omitempty"` // folders that can be put back
	Pending  []wire.Cut      `json:"pending,omitempty"` // narrowings that the server does not know yet
	Opened   []string        `json:"opened,omitempty"`  // only on disk: see kept
	Closing  []string        `json:"closing,omitempty"` // clones that were unlinked while they were not there, and so have rules already
	Made     string          `json:"made,omitempty"`    // the image of the sandbox that was there last, so that the window knows without asking Docker
	Tunnel   bool            `json:"tunnel,omitempty"`  // the VPN was started, and nothing says yet that it ended
	Through  bool            `json:"through,omitempty"` // agents directly on this computer start in the holder; an older version drops this
	Vaults   []Vault         `json:"vaults,omitempty"`  // password managers for new keys; an older version drops them. See vaultsAfter
	Went     []Went          `json:"went,omitempty"`    // folders that got another name here, the last one last; an older version drops this
	Hold     *Hold           `json:"hold,omitempty"`    // a folder that the server was asked to hold, until it is sure what was taken away there

	// ByPhone are the folders that a person made or renamed on a phone, with the tools for which the
	// window said yes since, and the sign-in then; see madeByPhone. An older version drops it.
	ByPhone map[string]map[string]int `json:"byPhone,omitempty"`

	// Updates is whether the app looks for a release: see updatesOff. An older version drops
	// it, and then the app looks.
	Updates string `json:"updates,omitempty"`

	// Local models that may work privately. An older version drops them, and then all are off. See privatesAfter.
	Privates privateModels `json:"privates,omitempty"`
}

// Options of the app.
type Options struct {
	Dir     string
	Version string
	Client  *http.Client // reaches the server by name
	Addrs   func() []string
	Near    box.Near      // other devices on that network; nothing if there is none
	Network func() string // the state of the private network, as Tailscale calls it; empty if not known
	Agent   *agent.Host
	Sandbox *box.Engine
	GitHub  *github.Client              // empty means: with the sign-in on this computer
	Memory  func() (memory.Room, error) // of this computer, for tests
	Desk    Desk                        // the same
	Admin   Admin                       // the same
	Ask     bool                        // this program can ask a person where the work has to be; without it a new computer uses a server
	Close   func()                      // ends the program as a person does, so that it can be replaced
	Holder  func() []byte               // the program that holds agents, packed; nothing if this build has none
	Sites   box.Net                     // in place of the internet for a site that a person opens, for tests
}

// App is one running app.
type App struct {
	opt    Options
	outbox *outbox

	answering sync.Mutex // held while an answer is given; taken before mu
	missed    missed

	mu      sync.Mutex
	cfg     Config
	link    string    // how the connection is doing
	down    time.Time // since when, if there is none
	problem *Problem  // why, if that is known
	journal journal
	relink  context.CancelFunc
	line    *downlink            // the last one from the server
	addrsAt []string             // the addresses of this computer that the server knows
	taken   map[string]bool      // commands that were carried out
	gave    map[string]*downlink // by session, the line on which messages were given back; see App.dropped
	held    held
	lives   map[string]*liveFeed
	asks    map[string]question     // of Workmate itself, that are open
	usage   map[string]wire.Account // by account
	stale   map[string]string       // by kind, why its agent could not be updated
	look    chan struct{}           // asks for a fresh look at the usage
	works   works
	boxes   sandboxes
	vpn     vpns
	repos   repos
	sends   sends
	sites   privateSites
	comes   arrivals
	memory  waiting
	toldMu  sync.Mutex // for the files of keepTold
	hears   sync.Map   // by session, a hearing of the turn under way
	laid    sync.Map   // by session or sandbox, a laid
	newest  *newest    // of the server that the app has now; see App.heard
	setup   sync.Mutex // held while the setup changes
	cuts    sync.Mutex
	choice  []wire.Cut // of a choice of models from elsewhere, as long as not all of it came; only for who reads the connection
	behind  bool       // the disk did not take one of those, so none after it counts until the next connection; only for who reads that
	telling sync.Mutex // held while the server hears of folders or accounts
	missing missing
	drives  drives
	fars    fars
	files   noteFiles
	desks   desks

	wideThere    atomic.Bool  // the server knows wire.ThisComputer
	toolRules    atomic.Int64 // the number of the rules of tools that it knows, or 0
	tellingTools sync.Mutex
	toolsTold    string // the half that the server has, under that lock
	toolLists    toolLists
	toolCards    toolCards
	yesHere      toolsHere
	toolSigns    toolSigning
	aims         aims
	clicks       clicks
	halts        halts
	runs         runs
	update       updating
	lands        landings
	homes        homes
	tries        tries
	temps        ownTemps
	through      through
	vaults       vaults
	keys         keychanges
	orders       privateOrders
	outs         privateOuts
	yeses        yeses
	threads      privateThreads
	ends         privateEnds
	moves        shifts
	widths       atomic.Int64 // how often wide looked at the disk, for tests

	patience patience
	lookUp   func(context.Context, string) ([]netip.Addr, error) // the addresses of a name, for tests; nil is the system
	admins   admins
	releases releases

	adding  sync.Map                         // folders with files that come in, or are on their way to a sandbox
	diskOf  func(string) (store.Disk, error) // for tests; nil is the system
	brought func()                           // for tests: the files of a message are in their place
}

// States of the connection.
const (
	Connecting = "connecting"
	Waiting    = "waiting" // for approval
	Linked     = "linked"
)

// signIn finds the sign-in to GitHub of this computer. A test puts another one in its place.
var signIn = git.GitHubToken

// Open reads the settings in opt.Dir, and makes them at the first start.
func Open(opt Options) (*App, error) {
	if err := os.MkdirAll(opt.Dir, 0o700); err != nil {
		return nil, err
	}
	if opt.GitHub == nil {
		opt.GitHub = &github.Client{Token: signIn}
	}
	if opt.Sandbox == nil {
		opt.Sandbox = &box.Engine{}
	}
	if opt.Memory == nil {
		opt.Memory = memory.Now
	}
	if opt.Desk == nil {
		opt.Desk = realDesk{filepath.Join(opt.Dir, "deskdive")}
	}
	if opt.Admin == nil {
		opt.Admin = realAdmin{opt.Dir}
	}
	a := &App{opt: opt, link: Connecting, down: time.Now(), journal: journal{path: filepath.Join(opt.Dir, "workmate.log")}, taken: map[string]bool{}, held: held{all: map[string]func(*work){}}, lives: map[string]*liveFeed{}, asks: map[string]question{}, usage: map[string]wire.Account{}, stale: map[string]string{}, look: make(chan struct{}, 1), relink: func() {}, orders: privateOrders{wake: make(chan struct{}, 1)}}
	a.update.open()
	a.releases.open()
	a.homes.open = openInside
	a.lands.wake, a.lands.now, a.lands.ask = make(chan struct{}, 1), time.Now, opt.Agent.Answered
	a.desks.waits, a.desks.views, a.desks.quit = map[string]*waiter{}, map[string]*view{}, make(chan struct{})
	a.repos.all, a.repos.lock, a.repos.room = map[string]repoNow{}, map[string]chan struct{}{}, make(chan struct{}, maxClones)
	b, err := os.ReadFile(filepath.Join(opt.Dir, "config.json"))
	if err == nil {
		err = json.Unmarshal(b, &a.cfg)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	a.cfg.Folders, a.cfg.Opened = unkept(a.cfg.Folders, a.cfg.Opened), nil
	home := a.home() // before there is a key
	if len(a.cfg.Accounts) == 0 {
		a.cfg.Accounts = []agent.Account{{ID: "default", Name: "Claude", Kind: wire.Claude}}
	}
	a.boxes.all, a.boxes.hosts, a.boxes.signing = map[string]*box.Box{}, map[string]*answer{}, map[string]*signing{}
	if a.cfg.Folder != "" {
		// The test folder goes on as it was: everything asks first.
		who := map[string]wire.Rule{}
		for _, x := range a.cfg.Accounts {
			who[x.ID] = wire.Rule{Write: wire.Asks, Run: wire.Asks, Net: wire.Asks, Push: wire.Asks}
		}
		a.cfg.Folders, a.cfg.Folder = []wire.Folder{{Path: a.cfg.Folder, Sandbox: true, Direct: true, Who: who}}, ""
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if !a.cfg.Asking {
		a.cfg.Folders = rights.Clone(a.cfg.Folders)
		keepOut(a.cfg.Folders, a.cfg.Accounts)
		a.cfg.Asking = true
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if a.cfg.Mode == "" {
		a.firstMode()
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if a.cfg.Mode == wire.ModeAsk && !a.cfg.Direct { // an older app does not keep that Ask first gave direct work
		if now := rights.Unopened(a.cfg.Folders); !rights.Same(a.cfg.Folders, now) {
			a.cfg.Folders = now
			if err := a.save(); err != nil {
				return nil, err
			}
		}
	}
	if a.cfg.Desk { // it can be on from a version in which it gave nobody the desktop
		if now := rights.Fill(a.cfg.Folders, a.setting()); !rights.Same(a.cfg.Folders, now) {
			a.cfg.Folders = now
			if err := a.save(); err != nil {
				return nil, err
			}
		}
	}
	if now := vaultsAfter(a.cfg, a.cfg); len(now) != len(a.cfg.Vaults) { // somebody else changed the file
		a.cfg.Vaults = now
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if now := privatesAfter(a.cfg); !slices.Equal(now, a.cfg.Privates) { // the same
		a.cfg.Privates = now
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if a.cfg.Home != home {
		a.cfg.Home = home
		if err := a.save(); err != nil { // the next start chooses the same, so this holds nobody up
			a.journal.write("error: the settings could not be saved: " + err.Error())
		}
	}
	if a.cfg.Key == "" {
		a.cfg.Key = store.NewID() + store.NewID()
		a.cfg.Server = "workmate"
		if a.cfg.Name, err = os.Hostname(); err != nil {
			a.cfg.Name = runtime.GOOS
		}
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	a.yesHere.path = filepath.Join(opt.Dir, "toolbox.json")
	if err := a.works.open(filepath.Join(opt.Dir, "work.json")); err != nil {
		return nil, err
	}
	if a.outbox, err = openOutbox(filepath.Join(opt.Dir, "outbox.jsonl")); err != nil {
		return nil, err
	}
	if err := a.comes.open(filepath.Join(opt.Dir, "arrivals.json")); err != nil {
		a.outbox.file.Close()
		return nil, err
	}
	if err := a.admins.open(filepath.Join(opt.Dir, "admin.json")); err != nil {
		a.outbox.file.Close()
		return nil, err
	}
	a.runs.open(filepath.Join(opt.Dir, "servers.json"))
	a.openPrivates(filepath.Join(opt.Dir, privateBookFile))
	a.vaults.keepers.open(filepath.Join(opt.Dir, keepersFile), a.keepersThere)
	if wire.KeyChangesOpen() {
		a.keys.open(filepath.Join(opt.Dir, keyChangesFile), a.vaults.keepers.running())
	}
	a.clicks.path = filepath.Join(opt.Dir, "clicks.jsonl")
	a.halts.path = filepath.Join(opt.Dir, "halts.jsonl")
	a.tries.path = filepath.Join(opt.Dir, triesFile)
	a.temps.open(filepath.Join(opt.Dir, "temps.json"), a.journal.write)
	a.memory.waits, a.memory.fresh = map[string]context.CancelFunc{}, map[string]time.Time{}
	sum := sha256.Sum256([]byte(opt.Dir))
	opt.Agent.Mark = hex.EncodeToString(sum[:6])
	opt.Agent.Decide, opt.Agent.Kinds, opt.Agent.Why, opt.Agent.Tools, opt.Agent.Call = a.decide, a.kindsOf, a.why, tools, a.call
	opt.Agent.Real, opt.Agent.After = a.really, a.after
	opt.Agent.Begin, opt.Agent.Dropped, opt.Agent.Keeper = a.begins, a.dropped, keeps{&a.works}
	opt.Agent.GiveBack = a.askedAgain
	opt.Agent.Reach, opt.Agent.Read, opt.Agent.Back = a.reaches, a.isRead, a.isBack
	opt.Agent.Emit = func(session string, ev wire.Event) {
		if ev.Turn != nil {
			ev.Turn.Memory = a.memory.peak(session)
		}
		if ev.Kind == wire.Done || ev.Kind == wire.Stopped && ev.Cut == "" {
			a.forgetAsked(session) // else the next message does that
		}
		a.keepsNews(session, ev)
		a.record(session, ev)
		a.notice(session, ev)
		if ev.Kind == wire.Done {
			a.lookAtUsage()
		}
	}
	if err := a.moves.open(filepath.Join(opt.Dir, "move.json")); err != nil {
		a.outbox.file.Close()
		return nil, err
	}
	a.moves.bars = a.cfg.Hold
	a.resumes() // first, because all else goes by where the folders are
	a.openThrough()
	a.settleFirst()
	return a, nil
}

func (a *App) save() error {
	cfg := a.cfg
	cfg.Folders, cfg.Opened = kept(cfg.Folders)
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFile(filepath.Join(a.opt.Dir, "config.json"), b)
}

// Config returns the settings. The folders in it are those of the app itself, for
// others read them at the same time: who changes them does that in a copy.
func (a *App) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// change alters the settings and tells the server by connecting anew.
func (a *App) change(f func(*Config)) error {
	err := a.keep(f)
	if err == nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.relink()
	}
	return err
}

// keep alters the settings and nothing else. It gives f a copy of the folders, as
// who called Config still reads the ones of before, without the lock. What a server said
// of the notes does not count for another one, so that begins anew with it.
func (a *App) keep(f func(*Config)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	old := a.cfg
	a.cfg.Folders = rights.Clone(a.cfg.Folders)
	f(&a.cfg)
	a.cfg.Folders = a.moves.beside(old.Folders, a.cfg.Folders, a.settingOf(a.cfg))
	a.cfg.Vaults = vaultsAfter(old, a.cfg)
	a.cfg.Privates = privatesAfter(a.cfg)
	if err := a.save(); err != nil {
		a.cfg = old
		return err
	}
	if a.cfg.Home != old.Home || a.cfg.Server != old.Server {
		a.shutAllSites()
		a.newest = &newest{}
		a.works.pending.Go(a.closeFiles) // see App.opens
	}
	a.yeses.only(a.cfg.Privates)
	if wire.PrivatesOpen(wire.PrivateReading) && old.worksHere() != a.cfg.worksHere() { // without a connection each thread here is Shielded
		a.relink()
	}
	return nil
}

func (a *App) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	cfg := a.Config()
	r, err := http.NewRequestWithContext(ctx, method, "http://"+cfg.host()+path, body)
	if err != nil {
		return nil, err
	}
	a.sign(r, cfg)
	return r, nil
}

func (a *App) sign(r *http.Request, cfg Config) {
	r.Header.Set("Authorization", "Bearer "+cfg.Key)
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("X-Workmate-Name", cfg.Name)
}

func (a *App) post(ctx context.Context, path string, body []byte) error {
	_, err := a.posts(ctx, path, body)
	return err
}

// posts is post for who wants to know which good answer it was.
func (a *App) posts(ctx context.Context, path string, body []byte) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		return 0, badStatus(resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// Run keeps the app connected until ctx ends.
func (a *App) Run(ctx context.Context) {
	defer context.AfterFunc(ctx, a.Quit)() // the connection itself can wait for the window
	var wg sync.WaitGroup
	a.journal.write("start " + a.opt.Version)
	defer a.journal.write("stop")
	a.opt.Agent.Sweep()
	a.dropHalves()
	wg.Go(a.tidyHolder)
	wg.Go(func() { a.watchMemory(ctx) })
	wg.Go(func() {
		a.outbox.run(ctx, func(ctx context.Context, b []byte) error {
			err := a.post(ctx, "/api/app/events", b)
			if err != nil && ctx.Err() == nil {
				a.failed(err) // connecting waits for this, so it would not find out itself
				a.outOfRoom(err)
			}
			return err
		},
			func(ctx context.Context) { pause(ctx, time.Second) })
	})
	wg.Go(func() { a.sendPrivates(ctx) })
	wg.Go(func() { a.clearsPrivates(ctx) })
	wg.Go(func() { a.startsPrivates(ctx) })
	wg.Go(func() { a.watchUsage(ctx) })
	wg.Go(func() { a.watchPRs(ctx) })
	wg.Go(func() { a.watchLandings(ctx) })
	wg.Go(func() { a.watchFiles(ctx) })
	wg.Go(func() { a.watchMissing(ctx) })
	wg.Go(func() { a.watchMove(ctx) })
	wg.Go(func() { a.watchRuns(ctx) })
	wg.Go(func() { a.watchClicks(ctx) })
	wg.Go(func() { a.opt.Agent.TryNowAndThen(ctx, a.mayTry, a.tries.add) })
	a.readyAhead()
	if a.Config().Desk && a.opt.Desk.Here() {
		go a.fetchDesk()
	}
	if a.mode() == wire.ModeSandbox && a.usesVPN() {
		go a.connectVPN()
	} else if a.Config().Tunnel {
		wg.Go(func() { a.sweepVPN(ctx) })
	}
	a.expectRepos()
	wg.Go(func() { a.getRepos(ctx) })
	wg.Go(func() { a.updateAgents(ctx) })
	wg.Go(func() { a.watchOffer(ctx) })
	wg.Go(func() { a.watchReleases(ctx) })
	wg.Go(func() { a.watchCutOff(ctx) })
	wg.Go(func() { a.watchAdmin(ctx) })
	if wire.KeyChangesOpen() && a.hasKeeper() {
		wg.Go(func() { a.watchKeys(ctx) })
	}
	for ctx.Err() == nil {
		one, cancel := context.WithCancel(ctx)
		a.mu.Lock()
		a.relink = cancel
		a.mu.Unlock()
		err := a.connect(ctx, one)
		changed := one.Err() != nil
		cancel()
		if !errors.Is(err, errNotApproved) {
			a.setLink(Connecting)
			if !changed {
				a.failed(err)
			}
		}
		if !changed {
			pause(ctx, time.Second)
		}
	}
	a.tries.close()
	a.Quit()
	a.works.pending.Wait()
	a.shutAllSites()
	a.closeDesk() // first, because ending the agents can take a moment
	a.closeAdmin()
	a.lookPrivates(a.ends.now()) // one that came to rest just now, or the next start ends it
	a.threads.close()
	a.opt.Agent.Close()
	a.closeDesk() // one that a person approved just then
	a.closeAdmin()
	wg.Wait()
	a.works.pending.Wait() // a look at an account that ended just now can have something to keep
	a.endClones()
	a.dropVPN()
	a.closeHome() // last, because all of that can still tell it something
}

var errNotApproved = errors.New("not approved yet")

// connect holds one connection to the server and carries out what comes in. What
// it starts goes on when the connection breaks, but not longer than life.
func (a *App) connect(life, ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	switch a.Config().Home {
	case HomeAsk: // nothing begins before somebody chose, and that ends this
		<-ctx.Done()
		return ctx.Err()
	case HomeHere:
		if err := a.openHome(); err != nil {
			return err
		}
	}

	// First ask where we stand: this also puts a new computer on the list.
	ask, stop := context.WithTimeout(ctx, knock)
	defer stop()
	r, err := a.request(ask, http.MethodGet, "/api/me", nil)
	if err != nil {
		return err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return badStatus(resp.StatusCode)
	}
	var me struct {
		ID       string
		Waiting  bool
		Private  bool
		Privates bool
		Sites    bool
		Wide     bool  // it knows wire.ThisComputer
		Tools    int   // the rules of tools that it knows
		Since    int64 // when this computer was linked
	}
	err = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if err != nil {
		return err
	}
	if me.Waiting {
		a.notKnownAt(r.URL.Host)
		a.setLink(Waiting)
		return errNotApproved
	}
	a.wideThere.Store(me.Wide)
	a.toolRules.Store(int64(me.Tools))
	a.comes.mu.Lock()
	a.comes.own, a.comes.since = me.ID, me.Since
	a.comes.mu.Unlock()

	// What happened before must be told before saying what runs now. A turn can
	// end after that, while the server did not hear of it yet. It is still named
	// here, or the server takes it for one that was cut off and lets it go on.
	live := append(a.preparing(), a.opt.Agent.Live()...)
	a.outbox.drained(ctx)
	a.settlesFirst(ctx)
	live = slices.Concat(live, a.preparing(), a.opt.Agent.Live(), a.opt.Agent.Asking()) // a question at rest is not cut off either
	slices.Sort(live)
	cfg := a.Config()
	hello := wire.Hello{Name: cfg.Name, OS: runtime.GOOS, Version: a.opt.Version, Folders: []string{}, Live: slices.Compact(live), Addrs: a.addrs(), Accounts: a.accounts(), Memory: a.Memory()}
	hello.Rights, hello.Cut, hello.Looks, hello.Files, hello.AnyFiles = a.moves.told(cfg.Folders), cfg.Cut, true, true, true
	hello.Far, hello.Doing, hello.VPN = cfg.Far, a.fars.doing(), cfg.VPN != nil
	hello.Run, hello.Pauses, hello.Paused = a.update.run, true, a.update.id()
	hello.Keeps, hello.Open, hello.Nobody, hello.Offer = true, a.askedFirst(), true, a.offersTo()
	hello.Uses, hello.Drives = a.deskUses(), a.Drives()
	hello.Presses, hello.Keys = true, wire.KeyChangesOpen() && a.hasKeeper() // a vault can come later
	hello.Gets, hello.Renames, hello.Moves, hello.Private, hello.Joins = true, true, true, true, true
	hello.Orders = wire.PrivatesOpen(wire.PrivateReading)
	hello.Takes, hello.Sites = hello.Orders, hello.Orders
	hello.Again = a.opt.Agent.GiveBack != nil
	hello.Closed = wire.PrivatesOpen(wire.PrivateReading) && !cfg.worksHere()
	hello.Admin = a.AdminState()
	hello.Apart = &wire.Apart{In: apartIn(), Accounts: cfg.apart(), Free: a.apartFree()}
	hello.Tools = wire.ToolRules
	hello.Wide = a.opt.Desk.Here() && !a.opt.Desk.Elevated()
	if hello.Rights == nil {
		hello.Rights = []wire.Folder{}
	}
	for _, f := range hello.Rights {
		hello.Folders = append(hello.Folders, f.Path)
	}
	b, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	if r, err = a.request(ctx, http.MethodGet, "/api/app/link?hello="+url.QueryEscape(string(b)), nil); err != nil {
		return err
	}
	quiet := time.AfterFunc(lineGone, cancel)
	defer quiet.Stop()
	if resp, err = a.client().Do(r); err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return badStatus(resp.StatusCode)
	}
	on := &downlink{from: resp.Body, came: func() { quiet.Reset(lineGone) }}
	a.mu.Lock()
	on.anew, a.line, a.addrsAt = a.relink, on, hello.Addrs
	a.mu.Unlock()
	a.setLink(Linked)
	if !me.Sites { // it does not say after this connection what may be open
		a.shutAllSites()
	}
	a.privateLine(true, me.ID, me.Private)
	a.orders.knows.Store(me.Privates)
	defer a.privateLine(false, "", false)
	a.keys.anew.Store(true)
	a.keys.ring()
	if !rights.Same(hello.Rights, a.moves.told(a.Config().Folders)) { // changed while it connected
		go a.tellFolders(life)
	}
	go a.sendCuts(life)
	go a.tellMissing(life, true)
	go a.drivesKnown(life, on, hello.Drives)
	go a.anewTools(life)
	a.deskBack(hello.Uses)
	if a.opt.Admin.Here() {
		a.tellAdmin() // it can have changed while it connected
	}

	go func() {
		for ctx.Err() == nil {
			pause(ctx, pingEvery)
			if ctx.Err() != nil {
				return // this round was not a whole one
			}
			a.ping(ctx)
		}
	}()
	go func() {
		for ctx.Err() == nil {
			a.tellAddrs(ctx) // the next round tries it again
			pause(ctx, addrsEvery)
		}
	}()
	a.choice, a.behind = nil, false // the server tells all of that again
	lines := bufio.NewReaderSize(on, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return err
		}
		eachLine(line, wire.MarkLine, a.marked)
		eachLine(line, "data: ", func(b []byte) {
			var c wire.Command
			if json.Unmarshal(b, &c) == nil {
				a.do(life, c)
			}
		})
	}
}

// ping is called every pingEvery. It says that the app is there, and which agents
// give no sign of life.
func (a *App) ping(ctx context.Context) error {
	b, _ := json.Marshal(wire.Ping{Silent: a.opt.Agent.Silent(pingEvery)})
	return a.post(ctx, "/api/app/ping", b)
}

// tellAddrs tells the server the addresses of this computer, if they are others than it knows. By
// those it tells a browser here from a device of a person elsewhere.
func (a *App) tellAddrs(ctx context.Context) error {
	now := a.addrs()
	a.mu.Lock()
	on, known := a.line, slices.Equal(now, a.addrsAt)
	a.mu.Unlock()
	if known {
		return nil
	}
	b, _ := json.Marshal(wire.Ping{Addrs: now})
	if err := a.post(ctx, "/api/app/ping", b); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.line == on { // else a newer hello said them
		a.addrsAt = now
	}
	return nil
}

// onLine is the last line from the server.
func (a *App) onLine() *downlink {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.line
}

func (a *App) addrs() []string {
	out := []string{}
	if list, err := net.InterfaceAddrs(); err == nil {
		for _, x := range list {
			if n, ok := x.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				out = append(out, n.IP.String())
			}
		}
	}
	if a.opt.Addrs != nil {
		out = append(out, a.opt.Addrs()...)
	}
	slices.Sort(out) // so that another order is no change
	return slices.Compact(out)
}

func (a *App) do(ctx context.Context, c wire.Command) {
	if a.isPrivate(c.Session) { // what is for ordinary sessions never reaches a private thread
		return
	}
	if c.Type == wire.LookPrivate {
		a.looksPrivate()
		a.ends.rings()
		return
	}
	if c.Type == wire.DoPrivate && c.Order != nil {
		a.orderPrivate(*c.Order)
		return
	}
	if c.Type == wire.Narrow && c.Cut != nil {
		a.narrow(*c.Cut)
		return
	}
	if a.far(ctx, c) {
		return
	}
	if c.Type == wire.Look || c.Type == wire.Make {
		go a.lookIn(ctx, c) // a disk can be slow
		return
	}
	if c.Type == wire.Rename && c.Rename != nil {
		go a.renamesForPhone(ctx, c)
		return
	}
	if c.Type == wire.Repos {
		go a.tellRepos(ctx, c)
		return
	}
	if c.Type == wire.Arrive && c.Arrive != nil {
		a.arrive(*c.Arrive)
		return
	}
	if c.Type == wire.Arrivals {
		a.arrivalsNamed(c.Only)
		return
	}
	if c.Type == wire.UseDesk {
		a.deskWord(c.Session, c.Text, c.About) // before the next mark, see marked
		if c.ID != "" {
			a.confirm(c.Session, wire.UseDesk+":"+c.ID, false)
		}
		return
	}
	if c.Type == wire.UseAdmin {
		rest := a.takeAdmin(wire.AdminWord{Session: c.Session, Do: c.Text, Minutes: c.Minutes}, c.By, false)
		go func() {
			if err := rest(); err != nil {
				a.adminFailed(err)
			}
		}()
		return
	}
	if c.Type == wire.UseTool && c.Tool != nil {
		go a.toolForPhone(ctx, c)
		return
	}
	if c.Type == wire.Serve {
		go a.RunServer(c.Account, c.OK) // what goes wrong shows with the account
		return
	}
	if c.Type == wire.Pausing && c.Pause != nil {
		a.pausing(ctx, *c.Pause)
		return
	}
	if c.Type == wire.ChangeKey && c.Key != nil && wire.KeyChangesOpen() {
		go a.passedKey(*c.Key)
		return
	}
	if c.Type == wire.Landing { // the server ended it already
		a.stopLandings(func(x landingOf) (string, string) {
			if x.session != c.Session || x.ID != c.ID {
				return "", ""
			}
			return wire.LandEnded, a.says("the server", "Workmate") + " ended it"
		})
		return
	}
	if c.Type == "stop" {
		if c.ID != "" { // before the agent ends, which can take a while
			a.confirm(c.Session, c.Type+":"+c.ID, false)
		}
		if c.ID != "" && len(c.Only) == 0 { // the server tells it until it has that answer, and by then this can do something newer
			a.mu.Lock()
			again := a.taken[c.Session+c.Type+":"+c.ID]
			a.taken[c.Session+c.Type+":"+c.ID] = true
			a.mu.Unlock()
			if again {
				return
			}
		}
		a.halt(c.Session, c.Only...)
		return
	}
	if c.Type == wire.TakeBack || c.Type == wire.SendNow {
		a.order(ctx, c)
		return
	}
	id, keys := c.Type+":"+c.ID, append(a.keyTools(c.Role), a.privateTools(c.Role)...)
	a.mu.Lock()
	if store.ForAgent(c.Type) && a.comesAnew(c.Session) {
		a.mu.Unlock()
		return // it comes again on the next line, behind what was given back
	}
	again := a.taken[c.Session+id]
	a.taken[c.Session+id] = true
	job := agent.Job{Session: c.Session, Message: id, Folder: c.Folder, Model: c.Model, Effort: c.Effort, Conversation: c.Agent, History: c.History, Since: time.Now(), Tools: slices.Concat(roleTools(c.Role), keys), Joins: c.Type == wire.User && c.Joins, Anew: c.Anew, Tooled: c.Tooled}
	if c.Room != nil {
		job.Room = *c.Room
	}
	i := slices.IndexFunc(a.cfg.Accounts, func(x agent.Account) bool { return x.ID == c.Account })
	if i >= 0 {
		job.Account = a.cfg.Accounts[i]
	}
	a.mu.Unlock()
	if again {
		return
	}
	if c.Type == wire.Forget {
		a.forget(ctx, c)
		return
	}
	switch c.Type {
	case wire.Answer:
		// During and after an update an answer is written down, and only then the
		// server does not have to keep it any more.
		_, kept := a.keptAsk(c.Session, c.ID)
		if kept = kept || a.update.held(); !kept {
			a.confirm(c.Session, id, false)
		}
		a.answering.Lock()
		if c.Nobody {
			a.leaveOut(c.Session, c.ID)
		} else {
			if c.OK && c.Keep == wire.ThisSession {
				a.allow(c.Session, c.ID, c.Keep)
			}
			a.answeredFor(c.Session, c.ID, c.OK, false, c.Minutes, c.Keep)
		}
		a.answering.Unlock()
		if kept {
			a.confirm(c.Session, id, false)
		}
	case wire.User, wire.Compact:
		a.held.join(c.Session, id, c.On)
		if job.Joins {
			a.held.may(c.Session, id)
		}
		a.confirm(c.Session, wire.Has+id, false)
		if c.Place == "" {
			c.Place = wire.Direct
		}
		if a.desks.of(c.Session) == nil {
			a.showDesk(c.Session, wire.Desktop{}, nil) // how the last task ended is no news any more
		}
		// The rules of this computer decide, whatever the server says. If its folder gets
		// another name just now, that is looked at once it is there.
		var err error
		since := a.moves.finished()
		later := a.moves.goes(since, c.Folder)
		if i < 0 {
			err = errors.New("this account is not on this computer any more")
		} else if err == nil {
			if !later {
				err = a.startable(c)
			}
			if err == nil {
				a.runs.using.RLock()
				defer a.runs.using.RUnlock()
				err = a.answers(job.Account)
			}
		}
		if err == nil {
			a.prepareSince(ctx, c, job, nil, since, later)
		} else {
			go a.tellMissing(ctx, false)
			a.refuse(c.Session, id, err.Error())
		}
	default:
		// Not confirmed: this app did not do it, so nobody may think that it did.
		log.Printf("the server asks for %q, which this app does not know", c.Type)
		if c.Session == "" {
			return
		}
		step := store.NewID()
		a.record(c.Session, wire.Event{Kind: wire.Tool, ID: step, Tool: wire.Self, Text: "something this app does not know", Detail: "The server asked for: " + c.Type, At: time.Now().UnixMilli()})
		a.record(c.Session, wire.Event{Kind: wire.Result, ID: step, Text: "Workmate on this computer is older than the server, so it did nothing. Update it.", At: time.Now().UnixMilli()})
	}
}

// Client reaches the server as this app does.
func (a *App) Client() *http.Client { return a.client() }
