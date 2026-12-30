package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder can also get a place in another folder. It goes by the same steps as another name; see
// rename.go. What is here comes on top of that: the folder around it is another one then, so other
// rules can count. A person sees each difference in a table before the press, and just before the
// folder goes the app makes that table once more, with all locks held.

// goal is where a person wants a folder.
type goal struct {
	path, name string
	in         string // the folder around it, if that is another one
	keep       bool   // with another one: the rules that count now, and not those of that folder
	back       string // the ID of an earlier move that this puts back
}

// crosses reports whether the folder around it is another one.
func (x shift) crosses() bool { return apartFolders(x.From, x.To) }

func apartFolders(from, to string) bool { return !sameRuled(filepath.Dir(from), filepath.Dir(to)) }

// gets says in words what the folder gets.
func (x shift) gets() string {
	if x.crosses() {
		return "another place"
	}
	return "another name"
}

// ---- The rules ----

// movingSetting is the setting of the computer for the rules of a move, with what the disk says of the
// folders written in it. So nobody waits for a disk later, or for a lock that is held.
func (a *App) movingSetting(x shift) (rights.Setting, map[string]bool) {
	cfg := a.Config()
	wide := map[string]bool{x.From: a.wide(x.From), x.To: a.wide(x.To)}
	for _, f := range cfg.Folders {
		wide[f.Path] = a.wide(f.Path)
	}
	return withWide(a.settingOf(cfg), wide), wide
}

// withWide has a setting go by that. A folder that is not in it counts as one that holds sign-ins.
func withWide(s rights.Setting, wide map[string]bool) rights.Setting {
	s.Wide = func(path string) bool { is, known := wide[path]; return is || !known }
	return s
}

// rulesAfter gives all rules as they are once the folder is at its new place, with the table of what is
// something else then. The list has none for the new place.
func (x shift) rulesAfter(list []wire.Folder, s rights.Setting) ([]wire.Folder, rights.Table, error) {
	if x.Back == "" {
		return rights.Move(list, x.From, x.To, x.Keep, s)
	}
	return rights.Back(list, x.Before, x.After, x.From, x.To, s)
}

// ruleSum tells apart two states of all that the rules of folders go by.
func ruleSum(cfg Config) string {
	b, _ := json.Marshal([]any{cfg.Folders, cfg.Mode, cfg.Chosen, cfg.Direct, cfg.Desk, cfg.Accounts})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// tableOf looks what a move does with the rules, for a person to see.
func (a *App) tableOf(x shift) (now []wire.Folder, table rights.Table, sum string, err error) {
	cfg := a.Config()
	s, _ := a.movingSetting(x)
	now, table, err = x.rulesAfter(cfg.Folders, s)
	return now, table, ruleSum(cfg), err
}

// moreThan reports whether a move to another place does something that a person did not see. The rules
// have to be the same ones too: who changed one since then looks once more.
func (x ToMove) moreThan(saw ToMove) bool {
	if x.Table == nil {
		return false
	}
	return saw.Table == nil || saw.Rules != x.Rules || saw.Keep != x.Keep || saw.Path != x.Path || saw.To != x.To || rights.Unseen(*saw.Table, *x.Table)
}

// ownRules gives the rules that a folder and those in it have themselves.
func ownRules(list []wire.Folder, path string) []wire.Folder {
	return slices.DeleteFunc(rights.Clone(list), func(f wire.Folder) bool { return !rights.Within(path, f.Path) })
}

func (x shift) others(list []wire.Folder) []wire.Folder {
	return slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return rights.Within(x.To, f.Path) })
}

// itself gives the rules that the folder has itself at its old place, or nothing.
func (x shift) itself(list []wire.Folder) *wire.Folder {
	if i := slices.IndexFunc(list, func(f wire.Folder) bool { return sameRuled(f.Path, x.From) }); i >= 0 {
		return &list[i]
	}
	return nil
}

// outside gives the list without the rules that the folder and those in it have at the old place.
func (x shift) outside(list []wire.Folder) []wire.Folder {
	return slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return rights.Within(x.From, f.Path) })
}

// own gives the folder rules of its own for a change that is about the folder itself, if it goes with the
// rules of now and has none. They are at its old place and say what counts there, so that the change is
// kept apart from what changes around it. The rules for the new place are made from them, and if the folder
// stays, so do they.
func (m *shifts) own(list []wire.Folder, path string, s rights.Setting) []wire.Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.now
	if x == nil || !x.Marked || x.There || x.set || m.ends || !x.Bare || !x.Keep || !sameRuled(path, x.From) || x.itself(list) != nil {
		return list
	}
	return rights.Own(list, x.From, withWide(s, x.Wide))
}

