package toolbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/store"
)

// Version is the number that app and server tell each other. It is one higher with each version
// that adds a rule, so that a tool with a rule which the other side does not know is off there.
const Version = 5

// Action is one thing that a tool can do, as the service describes it.
type Action struct {
	Name  string          `json:"name"`
	Title string          `json:"title,omitempty"`
	Text  string          `json:"text,omitempty"`
	Input json.RawMessage `json:"input"`           // a JSON schema
	Reads bool            `json:"reads,omitempty"` // so says the service
	Kind  Group           `json:"kind,omitempty"`  // the group that this suggests
	Sum   string          `json:"sum"`             // of all that the service says of it
}

// Rule is an action with what the person chose for it.
type Rule struct {
	Action
	Group Group   `json:"group,omitempty"`
	Use   Choice  `json:"use"`
	Fresh bool    `json:"fresh,omitempty"` // new or changed since a person looked, so it is off
	Was   *Action `json:"was,omitempty"`   // of a changed one: as a person saw it last
}

// Who is an account with models. It goes by kind and name, because each computer has its own.
type Who struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Models []string `json:"models"` // full names
}

// Held says where a tool is kept.
const Held = "server"

// Tool is a service that a person added. It has no sign-in in it.
type Tool struct {
	ID        string   `json:"id"` // never used again
	Name      string   `json:"name"`
	Short     string   `json:"short"` // the first part of the names for an agent
	Address   string   `json:"address"`
	Held      string   `json:"held"`
	Issuer    string   `json:"issuer,omitempty"` // of its sign-in server
	Open      bool     `json:"open,omitempty"`   // it wants no sign-in
	Port      int      `json:"port,omitempty"`   // of the return address
	SignedOut bool     `json:"signedOut,omitempty"`
	Signed    int      `json:"signed,omitempty"` // the number of the sign-in that goes with this: another one that is locked does not count
	Old       bool     `json:"old,omitempty"`    // the access of an earlier sign-in may still be open at the service
	Doubt     bool     `json:"doubt,omitempty"`  // a renewal began and its answer is not here, so the service can have given a sign-in that nobody here knows
	Ended     bool     `json:"ended,omitempty"`  // it is signed out because signing out the old sign-in ended this one too
	Looked    bool     `json:"looked,omitempty"` // a person looked at the list of actions
	Again     bool     `json:"again,omitempty"`  // signed in again, and nobody said yet with which account
	Round     int      `json:"round"`            // of the sign-in: a yes for a session is for one round
	Since     int      `json:"since,omitempty"`  // the round in which this account at the service began: a yes of a computer is for one account
	Computers []string `json:"computers"`
	Direct    []string `json:"direct,omitempty"` // those of them where it also works outside the sandbox
	Folders   []string `json:"folders"`          // where it is on, with all in it
	Not       []string `json:"not,omitempty"`    // but not in these, with all in them
	Who       []Who    `json:"who"`
	Actions   []Rule   `json:"actions"`
	Seq       int      `json:"seq"` // of its changes by a person
	Added     int64    `json:"added"`
}

func (t *Tool) rule(action string) *Rule {
	if i := slices.IndexFunc(t.Actions, func(r Rule) bool { return r.Name == action }); i >= 0 {
		return &t.Actions[i]
	}
	return nil
}

// clone is for a change: what is in the box is never changed itself.
func (t *Tool) clone() *Tool {
	c := *t
	c.Computers, c.Direct, c.Folders, c.Not, c.Who, c.Actions = slices.Clone(t.Computers), slices.Clone(t.Direct), slices.Clone(t.Folders), slices.Clone(t.Not), slices.Clone(t.Who), slices.Clone(t.Actions)
	return &c
}

func actionOf(x *mcp.Tool) (a Action, ok bool) {
	schema, _ := x.InputSchema.(map[string]any)
	if schema == nil {
		schema = map[string]any{}
	}
	if schema["type"] == nil {
		schema["type"] = "object"
	}
	if x.Name == "" || len(x.Name) > 200 || schema["type"] != "object" {
		return a, false
	}
	a = Action{Name: x.Name, Title: x.Title, Text: x.Description, Kind: kindOf(x.Annotations)}
	var err error
	if a.Input, err = json.Marshal(schema); err != nil {
		return a, false
	}
	if m := x.Annotations; m != nil {
		a.Reads = m.ReadOnlyHint
		if a.Title == "" {
			a.Title = m.Title
		}
	}
	all, err := json.Marshal([]any{x.Name, x.Title, x.Description, schema, x.Annotations})
	a.Sum = sumOf(all)
	return a, err == nil
}

func sumOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---- The box ----

// Options says where the tools are kept. What opens the sign-ins has a folder of its own, so
// that it can stay out of a backup, or stand elsewhere.
type Options struct {
	Dir  string
	Keys string
	Way  *Way // only for tests
	Now  func() time.Time
}

// Box has all tools of one server. Without a file that it can read it has none, says so, and
// writes nothing over it.
type Box struct {
	opt    Options
	client httpClient

	mu     sync.Mutex
	broken error
	rules  rulesFile
	locked lockedFile
	sent   sentFile
	seq    int // of any change that a page can see
	desks  map[string]*desk
	tries  map[string]*try     // sign-ins that go on, by their state
	voids  map[string]bool     // calls that never came, and that are refused if they still do
	going  map[string]bool     // calls that were written down and did not end yet
	last   map[string][]Change // the last changes of each tool, the newest first
	closed bool
	pause  time.Duration      // before it connects a second time
	step   func(string) error // for tests: stops after a step of a sign-in

	all   chan struct{} // a place for each call that goes on
	works sync.WaitGroup
	life  context.Context
	end   context.CancelFunc
}

type rulesFile struct {
	Version int      `json:"version"`
	Shorts  []string `json:"shorts"` // all that were ever given
	Tools   []*Tool  `json:"tools"`

	Sessions map[string]map[string]*Switch `json:"sessions,omitempty"` // by session and tool
}

type lockedFile struct {
	Version int               `json:"version"`
	Locked  map[string][]byte `json:"locked"` // by the ID of the tool
}

type sentFile struct {
	Version int             `json:"version"`
	Calls   map[string]sent `json:"calls"` // by the ID that the app made
}

// sent is the note of a call. It stays for a day, so that the same ID never goes twice.
type sent struct {
	Tool    string `json:"tool"`
	Sum     string `json:"sum"`   // of the action
	Input   string `json:"input"` // a hash
	Session string `json:"session"`
	At      int64  `json:"at"`
	Known   bool   `json:"known,omitempty"` // the app has the outcome
}

const (
	rulesName   = "rules.json"
	lockedName  = "signins.json"
	sentName    = "sent.json"
	changesName = "changes.jsonl"
	keyName     = "user"
	keepSent    = 24 * time.Hour
)

var (
	ErrBroken  = errors.New("a file with the tools cannot be read, so there are no tools now. Workmate leaves it as it is")
	ErrNoTool  = errors.New("this tool is not there any more")
	ErrOld     = errors.New("somebody changed this tool in the meantime. Look at it again")
	ErrKeyFile = errors.New("the file with the key for the sign-ins of tools can be read by others, or is not ours, so Workmate does not use it")
)

// Open reads what is there. It never fails: a server without tools is still a server.
func Open(opt Options) *Box {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	b := &Box{opt: opt, client: newClient(opt.Way), desks: map[string]*desk{}, tries: map[string]*try{}, voids: map[string]bool{}, going: map[string]bool{}, all: make(chan struct{}, 8), pause: 300 * time.Millisecond}
	b.life, b.end = context.WithCancel(context.Background())
	for name, v := range map[string]any{rulesName: &b.rules, lockedName: &b.locked, sentName: &b.sent} {
		if err := readFile(filepath.Join(opt.Dir, name), v); err != nil {
			log.Printf("tools: %s cannot be read, so there are no tools", name)
			b.broken = ErrBroken
		}
	}
	if b.broken == nil && (b.rules.Version > Version || b.locked.Version > Version || b.sent.Version > Version) {
		log.Printf("tools: the files are of a newer version, so there are no tools")
		b.broken = ErrBroken
	}
	if b.broken != nil {
		b.rules, b.locked, b.sent = rulesFile{}, lockedFile{}, sentFile{}
	}
	if b.locked.Locked == nil {
		b.locked.Locked = map[string][]byte{}
	}
	if b.sent.Calls == nil {
		b.sent.Calls = map[string]sent{}
	}
	for _, t := range b.rules.Tools {
		if b.desks[t.ID] = newDesk(); b.rules.Version < 2 {
			t.upgrade()
		}
	}
	b.last = b.changes()
	for _, t := range b.rules.Tools {
		b.takesOver(t)
	}
	return b
}

func readFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := d.Decode(v); err != nil {
		return err
	}
	if f, ok := v.(*rulesFile); ok && slices.ContainsFunc(f.Tools, func(t *Tool) bool { return t == nil || t.ID == "" }) {
		return errors.New("a tool without a number")
	} else if ok {
		for _, list := range f.Sessions {
			maps.DeleteFunc(list, func(_ string, x *Switch) bool { return x == nil })
		}
	}
	return nil
}

func (b *Box) write(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.opt.Dir, 0o700); err != nil {
		return err
	}
	return store.WriteFile(filepath.Join(b.opt.Dir, name), data)
}

// Close cuts off calls, and waits for a sign-in that is being renewed.
func (b *Box) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.end()
	b.works.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range b.desks {
		d.drop()
	}
}

// work begins something that Close waits for.
func (b *Box) work() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.works.Add(1)
	return true
}

// Broken says why there are no tools, if a file cannot be read.
func (b *Box) Broken() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.broken
}

// Empty says whether nothing is lost with the folder.
func (b *Box) Empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.broken == nil && len(b.rules.Tools) == 0
}

// Seq is another number after each change that a page can see.
func (b *Box) Seq() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

// News gives another number for something else that a page shows with the tools.
func (b *Box) News() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
}

func (b *Box) tool(id string) *Tool { // with b.mu
	if i := slices.IndexFunc(b.rules.Tools, func(t *Tool) bool { return t.ID == id }); i >= 0 {
		return b.rules.Tools[i]
	}
	return nil
}

func (b *Box) find(id string) (*Tool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil {
		return nil, b.broken
	}
	if t := b.tool(id); t != nil {
		return t, nil
	}
	return nil, ErrNoTool
}

// put writes the rules with one tool changed, added or gone. Only then it counts.
func (b *Box) put(id string, t *Tool, shorts ...string) error { // with b.mu
	if b.broken != nil {
		return b.broken
	}
	next := slices.Clone(b.rules.Tools)
	i := slices.IndexFunc(next, func(t *Tool) bool { return t.ID == id })
	switch {
	case t == nil && i < 0:
		return ErrNoTool
	case t == nil:
		next = slices.Delete(next, i, i+1)
	case i < 0:
		next = append(next, t)
	default:
		next[i] = t
	}
	return b.keep(next, shorts...)
}

// keep writes the rules of all tools.
func (b *Box) keep(tools []*Tool, shorts ...string) error { // with b.mu
	return b.keepAll(tools, b.rules.Sessions, shorts...)
}

// keepAll writes them with the choices for sessions, as far as those go with these rules.
func (b *Box) keepAll(tools []*Tool, sessions map[string]map[string]*Switch, shorts ...string) error { // with b.mu
	find := func(list []*Tool, id string) *Tool {
		if i := slices.IndexFunc(list, func(t *Tool) bool { return t.ID == id }); i >= 0 {
			return list[i]
		}
		return nil
	}
	next := rulesFile{Version, append(slices.Clone(b.rules.Shorts), shorts...), tools, map[string]map[string]*Switch{}}
	for session, list := range sessions {
		for id, x := range list {
			if x = x.follows(find(b.rules.Tools, id), find(tools, id)); x != nil {
				if next.Sessions[session] == nil {
					next.Sessions[session] = map[string]*Switch{}
				}
				next.Sessions[session][id] = x
			}
		}
	}
	if err := b.write(rulesName, next); err != nil {
		return err
	}
	b.rules = next
	b.seq++
	return nil
}

// change changes one tool. With seen of 0 or more it is a person who saw it as it was then.
func (b *Box) change(id string, seen int, f func(*Tool) error) error {
	_, err := b.changedBy(id, By{}, seen, func(t *Tool) (string, error) { return "", f(t) })
	return err
}

// changedBy is change for a person, with what they changed in a few words.
func (b *Box) changedBy(id string, by By, seen int, f func(*Tool) (what string, err error)) (View, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil {
		return View{}, b.broken
	}
	t := b.tool(id)
	if t == nil {
		return View{}, ErrNoTool
	}
	if seen >= 0 && seen != t.Seq {
		return View{}, ErrOld
	}
	t = t.clone()
	what, err := f(t)
	if err != nil {
		return View{}, err
	}
	if seen >= 0 {
		t.Seq++
	}
	if err := b.put(id, t); err != nil {
		return View{}, err
	}
	if what != "" {
		b.tell(by, t, what)
	}
	return b.view(t), nil
}

// By is who changes something: the number and name of a computer.
type By struct{ ID, Name string }

// Change is one line of who changed what.
type Change struct {
	At   int64  `json:"at"`
	By   string `json:"by"`
	Name string `json:"computer"`
	Tool string `json:"tool"`
	Of   string `json:"name"`
	What string `json:"what"`
}

