package rights

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// Rebase gives a path the place that it has after a folder went from one place to another.
// It goes by whole parts, for the paths of any system. What is not in that folder stays as
// it is.
func Rebase(from, to, path string) string {
	if !Within(from, path) {
		return path
	}
	up, _ := plain(from)
	// By the parts and not by the length: in small letters a name can be longer.
	rest, slash := path, "/"
	if !strings.HasPrefix(up, "/") || strings.HasPrefix(from, `\\`) {
		slash = `/\`
	}
	for range strings.Count(up, "/") {
		rest = rest[strings.IndexAny(rest, slash)+1:]
	}
	i := strings.IndexAny(rest, slash)
	if i < 0 {
		return to
	}
	return strings.TrimRight(to, slash) + rest[i:]
}

// Rename gives the rules of a folder, and of those in it, after it got another name in the
// same folder. All else that they say stays. Only one that was open for one repository
// closes, by itself: that yes was for the folder at that place.
func Rename(list []wire.Folder, from, to string) []wire.Folder {
	now := Clone(list)
	for _, f := range list {
		if IsOnly(&f) && Within(from, f.Path) {
			shutIn(now, f.Path)
		}
	}
	for i := range now {
		now[i].Path = Rebase(from, to, now[i].Path)
	}
	return now
}

// shutByItself reports whether a folder with rules of its own that is away from GitHub
// counts as closed by itself. Then it stays closed at a new place, always. Only one that
// was closed by nothing but the folder around it opens there.
//
// So does one that a person unlinked itself, if its rules were taken away and given back
// since: it goes by the folder around it from then on. One that was closed before
// LocalAround was there counts as closed by itself.
func shutByItself(f *wire.Folder) bool { return !f.LocalAround }

// A Row is one thing that is something else for a folder at its new place. It is written as
// the change that would do it, with To as what it is then.
type Row struct {
	wire.Change
	Was string `json:"was"`

	// Somebody can do more by it from then on; see able. Then Was is what they could do until
	// now, whatever was written there. It can be the same as To, if something else begins by it,
	// such as the same directly on the computer, or what is in Covers. A lasting yes is more also
	// where auto mode does the same: it stays.
	More bool `json:"more,omitempty"`

	// To says more than it does now. It counts in full once something else allows that: a
	// person lets the account in, links the folder again, or lets it change files or work
	// directly on the computer. So a person has to see this one too, also without More.
	Sleeps bool `json:"sleeps,omitempty"`

	// What the new place says of it, where a rule of the folder itself goes on and gives more
	// than that. Then there is a row also if nothing changes.
	Place string `json:"place,omitempty"`

	Unknown bool `json:"unknown,omitempty"` // about a model of the account of which nobody knows the name
	Later   bool `json:"later,omitempty"`   // about an account that comes later, so without an Account

	// With Local: the folder is away from GitHub and the one around it then is not, so a
	// person can link it again there. Then there is a row also if it was away from it before.
	Linkable bool `json:"linkable,omitempty"`

	// With Auto: what auto mode does at GitHub from then on without a question, such as issues
	// and pulls. The words are those of package kinds.
	Covers []string `json:"covers,omitempty"`

	// What the row says, in words for a person. Only where What and To do not say it: whether a
	// session can begin, what it has of a repository, what a person allowed since a move that is put
	// back, and where the folder has less then than the one around it, though no rule says so. Of
	// what was allowed since, Was can be what it was before the move; see withSince.
	Text string `json:"text,omitempty"`
}

// A Table is what a person sees before a folder moves. Counts is all that somebody can do then
// in each folder of it, also where that stays the same, for Unseen.
type Table struct {
	Rows   []Row   `json:"rows"`
	Counts []Count `json:"counts"`
}

// A Count is what a model of an account can do in a folder; see able. A model without a name is
// one of which nobody knows it. Each account also has a Count for a model that comes later,
// under the name in later, and there is one with Later for an account that comes later. One
// without an account is about the folder itself: what is open there, also if nobody works in it.
type Count struct {
	Folder  string            `json:"folder"`
	Account string            `json:"account,omitempty"`
	Model   string            `json:"model,omitempty"`
	Later   bool              `json:"later,omitempty"`
	Can     map[string]string `json:"can,omitempty"`
}

// Reads is the What of a row about an own model: whether it reads the folder without a
// question from a folder around it. It does so too where it asks and nobody set that. With
// Later it is an own model that comes later. With a Repo, a row about Push is about the copy
// that a session gets of that repository.
//
// Hub is the What of a row about commands directly on the computer that use GitHub: whether
// they are refused, ask or go on. That goes by the folder, and by each repository of which a
// session gets a copy. Merge is that of a row about merging a pull request in a repository.
// One that was unlinked by itself is in no list any more, so of that the Repo is only the name
// of its clone. Both have a row if it was refused and is not any more, or the other way round,
// and nothing else says that.
//
// Begin is the What of a row about whether a session can begin at all, and Boxed of one about the
// sandbox alone, where that is on at both places. The model has to be allowed to work there, and
// that has a row of its own. But no session begins if each repository of which it would get a copy
// is closed to the model, and none in the sandbox if a part of one is. Whole is the What of a row
// about the copy of a repository: whether the session may use all of it, or a folder in it stays
// closed.
//
// With an Account, a row about Direct, VPN or merging is about one that could not do that
// until now, where the folder itself stays the same. A model that may not work in the folder
// has a row that says so, and none about the rights there.
const (
	Reads = "read"
	Hub   = "github"
	Merge = "merge"
	Begin = "begin"
	Boxed = "begin in the sandbox"
	Whole = "all of the copy"
)

// Move gives the rules after a folder got a place in another linked folder, and what is
// something else there, for the folder and for each one in it with rules of its own. It does
// not do anything. The list has to be one of Fill.
//
// What a person set in a folder goes along as it is. The rest follows the new place, or with
// keep the folder gets rules of its own that say what counted until now. Nothing goes to
// GitHub from an unlinked place, and what was open for one repository closes.
//
// Fill gives a folder no models, no choice about the VPN and no lasting yeses, so those of a
// folder with rules of its own are its own, as when the rules around it change. Where that is
// more than the new place gives, Row.Place says so.
func Move(list []wire.Folder, from, to string, keep bool, s Setting) (now []wire.Folder, t Table, err error) {
	in := func(f wire.Folder) bool { return Within(from, f.Path) }
	rest := slices.DeleteFunc(slices.Clone(list), in)
	up, place := Around(rest, from), Around(rest, to)
	own := slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && Within(f.Path, from) })
	switch {
	case up == nil && !own:
		return nil, t, errors.New("this folder is not linked: " + from)
	case Within(from, to) && !Within(to, from):
		return nil, t, errors.New("a folder cannot go into itself")
	case place == nil:
		return nil, t, errors.New("the new place is not in a linked folder: " + to)
	case slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && f.Root }):
		return nil, t, errors.New("the work folder stays where it is")
	case slices.ContainsFunc(rest, func(f wire.Folder) bool { return Within(to, f.Path) }):
		return nil, t, errors.New("there are rules for the new place already: " + to)
	}

	old := Clone(list)
	if keep {
		if !own {
			f := Clone([]wire.Folder{*up})[0]
			f.Path, f.Root, f.LocalAround, f.Repos, f.Set = from, false, up.Local && up.OnlyFor == "", nil, nil
			delete(f.Always, "") // that counts in every folder already
			old = append(old, f)
		}
		hold(old, from, s)
	}
	now = Rename(old, from, to)
	if !keep {
		follows(old, now, from, place, s, nil)
	}
	// Being open for one repository never comes along, also not from the folder around it. So
	// a folder without rules of its own gets them, and closes.
	shuts := !own && !keep && (up.OnlyFor != "" || IsOnly(place))
	for _, f := range inward(now) {
		switch {
		case !Within(to, f.Path) || shuts:
		case Held(place):
			if !f.Local {
				f.Local, f.LocalAround = true, f.OnlyFor == "" // see shutIn
			}
		case keep:
			f.LocalAround = false // the place would let it go, and a person keeps it here
		case f.Local && f.OnlyFor == "" && !shutByItself(f) && !Held(Outer(now, f.Path)):
			f.Local, f.LocalAround = false, false
			for id := range f.Always { // nobody was asked about those here
				f.Always[id] = slices.DeleteFunc(f.Always[id], sleeps)
			}
		}
	}
	if !shuts {
		now = Fill(now, s)
	} else {
		now = Shut(now, to, s)
		f := Find(now, to)
		f.OnlyFor = cmp.Or(up.OnlyFor, f.OnlyFor)
	}

	d := newDiffer(list, now, s)
	if !keep {
		d.place = Around(d.now, place.Path)
	}
	if !own {
		d.folder(from, to, Around(d.old, from), Around(d.now, to))
	}
	at := []int{} // Rename and Fill leave the order as it is
	for i := range list {
		if in(list[i]) {
			at = append(at, i)
		}
	}
	slices.SortStableFunc(at, func(i, j int) int { return strings.Compare(now[i].Path, now[j].Path) })
	for _, i := range at {
		// Of two rules for one folder, in other capitals, only one counts.
		if f := &d.now[i]; Around(d.now, f.Path) == f {
			d.folder(list[i].Path, f.Path, &d.old[i], f)
		}
	}
	return now, Table{append([]Row{}, d.rows...), d.counts}, nil
}

// outside reports whether something in a folder does not come from that folder or from one
// around it that moves along, and gives where it does come from, if a person set it at all.
func outside(list []wire.Folder, f *wire.Folder, from, account, what string) (src *wire.Folder, yes bool) {
	src = RuleOf(list, f, account, what)
	return src, src == nil || !Within(from, src.Path)
}

// hold makes all that counts in a folder that moves, and in those in it, a rule of its own.
func hold(list []wire.Folder, from string, s Setting) {
	for _, f := range slices.Backward(inward(list)) { // the inner ones first: they look at the outer ones
		if !Within(from, f.Path) {
			continue
		}
		for id := range s.Accounts {
			if _, in := f.Who[id]; !in {
				delete(f.Models, id) // without a rule for the account those do not count
			}
			for _, what := range marks {
				if _, yes := outside(list, f, from, id, what); yes {
					set(f, id, what, level(f, id, what))
					mark(f, id, what)
				}
			}
			f.Who[id] = tidy(f.Who[id])
		}
		if _, yes := outside(list, f, from, "", wire.Place); yes {
			markPlace(f)
		}
		if src, yes := outside(list, f, from, "", wire.Others); yes && src != nil {
			mark(f, "", wire.Others)
		}
	}
}

// follows gives the folders that moved what the new place has, where they had it from the
// folders around the old one. Fill does not do all of that before a person confirmed the
// setting. Which models a yes is for goes with that yes, unless it was given here.
//
// before are those of old that have what they had at the new place already, because they go
// back there. Where no rule says something there, that stays as it is.
func follows(old, now []wire.Folder, from string, place *wire.Folder, s Setting, before map[string]bool) {
	up := Around(slices.DeleteFunc(slices.Clone(old), func(f wire.Folder) bool { return Within(from, f.Path) }), from)
	comes := func(f *wire.Folder, account, what string) bool {
		src, yes := outside(old, f, from, account, what)
		return yes && (src != nil || RuleOf(now, place, account, what) != nil)
	}
	for i := range old {
		was, f := &old[i], &now[i]
		if !Within(from, was.Path) {
			continue
		}
		stays := func(account, what string) bool {
			return before[was.Path] && RuleOf(now, place, account, what) == nil
		}
		if comes(was, "", wire.Place) && !stays("", wire.Place) {
			f.Sandbox, f.Direct = place.Sandbox, place.Direct
		}
		for id := range s.Accounts {
			for _, what := range marks { // auto is the last, because it goes by the others
				if !comes(was, id, what) || stays(id, what) {
					continue
				}
				to := level(place, id, what)
				if what == wire.Auto && asks(f, id) {
					to = wire.No
				}
				set(f, id, what, to)
				f.Who[id] = tidy(f.Who[id])
				if what != wire.Who {
					continue
				}
				if before[was.Path] { // it has the models of before the move; those around it do not change them either
					continue
				}
				if had := f.Known[id]; len(had) == 0 || up != nil && slices.Equal(had, up.Known[id]) {
					if delete(f.Known, id); len(place.Known[id]) > 0 {
						if f.Known == nil {
							f.Known = map[string][]string{}
						}
						f.Known[id] = slices.Clone(place.Known[id])
					}
				}
			}
		}
	}
}

// gains reports whether a level is more than another one.
func gains(was, now string) bool { return Least(was, now) != now }

// falls reports whether a level is less than another one. What is not a level counts as no.
func falls(was, now string) bool { return Least(was, now) != Least(was, was) }

// comes is an account that comes later. It is in the lists that a differ looks at, to know
// what it would get.
const comes = "\x00later"

// A differ writes the table: what is something else in the folders that moved.
type differ struct {
	old, now []wire.Folder
	place    *wire.Folder // the folder around the new place, if they follow it; none with keep
	accounts map[string]bool
	first    bool // see able
	rows     []Row
	counts   []Count

	had, has map[string]map[string]can // in the folder that it looks at, for each account and model
}

func newDiffer(old, now []wire.Folder, s Setting) differ {
	more := s
	if more.Accounts = maps.Clone(s.Accounts); more.Accounts == nil {
		more.Accounts = map[string]bool{}
	}
	more.Accounts[comes] = false
	return differ{old: Fill(old, more), now: Fill(now, more), accounts: s.Accounts, first: s.asks()}
}

// asks reports whether agents ask first on this computer; see able.
func (s Setting) asks() bool { return s.Mode != wire.ModeAuto && s.Mode != wire.ModeSandbox }

// add writes a row, if there is something to say.
func (d *differ) add(r Row) {
	if r.Was != r.To || r.More || r.Place != "" || r.Linkable {
		d.put(r)
	}
}

func (d *differ) put(r Row) {
	if r.Account == comes {
		r.Account, r.Later = "", true
	}
	d.rows = append(d.rows, r)
}

// more gives what the new place says, if the folder has more than that.
func (d *differ) more(is string, says func(place *wire.Folder) string) string {
	if d.place != nil {
		if x := says(d.place); gains(x, is) {
			return x
		}
	}
	return ""
}

// atGitHub are the kinds that do nothing in a folder away from GitHub, and that auto mode
// covers in one that is not.
var atGitHub = []string{kinds.Issues, kinds.Pulls, kinds.Comments, kinds.Labels, kinds.People}

// A can is what somebody can do in a folder: the level of each thing, under the words of the
// row that says it, and of each part of it. The part without a name is the thing itself.
// What is not in it, they cannot do.
type can map[string]map[string]string

func (c can) put(thing, part, level string) {
	if level == wire.No {
		return
	} else if c[thing] == nil {
		c[thing] = map[string]string{}
	}
	c[thing][part] = level
}

func (c can) level(thing string) string { return cmp.Or(c[thing][""], wire.No) }

// The parts of a thing.
const (
	directly = "directly"    // on the computer
	allOfIt  = "all of it"   // directly in a folder that is no repository itself: that works in all of it, or in copies
	some     = "anywhere"    // there or in the sandbox
	commands = "commands"    // of that kind, wherever they run
	boxed    = "sandbox"     // the same in the sandbox
	atHub    = "github"      // for auto mode; with a name of a repository behind it, in a copy of that one
	reading  = "reads there" // at GitHub with a command directly on the computer, which pushing has no say in; with a name as above
	naming   = "named"       // for a repository: a command directly on the computer can change issues and more there
	sending  = "tool"        // the tool for pushing, which auto mode lets go on where nobody set that it asks
	ofCopy   = "copy"        // for a repository of which the session gets a copy
	ofLinked = "linked"      // directly on the computer, in a session with copies: all of those are linked too
	ofFolder = "folder"      // files of the folder itself, which come back from the sandbox if a session has no copies
	commits  = "commits"     // that the session makes in a copy, which come to the branch of the repository
	beside   = "beside"      // for a session in another folder, which merges here wherever those of this one run
	asRepo   = "itself"      // for a session in a folder that is a repository, so without copies of others
	ofOwn    = "local model" // for an account that comes later, if that is one
	fetched  = "fetched"     // for a repository of which the files are gone here: it comes from GitHub again
	byKind   = "by kind"     // a command that goes by its kind alone: auto mode looks at what it does too
)

// thing gives the words of a row under which able has what it says. In the name of a
// repository capitals say nothing.
func thing(c wire.Change) string {
	if strings.HasPrefix(c.Allow, kinds.Land) {
		c.Allow = strings.ToLower(c.Allow)
	}
	return strings.TrimSpace(c.What + " " + strings.ToLower(c.Repo) + c.Allow)
}

// able gives all that a model of an account can do in a folder: without a question, only after
// one, or not at all. It goes by what the app decides, in decide, mayReach, mayPush, gitHub and
// mergesIn. This is the one place for that: what is more here than before has a row that says
// so, whatever it comes from. So a right, or a kind of lasting yes, that is new in the app has
// to come in here too.
//
// F has the rules that count at that path. The repositories are those of which a session may
// get a copy, lands those where merging was approved for good, and merged all those to look at
// for merging.
//
// A folder that is a repository itself has no copies, and the list does not say which one is.
// So what copies change is a part of its own, beside what the folder says. With first agents ask
// first on this computer.
func able(list []wire.Folder, path string, f *wire.Folder, account, model string, own, first bool, repos, lands, merged []string) can {
	c, no, yes := can{}, wire.No, wire.Yes
	c.put(Reads, "", yesNo(own && readsIn(list, path, f, account, model)))
	if Reach(f, account, model) == no || !f.Sandbox && !f.Direct {
		return c
	}
	c.put(wire.Who, "", Reach(f, account, model))
	c.put(wire.Direct, "", yesNo(f.Direct))
	c.put(wire.VPN, "", yesNo(f.NoVPN && f.Sandbox)) // there is none without the sandbox

	// Commands and pushing never get more than changing files. Directly on the computer each
	// command asks, unless they go on there.
	right := func(what string) string { l := level(f, account, what); return Least(l, l) } // what is not a level counts as no
	write, net, desk := right(wire.Write), right(wire.Net), no
	run, push := Least(right(wire.Run), write), Least(right(wire.Push), write)
	goes, free := GoesOn(f, account), f.Direct && Free(f, account)
	if f.Local {
		push = no
	}
	if f.Direct {
		desk = right(wire.Desk)
	}
	c.put(wire.Write, "", write)
	c.put(wire.Net, "", net)
	c.put(wire.Push, "", push)
	c.put(wire.Desk, "", desk)
	if f.Sandbox || free {
		c.put(wire.Run, "", run)
	} else {
		c.put(wire.Run, "", Least(run, wire.Asks))
	}

	// Auto mode by itself remembers things, and more. The rest of what it does without a question
	// goes by the rights, and none of them asks then.
	c.put(wire.Auto, "", yesNo(goes))
	c.put(wire.Auto, wire.Net, yesNo(goes && net == yes))
	c.put(wire.Auto, directly, yesNo(free))
	hub := func(to string) bool { return f.Sandbox && run != no && to != no } // only its commands go there
	out := f.Direct && run != no && !f.Local                                  // directly on the computer, wherever they go
	all := out && !keepsAway(list, path, account, model)                      // the same with the copies of a session
	c.put(wire.Auto, atHub, yesNo(goes && hub(push) || free && out && push != no))
	c.put(wire.Auto, atHub+" anywhere", yesNo(free && out && push != no))
	c.put(wire.Auto, reading, yesNo(free && out))
	if free && all {
		c.put(Hub, "", yes)
	} else if all {
		c.put(Hub, "", wire.Asks)
	}
	copies, copied, from := map[string]string{}, false, ReposFor(list, path, account, model) // what may go to GitHub from each
	for _, r := range repos {
		to, set, got := pushes(list, path, account, model, r)
		r = strings.ToLower(r)
		copies[r], copied = to, copied || got
		c.put(wire.Repo+" "+r, "", yesNo(got))
		c.put(wire.Push+" "+r, "", to)
		c.put(wire.Push+" "+r, commands, yesNo(all && to != no || hub(to)))
		c.put(wire.Repo+" "+r, commits, yesNo(got && run != no && (f.Direct || Least(Of(from, account).Write, yes) != no)))
		there := to // directly on the computer a command can name a repository without a copy of it
		if !got {
			there = push
		}
		c.put(wire.Auto, atHub+" "+r, yesNo(goes && !set && (hub(to) || free && all && there != no)))
		c.put(wire.Auto, reading+" "+r, yesNo(free && all))
		c.put(wire.Repo+" "+r, naming, yesNo(all && there != no))
		if c.put(wire.Push+" "+r, sending, to); goes && to != no && !set {
			c.put(wire.Push+" "+r, sending, yes)
		}
	}
	// Before the first message the app makes the copies, and that can refuse the start: without any of
	// them, and in the sandbox also if a folder in one is closed to the model. Directly on the computer
	// that folder stays closed in the copy.
	hides := map[string]bool{"": own}
	if account == comes { // it can be an own model, which reads more, or another one
		hides = map[string]bool{"": false, ", " + ofOwn: true}
	}
	for suffix, own := range hides {
		put := func(thing, part string, is bool) { c.put(thing, strings.TrimPrefix(part+suffix, ", "), yesNo(is)) }
		starts, boxes := from == nil || copied, from == nil || copied
		if from != nil {
			for _, r := range from.Repos {
				if clone := cloneIn(from.Path, r); LetsClone(list, clone, path, account, model) {
					open := !hidesIn(list, clone, account, model, own)
					boxes = boxes && open
					put(Whole+" "+strings.ToLower(r), "", open)
					c.put(wire.Repo+" "+strings.ToLower(r), fetched, yesNo(!Local(list, from.Path) && !Local(list, clone)))
				}
			}
		}
		none := !hidesIn(list, path, account, model, own)
		put(Begin, "", starts && f.Direct || boxes && f.Sandbox)
		put(Begin, asRepo, f.Direct || none)
		put(Boxed, "", boxes && f.Sandbox)
		put(Boxed, asRepo, none && f.Sandbox)
	}

	back := f.Sandbox && write != no && !copied
	if f.Direct {
		c.put(wire.Write, ofFolder, write)
	} else if back {
		c.put(wire.Write, ofFolder, Least(write, wire.Asks))
	}
	c.put(wire.Auto, ofFolder, yesNo(goes && (back || f.Direct && write != no)))

	// Auto mode also looks at what a command does, and asks about some. So does the sandbox where that
	// is on, or all that comes near it; see holds in the app.
	looks := free || !first || f.Direct && slices.Contains(f.Always[account], kinds.Any) &&
		!slices.ContainsFunc([]string{wire.Write, wire.Run, wire.Net, wire.Push}, func(what string) bool { return right(what) != yes })
	c.put(wire.Run, byKind, yesNo(f.Sandbox && run == yes && !looks))

	// Directly on the computer an approved command still asks in a folder with one in it that the
	// model may not simply read, unless the session works in copies; see nearby in the app.
	whole := copied || !hidesIn(list, path, account, model, own)

	// A lasting yes does something if what it is about can be done at all.
	for _, k := range f.Always[account] {
		about := func(kinds ...string) bool {
			return slices.ContainsFunc(kinds, func(p string) bool { return strings.HasPrefix(k, p) })
		}
		does := func(part string, is bool) { c.put(wire.Always+" "+k, part, yesNo(is)) }
		switch {
		case k == kinds.Auto:
		case k == kinds.Any: // where commands go on, those that delete do too
			does("", free)
		case about(kinds.Run):
			// A repository itself has a copy for the session. In another folder it works in all of that, or
			// in copies of its repositories.
			there, itself, elsewhere := sleeps(k), out, out && whole
			if copied {
				elsewhere = all
			}
			if !there {
				itself = f.Direct && run != no
				elsewhere = itself && whole
			}
			box := f.Sandbox && run != no && !there
			does("", itself || box || hub(push))
			does(directly, itself)
			does(allOfIt, elsewhere)
			does(some, elsewhere || box)
			if !there {
				does(directly+", "+byKind, itself && !free)
				does(allOfIt+", "+byKind, elsewhere && !free)
				does(some+", "+byKind, elsewhere && !free || box && !looks)
			}
			for r, to := range copies {
				does(ofCopy+" "+r, there && hub(to))
			}
		case about(atGitHub...): // for commands in the sandbox
			does("", hub(push))
			does(ofCopy, hub(cmp.Or(copies[strings.ToLower(k[strings.Index(k, " ")+1:])], no)))
		case k == kinds.Search || about(kinds.Site): // each place has a part, so that each has a row
			does("", net != no)
			does(commands, net != no && run != no)
			does(boxed, net != no && run != no && f.Sandbox)
			does(directly, net != no && run != no && f.Direct && k != kinds.Search)
			does(allOfIt, net != no && run != no && f.Direct && whole && k != kinds.Search)
		case about(kinds.Reach):
			does("", net != no && run != no && f.Sandbox)
		case k == kinds.Write:
			does("", write != no)
			does(directly, write != no && f.Direct)
		case k == kinds.Back:
			does("", back)
		default: // a tool of a connected service, and what a later version brings
			does("", true)
		}
	}
	for _, r := range lands {
		k := wire.Always + " " + kinds.Land + strings.ToLower(r)
		c.put(k, "", yesNo(free && push == yes))
		c.put(k, ofLinked, yesNo(free && push == yes && all))
		l := merges(list, path, account, model, r)
		c.put(k, ofCopy, yesNo(free && l == yes))
		c.put(k, beside, yesNo(Free(f, account) && l == yes))
	}
	// Merging asks, but for what was approved for good. Here a no is written too: a repository
	// that is not in it goes by the one without a name; see newCount.
	for _, r := range append([]string{""}, merged...) {
		l := merges(list, path, account, model, r)
		if !free || !holds(lands, r) {
			l = Least(l, wire.Asks)
		}
		c[thing(wire.Change{What: Merge, Repo: r})] = map[string]string{"": l}
	}
	return c
}

// gets gives what somebody can do of a thing, before and now, and the parts of which that is more.
func (d *differ) gets(c wire.Change, model string) (had, has string, more []string) {
	a, b, k := d.had[c.Account][model], d.has[c.Account][model], thing(c)
	for part, l := range b[k] {
		if part == ofFolder && k == wire.Write && gains(a.level(wire.Direct), b.level(wire.Direct)) {
			continue // the row of the folder says that
		}
		if gains(cmp.Or(a[k][part], wire.No), l) {
			more = append(more, part)
		}
	}
	return a.level(k), b.level(k), more
}

// folder writes the rows for one folder, with was and f as the rules that counted there and
// that count now. More goes by what somebody can do then; see able. So it is narrower than
// Wider where nobody gets anything, and wider where something that was written there begins to
// count.
func (d *differ) folder(from, to string, was, f *wire.Folder) {
	ids := map[string]bool{}
	for _, x := range []*wire.Folder{was, f} {
		for id := range x.Who {
			ids[id] = false
		}
		for id := range x.Always {
			ids[id] = false
		}
	}
	maps.Copy(ids, d.accounts)
	delete(ids, "")
	delete(ids, comes)
	sorted := append(slices.Sorted(maps.Keys(ids)), comes)
	ids[comes] = true // it can be an own model

	// What was approved for good about the main branch counts in every folder that can push.
	lands := []string{}
	for _, g := range d.now {
		for _, k := range g.Always[""] {
			if repo, ok := strings.CutPrefix(k, kinds.Land); ok && !holds(lands, repo) {
				lands = append(lands, repo)
			}
		}
	}
	repos := []string{}
	for _, r := range slices.Concat(gives(d.old, from), gives(d.now, to)) {
		if !holds(repos, r) {
			repos = append(repos, r)
		}
	}
	merged := d.merged(from, to, lands)
	d.had, d.has = map[string]map[string]can{}, map[string]map[string]can{}
	some := false // whether anybody can work here
	for _, id := range sorted {
		d.had[id], d.has[id] = map[string]can{}, map[string]can{}
		for _, m := range d.models(id) {
			d.had[id][m] = able(d.old, from, was, id, m, ids[id], d.first, repos, lands, merged)
			d.has[id][m] = able(d.now, to, f, id, m, ids[id], d.first, repos, lands, merged)
			some = some || d.has[id][m].level(wire.Who) != wire.No
			d.count(to, id, m, d.has[id][m])
		}
	}

	itself := can{}
	itself.put(wire.Direct, "", yesNo(f.Direct))
	for what, off := range map[string]bool{wire.Local: !f.Local, wire.Sandbox: !f.Sandbox, wire.VPN: f.NoVPN, wire.Others: RuleOf(d.now, f, "", wire.Others) == nil} {
		itself.put(what, "off", yesNo(off))
	}
	d.count(to, "", "", itself)

	opens := was.Local && !f.Local
	repo := ""
	if was.OnlyFor != "" && !was.Local {
		repo = was.OnlyFor
	}
	d.add(Row{Change: wire.Change{Folder: to, What: wire.Local, Repo: repo, To: yesNo(f.Local)}, Was: yesNo(was.Local),
		More: opens || loosens(*was, *f), Linkable: f.Local && !Held(Outer(d.now, to))})
	if opens {
		for _, repo := range lands {
			c := wire.Change{Folder: to, What: wire.Always, Allow: kinds.Land + repo, To: wire.Yes}
			more := slices.ContainsFunc(sorted, func(id string) bool {
				return slices.ContainsFunc(d.models(id), func(m string) bool {
					c := c
					c.Account = id
					_, _, more := d.gets(c, m)
					return len(more) > 0
				})
			})
			d.add(Row{Change: c, Was: wire.No, More: more, Sleeps: !more})
		}
	}
	// A wall that is off, as it is written and as it counts. The sandbox and the VPN are more
	// if they are off.
	wall := func(what string, a, b, had, has, there bool, say func(bool) string) {
		r := Row{Change: wire.Change{Folder: to, What: what, To: say(b)}, Was: say(a), More: some && has && !had, Sleeps: b && !(some && has)}
		if r.More {
			r.Was = say(false)
		}
		if d.place != nil && b && !there {
			r.Place = say(false)
		}
		d.add(r)
	}
	on := func(off bool) string { return yesNo(!off) }
	p := cmp.Or(d.place, f)
	wall(wire.Sandbox, !was.Sandbox, !f.Sandbox, !was.Sandbox, !f.Sandbox, !p.Sandbox, on)
	wall(wire.Direct, was.Direct, f.Direct, was.Direct, f.Direct, p.Direct, yesNo)
	around, goes := was.NoVPN && was.Sandbox, f.NoVPN && f.Sandbox // as in able
	wall(wire.VPN, was.NoVPN, f.NoVPN, around, goes, p.NoVPN, on)
	a, b := RuleOf(d.old, was, "", wire.Others) != nil, RuleOf(d.now, f, "", wire.Others) != nil
	d.add(Row{Change: wire.Change{Folder: to, What: wire.Others, To: yesNo(b)}, Was: yesNo(a), More: a && !b})

	for _, id := range sorted {
		c := wire.Change{Folder: to, Account: id}
		if id != comes { // the row about Others says that
			c.What = wire.Who
			d.perModel(c, func(m string) one {
				x := d.one(c, m, was, f, func(g *wire.Folder) string { return Reach(g, id, m) })
				x.gone = false // that is what this row says
				return x
			})
		}
		d.begins(to, was, f, id)
		if ids[id] {
			d.reads(to, was, f, id)
		}
		if was.Direct && f.Direct { // else the row of the folder says it
			c.What = wire.Direct
			d.right(c, was, f, func(*wire.Folder) string { return wire.Yes })
		}
		if around && goes {
			c.What = wire.VPN
			d.perModel(c, func(m string) one {
				_, _, more := d.gets(c, m)
				return one{was: yesNo(len(more) > 0), now: wire.No, more: len(more) > 0, gone: Reach(f, id, m) == wire.No}
			})
		}
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
			c.What = what
			d.right(c, was, f, func(g *wire.Folder) string { l := level(g, id, what); return Least(l, l) }) // what is not a level counts as no
		}
		c.What = wire.Auto
		d.right(c, was, f, func(g *wire.Folder) string { return auto(g, id) })
		// These two have a row where it was refused or is from now on, and no row says so by itself:
		// the one of the folder, of commands or of pushing, or one about also.
		turns := func(c wire.Change, by string, also ...string) {
			d.perModel(c, func(m string) one {
				had, has, more := d.gets(c, m)
				same := func(r string) bool {
					c := c
					c.Repo = r
					a, b, _ := d.gets(c, m)
					return (a == wire.No) == (had == wire.No) && (b == wire.No) == (has == wire.No)
				}
				none := (had == wire.No) == (has == wire.No) || slices.ContainsFunc(also, same) ||
					d.had[id][m].level(by) == wire.No || d.has[id][m].level(by) == wire.No
				return one{was: had, now: has, more: len(more) > 0, none: none, gone: Reach(f, id, m) == wire.No}
			})
		}
		if was.Direct && f.Direct && !was.Local && !f.Local {
			turns(wire.Change{Folder: to, Account: id, What: Hub}, wire.Run)
		}
		c.What = wire.Always
		for _, k := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.Always[id], f.Always[id])))) {
			if k != kinds.Auto {
				c.Allow = k
				d.perModel(c, func(m string) one {
					x := d.one(c, m, was, f, func(g *wire.Folder) string { return yesNo(slices.Contains(g.Always[id], k)) })
					if x.place != "" && kinds.ByAuto(k) && GoesOn(d.place, id) {
						x.place = "" // auto mode there lets the same thing go on
					}
					return x
				})
			}
		}
		if !opens { // else the row of the folder says it
			for _, repo := range lands {
				c.Allow = kinds.Land + repo
				d.perModel(c, func(m string) one {
					had, has, more := d.gets(c, m)
					return one{was: had, now: wire.Yes, more: len(more) > 0, sleeps: has == wire.No && len(more) == 0, none: len(more) == 0, gone: Reach(f, id, m) == wire.No}
				})
			}
		}
		d.copies(to, id, repos)
		for _, r := range merged {
			also := []string{} // the name of a clone says nothing new beside its repository
			for _, x := range merged {
				if i := strings.IndexByte(x, '/'); i >= 0 && strings.EqualFold(x[i+1:], r) {
					also = append(also, x)
				}
			}
			turns(wire.Change{Folder: to, Account: id, What: Merge, Repo: r}, wire.Push, also...)
		}
	}
}

// merged gives the repositories to look at for merging: each one that a folder has, those where
// it was approved for good, and by the name of its clone each one that was unlinked by itself in
// a folder around one of the two places.
func (d *differ) merged(from, to string, lands []string) []string {
	out := slices.Clone(lands)
	add := func(r string) {
		if r != "" && !holds(out, r) {
			out = append(out, r)
		}
	}
	for _, x := range []struct {
		list []wire.Folder
		path string
	}{{d.old, from}, {d.now, to}} {
		for _, f := range x.list {
			for _, r := range f.Repos {
				add(r)
			}
			if !Within(f.Path, x.path) {
				continue
			}
			for _, g := range x.list {
				name := g.Path[strings.LastIndexAny(g.Path, `/\`)+1:]
				if g.Local && small(cloneIn(f.Path, name)) == small(g.Path) {
					add(name)
				}
			}
		}
	}
	return out
}

// count keeps what somebody can do, in one list.
func (d *differ) count(folder, account, model string, c can) {
	x := Count{Folder: folder, Account: account, Model: model, Can: map[string]string{}}
	if account == comes {
		x.Account, x.Later = "", true
	}
	for thing, parts := range c {
		for part, l := range parts {
			if part != "" {
				part = ", " + part
			}
			x.Can[thing+part] = l
		}
	}
	d.counts = append(d.counts, x)
}

// one is how something is for one model: before, now, and at the new place if that says less.
type one struct {
	was, now, place string
	more, sleeps    bool
	covers          bool // see Row.Covers
	say             bool // it has a row, whatever is in it
	none            bool // another row says it already
	gone            bool // the model may not work there, so it has no row
	text            string
}

func (x one) says() bool { return !x.none && (x.was != x.now || x.more || x.place != "" || x.say) }

func (x one) same(y one) bool {
	return x.was == y.was && x.now == y.now && x.more == y.more && x.sleeps == y.sleeps && x.covers == y.covers && x.place == y.place && x.text == y.text
}

// right writes the rows of an account about one right, with what it says in a folder.
func (d *differ) right(c wire.Change, was, f *wire.Folder, says func(*wire.Folder) string) {
	d.perModel(c, func(m string) one { return d.one(c, m, was, f, says) })
}

func (d *differ) one(c wire.Change, model string, was, f *wire.Folder, says func(*wire.Folder) string) one {
	had, has, more := d.gets(c, model)
	x := one{was: says(was), now: says(f), more: len(more) > 0, gone: Reach(f, c.Account, model) == wire.No}
	if x.sleeps = gains(has, x.now); x.more {
		x.was = had
	}
	if has != wire.No {
		x.place = d.more(x.now, says)
	}
	x.covers = slices.ContainsFunc(more, func(part string) bool { return strings.HasPrefix(part, atHub) })
	return x
}

// models gives the models of an account that a folder names, one of which nobody knows the
// name, and one that comes later.
func (d *differ) models(account string) []string {
	names := []string{}
	for _, list := range [][]wire.Folder{d.old, d.now} {
		for i := range list {
			names = append(names, modelsIn(account, &list[i])...)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(names)))
}

// perModel writes the rows of an account about one thing: one for the account, which is what
// a model gets that comes later, and one for each model that goes another way. So who reads
// only the row of the account is right about each model without a row of its own.
func (d *differ) perModel(c wire.Change, look func(model string) one) {
	row := func(x one, model string, unknown bool) {
		r := Row{Change: c, Was: x.was, More: x.more, Sleeps: x.sleeps, Place: x.place, Unknown: unknown, Text: x.text}
		if r.Model, r.To = model, x.now; x.covers {
			for _, k := range atGitHub {
				r.Covers = append(r.Covers, strings.TrimSpace(k))
			}
		}
		d.put(r)
	}
	all := look(later)
	if all.says() {
		row(all, "", false)
	}
	for _, m := range d.models(c.Account) {
		if x := look(m); m != later && !x.gone && (all.says() && !x.same(all) || !all.says() && x.says()) {
			row(x, m, m == "") // empty is one of which nobody knows the name
		}
	}
}

// begins writes whether a session can begin. The row about the sandbox is there where that is on at
// both places, and only if the other one does not say the same.
func (d *differ) begins(to string, was, f *wire.Folder, id string) {
	look := func(what, m string) (x one, more []string) {
		had, has, more := d.gets(wire.Change{Account: id, What: what}, m)
		// That a folder which is a repository can begin in the sandbox is no news beside a row that lets
		// the account in, or the folder work directly on the computer.
		if had, has := d.had[id][m].level(wire.Who), d.has[id][m].level(wire.Who); !slices.ContainsFunc(more, func(part string) bool { return !strings.HasPrefix(part, asRepo) }) && (gains(had, has) || what == Begin && !was.Direct && f.Direct) {
			more = nil
		}
		slices.Sort(more)
		x = one{was: had, now: has, more: len(more) > 0, gone: Reach(f, id, m) == wire.No}
		x.none = d.had[id][m].level(wire.Who) == wire.No || d.has[id][m].level(wire.Who) == wire.No // that row says it
		in := map[string]string{Begin: "", Boxed: " in the sandbox"}[what]
		switch {
		case gains(had, has):
			x.text = "A session can begin here" + in + " now. Until now it could not, because of what is closed in the repositories that it gets a copy of."
		case gains(has, had):
			x.text = "No session can begin here" + in + " any more, because of what is closed in the repositories that it gets a copy of."
		case slices.Contains(more, ofOwn):
			x.text = "A local model can begin a session here" + in + " now. Until now it could not, because of what is closed in the repositories that it gets a copy of."
		case x.more:
			x.text = "If this folder is a repository itself, a session can begin here in the sandbox now. Until now it could not, because of a closed folder in it."
		}
		return x, more
	}
	c := wire.Change{Folder: to, Account: id, What: Begin}
	d.perModel(c, func(m string) one { x, _ := look(Begin, m); return x })
	if c.What = Boxed; was.Sandbox && f.Sandbox {
		d.perModel(c, func(m string) one {
			x, more := look(Boxed, m)
			y, also := look(Begin, m)
			x.none = x.none || x.was == y.was && x.now == y.now && slices.Equal(more, also)
			return x
		})
	}
}

// reads writes what an own model reads in a folder. That has a row too if the level says that
// it reads less, and it goes on.
func (d *differ) reads(to string, was, f *wire.Folder, id string) {
	c := wire.Change{Folder: to, Account: id, What: Reads}
	d.perModel(c, func(m string) one {
		a, b, more := d.gets(c, m)
		x, y := Reach(was, id, m), Reach(f, id, m) // as in the row above it
		return one{was: a, now: b, more: len(more) > 0, say: b == wire.Yes && x != y && y != wire.Yes}
	})
}

// readsIn reports whether an own model reads a place without a question from a folder around
// it, with f as the rules that count there; see JustAsks. Where it asks, it has to be able to
// work in one of those folders, as in ReadsMore. A place without rules is in f itself.
func readsIn(list []wire.Folder, path string, f *wire.Folder, account, model string) bool {
	return Level(f, account, model) == wire.Yes || JustAsks(list, f, account, model) && (!Within(path, f.Path) ||
		slices.ContainsFunc(outward(list, f), func(g *wire.Folder) bool { return Reach(g, account, model) != wire.No }))
}

// copies writes which repositories sessions of an account get a copy of, and what they may
// push from there, also where another folder gives the same one.
func (d *differ) copies(to, id string, repos []string) {
	for _, r := range repos {
		c := wire.Change{Folder: to, Account: id, What: wire.Repo, Repo: r}
		got, push := c, c
		push.What = wire.Push
		look := func(m string) one {
			a, b, more := d.gets(c, m)
			return one{was: a, now: b, more: len(more) > 0}
		}
		d.perModel(got, func(m string) one {
			x := look(m)
			_, _, more := d.gets(got, m)
			// Only without the copy does this row say that. Else one about pushing does, or the
			// one about GitHub, where no command went there.
			away := slices.Contains(more, naming) && x.was == wire.Yes && x.now == wire.No && d.had[id][m].level(Hub) != wire.No
			more = slices.DeleteFunc(more, func(part string) bool { return part == naming })
			if x.more = len(more) > 0 || away; len(more) == 1 && more[0] == fetched {
				_, _, sends := d.gets(push, m)
				x.more = len(sends) == 0 // else that row says that it is not away from GitHub any more
			}
			if x.was == wire.Yes && x.more {
				says := []string{}
				if slices.Contains(more, fetched) {
					says = append(says, "If the files of this repository are gone here, a session gets them from GitHub again now.")
				}
				if slices.Contains(more, commits) {
					says = append(says, "What a session commits in its copy comes to the branch of this repository now.")
				}
				if away {
					says = append(says, "A session gets no copy of "+r+" any more. A command can name it, and then goes by what this folder says about pushing, and the one that it is linked to.")
				}
				x.text = strings.Join(says, " ")
			}
			return x
		})
		c.What = Whole
		d.perModel(c, func(m string) one {
			x := look(m)
			a, b, _ := d.gets(got, m)
			x.none = a == wire.No || b == wire.No // then the row about the copy says it
			switch {
			case x.was == x.now && x.more:
				x.text = "A local model can use all of its copy of " + r + " now. Until now a folder in it was closed."
			case x.was == x.now:
			case a == wire.No:
				x.text = "A session gets a copy of " + r + " now, and nothing in it is closed."
			case b == wire.No:
				x.text = "A session gets no copy of " + r + " any more."
			case x.more:
				x.text = "A session can use all of its copy of " + r + " now. Until now a folder in it was closed."
			default:
				x.text = "A folder in the copy of " + r + " is closed to a session from now on."
			}
			return x
		})
		c.What = wire.Push
		d.perModel(c, func(m string) one {
			x := look(m)
			_, has, _ := d.gets(got, m)
			x.none = has == wire.No // then the row about the copy says it
			return x
		})
	}
}

// Unseen reports whether a move does something that a person did not see, with the table that
// was shown and the one of now: a row that was not there, or one that gives more than it said,
// or anything that somebody can do from then on and could not as it was shown. That is also
// what was approved in the meantime and counts at both places, so that it has no row. It also
// does if a row is gone, so that nothing changes there, and a person had seen that somebody
// loses it. That something gives less than was shown is no reason.
func Unseen(shown, now Table) bool {
	return newRow(shown.Rows, now.Rows) || newCount(shown.Counts, now.Counts)
}

// newCount goes over all that a folder, account or model of either table can do. One that is
// not in the other table goes there by what counted for it then: the folder around it, a model
// that comes later, and an account that does.
func newCount(shown, now []Count) bool {
	type key struct {
		folder, account, model string
		later                  bool
	}
	finds := func(list []Count) func(x Count) (can map[string]string) {
		all, folders, near := map[key]map[string]string{}, []wire.Folder{}, map[string]string{}
		for _, x := range list {
			if all[key{x.Folder, x.Account, x.Model, x.Later}] = x.Can; Find(folders, x.Folder) == nil {
				folders = append(folders, wire.Folder{Path: x.Folder})
			}
		}
		return func(x Count) (can map[string]string) {
			if _, in := near[x.Folder]; !in {
				if f := Around(folders, x.Folder); f != nil {
					near[x.Folder] = f.Path
				}
			}
			at := near[x.Folder]
			for _, k := range []key{{at, x.Account, x.Model, x.Later}, {at, x.Account, later, x.Later}, {at, "", later, true}} {
				if can, ok := all[k]; ok {
					return can
				}
			}
			return nil
		}
	}
	level := func(can map[string]string, thing string) string {
		if l, in := can[thing]; !in && strings.HasPrefix(thing, Merge+" ") {
			return cmp.Or(can[Merge], wire.No) // as for any repository
		} else {
			return cmp.Or(l, wire.No)
		}
	}
	before, after := finds(shown), finds(now)
	for _, x := range slices.Concat(shown, now) {
		a, b := before(x), after(x)
		for _, can := range []map[string]string{a, b} {
			for thing := range can {
				if gains(level(a, thing), level(b, thing)) {
					return true
				}
			}
		}
	}
	return false
}

func newRow(shown, now []Row) bool {
	find := func(list []Row, r Row) *Row {
		i := slices.IndexFunc(list, func(x Row) bool {
			a, b := x.Change, r.Change
			a.To, b.To = "", ""
			return a == b && x.Unknown == r.Unknown && x.Later == r.Later
		})
		if i < 0 {
			return nil
		}
		return &list[i]
	}
	for _, r := range now {
		if was := find(shown, r); was == nil || exceeds(*was, r) {
			return true
		}
	}
	for _, r := range shown {
		if find(now, r) != nil {
			continue
		}
		all := r // what counts for a model without a row is in that of its account
		all.Model, all.Unknown = "", false
		is := find(now, all)
		if is == nil {
			is = &Row{Change: r.Change, Was: r.Was}
			is.To = r.Was
		}
		if exceeds(r, *is) {
			return true
		}
	}
	return false
}

// exceeds reports whether a row gives more than the same one that was shown, or says
// something that it did not.
func exceeds(shown, now Row) bool {
	a, b := shown.To, now.To
	if slices.Contains([]string{wire.Local, wire.Sandbox, wire.VPN, wire.Others}, now.What) {
		a, b = yesNo(a == wire.No), yesNo(b == wire.No) // these are more if they are off
	}
	// With the sandbox on, a choice to go around the VPN counts, so either way is something new.
	return gains(a, b) || now.What == wire.Sandbox && a != b || now.More && !shown.More || shown.Sleeps && !now.Sleeps && b != wire.No ||
		now.Place != "" && now.Place != shown.Place || now.Linkable && !shown.Linkable ||
		slices.ContainsFunc(now.Covers, func(k string) bool { return !slices.Contains(shown.Covers, k) })
}

// auto is yes if commands of an account go on in a folder without a question, and ask if
// they would, but for a right there that still asks.
func auto(f *wire.Folder, account string) string {
	switch {
	case GoesOn(f, account):
		return wire.Yes
	case slices.Contains(f.Always[account], kinds.Auto):
		return wire.Asks
	}
	return wire.No
}

// gives names the repositories that sessions in a folder get: its own, or else those of the
// nearest folder around it that has any.
func gives(list []wire.Folder, path string) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return len(f.Repos) == 0 })
	if f := Around(list, path); f != nil {
		return f.Repos
	}
	return nil
}

// holds reports whether a list has a name of something on GitHub, where capitals say nothing.
func holds(list []string, name string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, name) })
}