// takesOver goes on with a move to another place that the first app that knew those began. It did not say
// whether the folder has rules of its own. If it had none, that app kept what a person took away in the
// folder itself only in those for the new place; here that is kept apart, as own does. If this app is gone
// between the two, that is so already, and only the first is left.
func (a *App) takesOver() error {
	m := &a.moves
	x, _ := m.get()
	if !x.flat || !x.crosses() {
		return nil
	}
	list := a.Config().Folders
	bare := x.Marked && !x.There && !x.set && x.itself(list) == nil
	if rest := x.others(list); bare && !x.rules(rest) {
		s := withWide(a.setting(), x.Wide)
		had, now := rights.Find(list, x.To), rights.Find(x.placed(rest, rest, s), x.To)
		next := rights.Own(rest, x.From, s)
		if f := rights.Find(next, x.From); had != nil && now != nil && f != nil && rights.Lose(f, now, had, true) {
			if err := a.keep(func(cfg *Config) { cfg.Folders = rights.Fill(next, s) }); err != nil {
				return err
			}
		}
	}
	return m.note(func(x *shift) { x.Bare = x.Bare || bare })
}

// loses takes from the rules that own gave what the folder around the old place lost by a change. It would
// have lost that too without them, and by itself it only follows a part of it. old is the list before the
// change. If no folder is around it any more, nobody linked this one either.
func (x shift) loses(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	if !x.Bare || x.itself(now) == nil {
		return now
	}
	now = rights.Clone(now)
	f, was, up := x.itself(now), rights.Around(x.outside(old), x.From), rights.Around(x.outside(now), x.From)
	if up == nil {
		return slices.DeleteFunc(now, func(g wire.Folder) bool { return g.Path == x.From })
	} else if was == nil || !rights.Lose(f, was, up, false) {
		return now
	}
	return append(x.outside(now), ownRules(rights.Fill(now, s), x.From)...) // those in it can follow it
}

// placed keeps the rules for the new place beside those of now, and makes them from those each time. So
// what was taken away since then counts there as well, whatever it was taken from. old is the list before a
// change.
func (x shift) placed(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	rest := x.loses(x.others(old), x.others(now), s)
	next, _, err := x.rulesAfter(rest, s)
	if err != nil { // the folder around one of the places was unlinked meanwhile. Its own rules go along, and nothing to GitHub
		if x.Keep && rights.Around(rest, x.From) != nil {
			next = rights.Rename(rights.Kept(rest, x.From, s), x.From, x.To)
		} else if x.Keep { // nothing says any more what counted there, so what was kept last stays
			next = append(slices.Clone(rest), ownRules(now, x.To)...)
		} else {
			next = rights.Rename(rest, x.From, x.To)
		}
		for i := range next {
			if f := &next[i]; rights.Within(x.To, f.Path) {
				f.Local, f.LocalAround = true, false
			}
		}
	}
	return append(slices.Clone(rest), ownRules(next, x.To)...)
}

// arrived is that without the rules at the old place, for once it is there.
func (x shift) arrived(list []wire.Folder, s rights.Setting) []wire.Folder {
	return slices.DeleteFunc(x.placed(list, list, s), func(f wire.Folder) bool { return rights.Within(x.From, f.Path) })
}

// settles works out and writes down what a move to another place does with the rules and with the yeses
// of sessions, before the first of it is there. Once the rules are at the new place, that stays as it is.
func (a *App) settles(s rights.Setting) error {
	m := &a.moves
	x, _ := m.get()
	if x.set {
		return nil
	}
	list := x.without(a.Config().Folders)
	now := x.arrived(a.Config().Folders, s)
	ends := a.wakes(x, list, now, s)
	return m.note(func(x *shift) { x.Was, x.Now, x.Ends = ownRules(list, x.From), ownRules(now, x.To), ends })
}

// ---- Yeses of sessions ----

// lostYeses are the yeses that a session loses by a move, as they are called at the old place.
type lostYeses struct {
	Allow, Hosts, Uses, Reads, Places []string `json:",omitempty"`
	Out                               bool     `json:",omitempty"` // that it may leave its sandbox
	Kept                              bool     `json:",omitempty"` // answers that nobody used yet
}