const (
	lastChanges = 5         // that a page gets of each tool
	mostChanges = 512 << 10 // bytes that are read of the list
)

// tell writes down who changed what. The change itself is there already.
func (b *Box) tell(by By, t *Tool, what string) { // with b.mu
	x := Change{b.opt.Now().UnixMilli(), by.ID, by.Name, t.ID, t.Name, what}
	b.last[t.ID] = lately(b.last[t.ID], x)
	line, _ := json.Marshal(x)
	f, err := os.OpenFile(filepath.Join(b.opt.Dir, changesName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(line, '\n'))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		log.Printf("tools: the list of changes cannot be written")
	}
}

func lately(list []Change, x Change) []Change {
	return append([]Change{x}, list[:min(len(list), lastChanges-1)]...)
}

// changes reads the end of that list. A line that is broken is passed over: it changes no rule.
func (b *Box) changes() map[string][]Change {
	out := map[string][]Change{}
	f, err := os.Open(filepath.Join(b.opt.Dir, changesName))
	if err != nil {
		return out
	}
	defer f.Close()
	if i, err := f.Stat(); err == nil && i.Size() > mostChanges {
		f.Seek(-mostChanges, io.SeekEnd)
	}
	data, _ := io.ReadAll(io.LimitReader(f, mostChanges))
	for line := range bytes.Lines(data) {
		var x Change
		if json.Unmarshal(line, &x) == nil && b.tool(x.Tool) != nil {
			out[x.Tool] = lately(out[x.Tool], x)
		}
	}
	return out
}

func newID() string {
	id := make([]byte, 16)
	rand.Read(id)
	return hex.EncodeToString(id)
}

var notShort = regexp.MustCompile(`[^a-z0-9]+`)