func (e lostYeses) none() bool {
	return len(e.Allow)+len(e.Hosts)+len(e.Uses)+len(e.Reads)+len(e.Places) == 0 && !e.Out && !e.Kept
}

// asWas gives what is known of a session with the places of before the move, whether it followed or not.
func (x shift) asWas(w *work) *work {
	return w.rebased(func(path string) string { return rights.Rebase(x.To, x.From, path) })
}

// drops takes those off one session.
func (x shift) drops(e lostYeses, w *work) *work {
	if w == nil || e.none() {
		return w
	}
	was, y := x.asWas(w), *w
	left := func(list, old, gone []string) (out []string) {
		for i, v := range list {
			if !slices.Contains(gone, old[i]) {
				out = append(out, v)
			}
		}
		return out
	}
	y.Allow, y.Hosts, y.Uses = left(w.Allow, was.Allow, e.Allow), left(w.Hosts, was.Hosts, e.Hosts), left(w.Uses, was.Uses, e.Uses)
	y.Reads, y.Places = left(w.Reads, was.Reads, e.Reads), left(w.Places, was.Places, e.Places)
	if e.Out {
		y.Out, y.Wide = "", ""
	}
	if e.Kept {
		y.Kept = slices.DeleteFunc(slices.Clone(w.Kept), yesKept)
	}
	return &y
}

func yesKept(q agent.Kept) bool { return q.Got != nil && q.Got.OK }

// wakes finds the yeses that did nothing where a session was, and would do something after a move. They
// are asked again. It looks at every session: one elsewhere can have a yes for a place in the folder, and
// for one in a folder around it something else is in there then. list are the rules before the move, and
// now those after it.
func (a *App) wakes(x shift, list, now []wire.Folder, s rights.Setting) map[string]lostYeses {
	cfg, out, all := a.Config(), maps.Clone(x.Ends), map[string]*work{}
	if out == nil {
		out = map[string]lostYeses{}
	}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		if w != nil && w.Folder != "" {
			all[id] = x.asWas(w)
		}
	}
	a.works.mu.Unlock()
	add := func(to *[]string, what string) {
		if !slices.Contains(*to, what) {
			*to = append(*to, what)
		}
	}
	for id, w := range all {
		then := w.rebased(x.at)
		was, is := rights.Place{List: a.withOwn(list, *w), Path: w.Folder}, rights.Place{List: a.withOwn(now, *then), Path: then.Folder}
		wakes := func(account, kind string) bool { return rights.Wakes(was, is, account, kind, s) }
		e := out[id]
		for _, yes := range w.Allow {
			account, kind, _ := strings.Cut(yes, " ")
			if path, about := strings.CutPrefix(kind, kinds.Folder); about && a.letsIntoMore(was, is, *w, account, path, x.at(path)) || !about && wakes(account, kind) {
				add(&e.Allow, yes)
			}
		}
		for _, host := range w.Hosts { // for whatever account it goes on with
			if slices.ContainsFunc(cfg.Accounts, func(y agent.Account) bool {
				return wakes(y.ID, kinds.Reach+host) || netOf(was, y.ID) != wire.Asks && netOf(is, y.ID) == wire.Asks
			}) {
				add(&e.Hosts, host)
			}
		}
		for _, yes := range w.Uses {
			account, model, _ := strings.Cut(yes, " ")
			f, g := rights.Around(was.List, was.Path), rights.Around(is.List, is.Path)
			if g != nil && rights.Level(g, account, model) == wire.Asks && (f == nil || rights.Level(f, account, model) != wire.Asks) {
				add(&e.Uses, yes)
			}
		}
		for _, c := range []struct {
			from []string
			to   *[]string
		}{{w.Reads, &e.Reads}, {w.Places, &e.Places}} {
			for _, path := range c.from {
				if slices.ContainsFunc(cfg.Accounts, func(y agent.Account) bool { return x.readsMore(was.List, is.List, path, y.ID, w.Real) }) {
					add(c.to, path)
				}
			}
		}
		more := rights.More(was, is, w.Account, w.Real, s)
		e.Out = e.Out || more && w.Out+w.Wide != ""
		e.Kept = e.Kept || (more || rights.Within(x.From, w.Folder)) && slices.ContainsFunc(w.Kept, yesKept)
		if !e.none() {
			out[id] = e
		}
	}
	return out
}