// short makes the first part of the names for an agent. It differs from all that there ever were.
func (b *Box) short(name string) string { // with b.mu
	s := strings.Trim(notShort.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 20 {
		s = strings.TrimRight(s[:20], "-")
	}
	if s == "" {
		s = "tool"
	}
	out := s
	for i := 2; slices.Contains(b.rules.Shorts, out); i++ {
		out = s + strconv.Itoa(i)
	}
	return out
}

// ---- The lock ----

// signIn is all that a tool needs to prove who it is. What it is for stands in it too: with
// another tool, address or sign-in server beside it nothing is sent.
type signIn struct {
	tool, address, issuer string
	client                string // the number that the sign-in server gave Workmate
	key                   Secret // of that number, if any
	how                   string // in which way that key goes
	back                  string // the return address that was registered
	token, revoke         string // where to renew and to sign out
	resource              string
	access, renewal       Secret
	until                 int64 // in ms, 0 if nobody said
	signed                int   // see Tool
}

// opened is the same on its way into the lock and out of it, and nowhere else.
type opened struct {
	Tool, Address, Issuer, Client, Key, How, Back, Token, Revoke, Resource, Access, Renewal string
	Until                                                                                   int64
	Signed                                                                                  int
}

func (s signIn) values() []Secret { return []Secret{s.access, s.renewal, s.key} }

// keys opens what locks the sign-ins. It makes a new one only for a new sign-in: what another
// one locked asks to sign in again.
func (b *Box) keys(anew bool) (*seal.Here, error) {
	file := filepath.Join(b.opt.Keys, keyName)
	here, err := seal.OpenHere(file)
	if errors.Is(err, seal.ErrNoFile) && anew {
		if err := os.MkdirAll(b.opt.Keys, 0o700); err != nil {
			return nil, err
		}
		here, err = seal.NewHere(file)
	}
	if err != nil {
		return nil, ErrKeyFile
	}
	return here, nil
}

func (b *Box) lock(s signIn) error { // with b.mu
	if b.broken != nil {
		return b.broken
	}
	here, err := b.keys(true)
	if err != nil {
		return err
	}
	in, err := json.Marshal(opened{s.tool, s.address, s.issuer, s.client, s.key.show(), s.how, s.back, s.token, s.revoke, s.resource, s.access.show(), s.renewal.show(), s.until, s.signed})
	if err != nil {
		return err
	}
	defer clear(in)
	shut, err := here.Lock(in)
	if err != nil {
		return ErrKeyFile
	}
	return b.putLocked(s.tool, shut)
}

func (b *Box) putLocked(id string, shut []byte) error { // with b.mu
	next := lockedFile{Version, map[string][]byte{}}
	for k, v := range b.locked.Locked {
		next.Locked[k] = v
	}
	if next.Locked[id] = shut; shut == nil {
		delete(next.Locked, id)
	}
	if err := b.write(lockedName, next); err != nil {
		return err
	}
	b.locked = next
	return nil
}

// unlock gives the sign-in of a tool. Whatever is wrong with it, the person signs in again.
func (b *Box) unlock(t *Tool) (signIn, error) { // with b.mu
	s, err := b.locks(t)
	if err != nil || s.issuer != t.Issuer || s.signed != t.Signed {
		return signIn{}, ErrSignIn
	}
	return s, nil
}

// locks gives what is locked for a tool, also if its rules do not go with that yet.
func (b *Box) locks(t *Tool) (s signIn, err error) { // with b.mu
	shut := b.locked.Locked[t.ID]
	if shut == nil {
		return s, ErrSignIn
	}
	here, err := b.keys(false)
	if err != nil {
		return s, ErrSignIn
	}
	in, err := here.Open(shut)
	if err != nil {
		return s, ErrSignIn
	}
	defer clear(in)
	var o opened
	if json.Unmarshal(in, &o) != nil || o.Tool != t.ID || o.Address != t.Address {
		return s, ErrSignIn
	}
	return signIn{o.Tool, o.Address, o.Issuer, o.Client, secret(o.Key), o.How, o.Back, o.Token, o.Revoke, o.Resource, secret(o.Access), secret(o.Renewal), o.Until, o.Signed}, nil
}

// ---- What a page sees ----

// The states of a tool.
const (
	Works     = "works"
	SignedOut = "signed-out"
	Away      = "away"
	Look      = "look" // it waits for a person who looks at its actions
	Same      = "same" // it waits for a person who says whether this is the same account
)

func (b *Box) state(t *Tool) string { // with b.mu
	d := b.desks[t.ID]
	switch {
	case t.SignedOut:
		return SignedOut
	case t.Again:
		return Same
	case !t.Looked:
		return Look
	case d != nil && b.opt.Now().Before(d.away):
		return Away
	}
	if !t.Open {
		if _, err := b.unlock(t); err != nil {
			return SignedOut
		}
	}
	return Works
}

// View is a tool as every device may see it: without its whole address, which can have a key in
// it, and without any sign-in.
type View struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Host      string   `json:"host"`
	At        string   `json:"at"` // a hash of the address
	State     string   `json:"state"`
	Looked    bool     `json:"looked"` // a person looked at its actions
	Port      int      `json:"port,omitempty"`
	Old       bool     `json:"old,omitempty"`   // the access of an earlier sign-in may still be open at the service
	Open      bool     `json:"open,omitempty"`  // it wants no sign-in
	Ended     bool     `json:"ended,omitempty"` // it is signed out because that ended the new sign-in too
	Computers []string `json:"computers"`
	Direct    []string `json:"direct"`
	Folders   []string `json:"folders"`
	Not       []string `json:"not"`
	Who       []Who    `json:"who"`
	Actions   []Rule   `json:"actions"`
	Seq       int      `json:"seq"`
	Round     int      `json:"round"`
	Since     int      `json:"since"`
	Last      []Change `json:"last"` // changes, the newest first
}

func (b *Box) view(t *Tool) View { // with b.mu
	v := View{ID: t.ID, Name: t.Name, At: t.at(), State: b.state(t), Looked: t.Looked, Port: t.Port, Old: t.Old, Open: t.Open, Ended: t.Ended, Computers: list(t.Computers), Direct: list(t.Direct), Folders: list(t.Folders), Not: list(t.Not), Who: list(t.Who), Actions: list(t.Actions), Seq: t.Seq, Round: t.Round, Since: t.Since, Last: list(b.last[t.ID])}
	for i := range v.Actions {
		a := &v.Actions[i]
		a.Action = a.shown()
		if a.Was != nil {
			was := a.Was.shown()
			a.Was = &was
		}
	}
	if u, err := address(t.Address); err == nil {
		v.Host = u.Host
	}
	return v
}

func (t *Tool) at() string { return sumOf([]byte(t.Address)) }

func list[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return slices.Clone(l)
}

// Views gives all tools, in the order in which they were added.
func (b *Box) Views() []View {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []View{}
	for _, t := range b.rules.Tools {
		out = append(out, b.view(t))
	}
	return out
}

// View gives one of them.
func (b *Box) View(id string) (View, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil {
		return View{}, b.broken
	}
	if t := b.tool(id); t != nil {
		return b.view(t), nil
	}
	return View{}, ErrNoTool
}