func netOf(x rights.Place, account string) string {
	if f := rights.Around(x.List, x.Path); f != nil {
		return rights.Of(f, account).Net
	}
	return wire.No
}

// letsIntoMore reports whether a yes for a linked folder begins to do something: a session was refused
// there, or went on without it, and asks now. It counts for each model that a folder names.
func (a *App) letsIntoMore(was, is rights.Place, w work, account, from, to string) bool {
	f, g := rights.Find(was.List, from), rights.Find(is.List, to)
	if g == nil {
		return false
	}
	w.Account, w.Allow = account, nil
	names := append(slices.Collect(maps.Keys(g.Models[account])), w.Real, "")
	if f != nil {
		names = slices.AppendSeq(names, maps.Keys(f.Models[account]))
	}
	return slices.ContainsFunc(names, func(model string) bool {
		w.Real = model
		return slices.ContainsFunc([]bool{false, true}, func(command bool) bool {
			return a.inFolder(w, g, command) == wire.Asks && (f == nil || a.inFolder(w, f, command) != wire.Asks)
		})
	})
}

// readsMore reports whether a yes to read a place begins to open something: the folder that moves, or
// one in it. It opens all in that place, but for what the model may never read.
func (x shift) readsMore(list, now []wire.Folder, path, account, model string) bool {
	opens := func(list []wire.Folder, path, at string) bool {
		if !rights.Within(path, at) {
			return false
		}
		f := rights.Around(list, at)
		return f == nil || rights.Reach(f, account, model) != wire.No
	}
	looks := []string{x.From, path}
	for _, f := range slices.Concat(list, now) {
		looks = append(looks, rights.Rebase(x.To, x.From, f.Path))
	}
	return slices.ContainsFunc(looks, func(at string) bool {
		return rights.Within(x.From, at) && opens(now, x.at(path), x.at(at)) && !opens(list, path, at)
	})
}

// forgetsYeses drops what is only in memory of those.
func (a *App) forgetsYeses(ends map[string]lostYeses) {
	s := &a.boxes
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range ends {
		for _, host := range e.Hosts {
			delete(s.hosts, id+" "+host)
		}
	}
}

// ---- Who hears it ----

// toldAll gives what the agents were told that is closed, for each session that works directly on the
// computer, by these rules.
func (a *App) toldAll(list []wire.Folder) map[string][]string {
	all, out := map[string]work{}, map[string][]string{}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		if w != nil && w.Folder != "" && w.Place == wire.Direct {
			all[id] = *w
		}
	}
	a.works.mu.Unlock()
	for id, w := range all {
		out[id] = a.toldClosedBy(a.withOwn(list, w), w)
	}
	return out
}

// tellsClosed has the agents of sessions around the old and the new place begin anew, if something else
// is closed to them there. The next message goes on with that.
func (a *App) tellsClosed(was map[string][]string) {
	for id, now := range a.toldAll(a.Config().Folders) {
		if old, known := was[id]; known && !slices.Equal(old, now) {
			a.opt.Agent.Renew(id, "the linked folders inside this one changed; your next message goes on with that")
		}
	}
}

// ---- The new place ----

// gitAround gives the nearest repository around a folder, also around the work folder.
func gitAround(path string) string {
	for up := filepath.Dir(path); up != path; path, up = up, filepath.Dir(up) {
		if hasGit(up) && !emptyGit(up) {
			return up
		}
	}
	return ""
}

// staysInGit says why a folder cannot leave one repository or come in one. A repository goes by itself.
func staysInGit(path, to string) error {
	if hasGit(path) {
		return nil
	}
	was, is := gitAround(path), gitAround(to)
	if was == is {
		return nil
	}
	return errors.New("git keeps this folder in the repository " + cmp.Or(is, was) + " at only one of the two places, so its files would come in another repository, or leave one. Make it a repository of its own first")
}

// noPlaces says in some words why a folder cannot go in each of these other ones, for the list to choose
// from. One without a reason can still have something in the way: the look says that. What a disk does
// not tell in time has none either.
func (a *App) noPlaces(ctx context.Context, path string, in []string) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, aboutTime)
	defer cancel()
	type answer struct{ at, why string }
	next, done := make(chan string, len(in)), make(chan answer, len(in))
	for _, at := range in {
		next <- at
	}
	close(next)
	for range min(8, len(in)) { // nobody waits for one that a silent disk holds up
		go func() {
			for at := range next {
				if ctx.Err() != nil {
					return
				}
				done <- answer{at, a.noPlace(path, at)}
			}
		}()
	}
	out := map[string]string{}
	for range in {
		select {
		case x := <-done:
			if x.why != "" {
				out[x.at] = x.why
			}
		case <-ctx.Done():
			return out
		}
	}
	return out
}

func (a *App) noPlace(path, in string) string {
	switch {
	case sameRuled(in, path):
		return "the folder itself"
	case rights.Within(path, in):
		return "in the folder itself"
	case sameRuled(in, filepath.Dir(path)):
		return "it is here now"
	case rights.Around(a.Config().Folders, in) == nil:
		return "not linked"
	}
	if _, err := os.Lstat(in); errors.Is(err, fs.ErrNotExist) {
		return "not found"
	}
	to, err := a.newPlaceOf(goal{path: path, in: filepath.Clean(in), name: filepath.Base(path)})
	switch {
	case err == nil && len(a.keptAt(path, to)) > 0:
		return "Workmate still has something of this name there"
	case err == nil:
		return ""
	case errors.Is(err, errTaken):
		return "has something with this name"
	case errors.Is(err, errOtherDisk):
		return "on another disk"
	case a.anyRepoAround(in) != "":
		return "a repository, or in one"
	case staysInGit(path, to) != nil:
		return "git keeps this folder in a repository"
	case straight(in) != nil:
		return "leads elsewhere by a link"
	}
	return "not possible: " + err.Error()
}

// restsIn gives the deleted folders in a folder that have rules of their own. They are no linked folders
// now, so no table says what those rules would do in another place.
func (a *App) restsIn(path string) (out []Hurdle) {
	for _, d := range a.Config().Deleted {
		if within(path, d.Path) && len(d.Rules) > 0 {
			out = append(out, Hurdle{InWay: wire.InWay{What: wayKept}, Path: d.Path, Text: "This deleted folder has rules of its own, and it can be put back in the folder that moves. Put it back first, or remove it for good, in Settings under Deleted folders."})
		}
	}
	return out
}

// ---- Putting it back ----

// goesTo gives what it takes to put one of the moves back: the folder as it is now, and where it was.
func (c Config) goesTo(i int, path string) goal {
	w := c.Went[i]
	g := goal{path: path, name: filepath.Base(w.From), back: w.ID}
	if apartFolders(w.From, w.To) {
		g.in = filepath.Dir(w.From)
		for _, y := range c.Went[i+1:] { // that folder can be called otherwise by now
			g.in = rights.Rebase(y.From, y.To, g.in)
		}
	}
	return g
}

// undoes gives a move the rules of before and after the one that it puts back, by the places of now.
func (x *shift) undoes(list []Went) error {
	i := slices.IndexFunc(list, func(w Went) bool { return w.ID == x.Back })
	if x.Back == "" || i < 0 || !x.crosses() {
		return nil
	}
	w := list[i]
	at := func(b json.RawMessage, from, to string) (out []wire.Folder, err error) {
		if len(b) > 0 {
			err = json.Unmarshal(b, &out)
		}
		for i := range out {
			out[i].Path = rights.Rebase(from, to, out[i].Path)
		}
		return rights.Clone(out), err
	}
	var err, err2 error
	x.Before, err = at(w.Was, w.From, x.To)
	x.After, err2 = at(w.Now, w.To, x.From)
	return cmp.Or(err, err2)
}

// hadRules are the own rules of a folder at a place.
type hadRules struct {
	at   string
	list []wire.Folder
}

// sinceMoved gives the folders of an earlier setup after one of them got another place. had has the rules
// that a folder had there just before each move that is put back later: those come with it then.
func (w Went) sinceMoved(list []wire.Folder, had map[string]hadRules, s rights.Setting) []wire.Folder {
	x := shift{From: w.From, To: w.To, Keep: w.Keep}
	list = x.others(list) // what was at the new place before is not this folder
	had[w.ID] = hadRules{w.From, ownRules(list, w.From)}
	if old, known := had[w.Back]; known && w.Back != "" {
		rest := slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return rights.Within(w.From, f.Path) })
		return append(rest, rights.Rename(old.list, old.at, w.To)...)
	}
	next, _, err := rights.Move(list, w.From, w.To, w.Keep, s)
	if err != nil { // it was not linked there then, or the folder around it was not. Its own rules go along
		next = rights.Rename(list, w.From, w.To)
	}
	return next
}
