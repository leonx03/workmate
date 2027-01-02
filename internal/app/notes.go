package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// notes asks the server what the user wants agents in a folder to know. For a
// session without a linked folder that is what counts in every folder: its own one
// goes by its last name alone, which no linked folder and no note has.
func (a *App) notes(ctx context.Context, folder string, apart bool) ([]wire.Note, error) {
	list, _, err := a.notesFrom(ctx, folder, apart)
	return list, err
}

// notesFrom is notes, with what the app heard from the server that gave them.
func (a *App) notesFrom(ctx context.Context, folder string, apart bool) ([]wire.Note, *newest, error) {
	from, linked := a.heard(), a.Config().Folders
	if apart {
		linked = nil
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodGet, "/api/app/notes?folder="+url.QueryEscape(rights.Name(linked, folder)), nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	var list []wire.Note
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			return nil, nil, err
		}
	} else if resp.StatusCode != http.StatusNotFound { // that is an older server, without notes
		return nil, nil, errors.New("server: " + resp.Status)
	}
	if a.heard() != from {
		return nil, nil, errOtherServer
	}
	from.hear(list)
	a.works.pending.Go(a.closeFiles)
	return list, from, nil
}

var errOtherServer = errors.New("Workmate went to another server meanwhile")

// heard is what the app heard of the notes from the server that it has now. If it is the
// same before a question and after the answer, that server gave the answer.
func (a *App) heard() *newest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.newest == nil {
		a.newest = &newest{}
	}
	return a.newest
}

// newest belongs to one server, as the versions of two have nothing to do with each other.
// It keeps the last version of each note that the app heard of, also of one that was
// removed, but without files. So what waited can be looked at once more without the server.
type newest struct {
	mu   sync.Mutex
	upto int64 // the version of the last list with all notes
	last map[[3]string]wire.Note
}

func keyOf(n wire.Note) [3]string { return [3]string{n.Kind, n.Folder, n.Name} }

func (k *newest) hear(list []wire.Note) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.hearLocked(list)
}

func (k *newest) hearLocked(list []wire.Note) {
	if k.last == nil {
		k.last = map[[3]string]wire.Note{}
	}
	for _, n := range list {
		if n.N > k.last[keyOf(n)].N {
			n.Files = nil
			k.last[keyOf(n)] = n
		}
	}
}

// hearAll takes a list with all notes. Only what is newer than that list stays beside it,
// and nothing if the server went back to an older one.
func (k *newest) hearAll(all wire.AllNotes) {
	k.mu.Lock()
	defer k.mu.Unlock()
	maps.DeleteFunc(k.last, func(_ [3]string, n wire.Note) bool { return n.N <= all.N || all.N < k.upto })
	k.upto = all.N
	k.hearLocked(all.Notes)
}

// now gives the notes of an earlier list as they are by now. One that came since is not
// among them: the next message brings it.
func (k *newest) now(list []wire.Note) []wire.Note {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []wire.Note{}
	for _, n := range list {
		if x := k.last[keyOf(n)]; x.N > n.N {
			n = x
		}
		if !n.Gone {
			out = append(out, n)
		}
	}
	return out
}

// withNotes gives a job the notes that count for it, and returns the message
// with what belongs in there. What changed in the notes comes when its turn begins: that
// is what news is for. A request for a summary has none, because it would get lost there.
// All of this can wait long, and a note can be closed to the model meanwhile. So what goes
// to the agent is worked out once more by then, from what the app has heard.
func (a *App) withNotes(ctx context.Context, c wire.Command, job *agent.Job) (text string, news func(first *string) string, err error) {
	all, from, err := a.notesFrom(ctx, c.Folder, c.Apart)
	if err != nil {
		return "", nil, errors.New(a.says("the server", "Workmate") + " did not give your instructions, so nothing started; send this again. " + err.Error())
	}
	may := func(n wire.Note) bool { return notes.May(n, job.Account.Kind, c.Model) }
	// What a model may not have, it does not get as files either. An earlier turn can still
	// use those that are there, so these only come when the turn of this message begins.
	bring := slices.DeleteFunc(slices.Clone(all), func(n wire.Note) bool { return len(n.Files) == 0 || !may(n) })
	kind := job.Account.Kind
	job.Files = func(ctx context.Context, in agent.Place) error {
		b, _ := in.(*box.Box) // nothing directly on the computer
		return a.layFiles(ctx, c.Session, b, from, kind, c.Model, bring)
	}
	job.Unsent = func() { a.hears.Delete(c.Session) } // what it told of the notes is not known then
	all = a.withPlaces(all, c.Session, c.Place)
	if text, err = notes.Expand(c.Text, all, job.Account.Kind, c.Model); err != nil {
		return "", nil, err
	}
	skill, opens := "", "" // as commands: the one in the message, and the one in a new conversation
	if text != c.Text {
		skill = strings.Fields(c.Text)[0]
	}
	// A coordinator begins with the skill of that name, if the user wrote one. That was in
	// the first message, so a new conversation gets it before what was kept.
	if own := "/" + wire.Coordinator; c.Role == wire.Coordinator && c.Agent == "" && job.History != "" && !slices.Contains(strings.Fields(c.Text + " .")[:1], own) {
		if with, err := notes.Expand(own+" "+job.History, all, job.Account.Kind, c.Model); err == nil && !strings.HasPrefix(with, own) {
			job.History, opens = with, own
		}
	}
	loose := a.isLoose(ctx, c)
	brief := func(list []wire.Note) string {
		text := notes.Prompt(slices.DeleteFunc(slices.Clone(list), func(n wire.Note) bool { return !may(n) }))
		if dir := a.works.get(c.Session).Temp; dir != "" && c.Place == wire.Direct {
			text = tempNote(dir) + "\n" + text
		}
		if loose {
			text = strings.TrimSpace(looseNote + "\n" + text)
		}
		if role := roleNote(c.Role); role != "" {
			text = role + "\n\n" + text
		}
		return text
	}
	job.Notes = brief(all)
	for i := range all { // what waits holds no more than it needs
		if all[i].Files = nil; all[i].Kind != wire.Instructions {
			all[i].Text = ""
		}
	}
	job.Latest = func() string { return brief(from.now(all)) }
	lay := job.Files
	still := func(began *string) error {
		for _, x := range []string{skill, opens} {
			if x == "" || x == opens && began == nil {
				continue
			}
			if is, err := notes.Expand(x, from.now(all), kind, c.Model); err != nil {
				return err
			} else if is == x {
				return errRemoved{x[1:]}
			}
		}
		if c.Place != wire.Direct {
			return nil // the message waits for that itself; see Job.Files
		}
		return lay(context.Background(), nil)
	}
	a.held.checks(c.Session, job.Message, still)
	if c.Type == wire.Compact {
		return text, nil, nil
	}
	t := telling{c.Session, job.Message, c.Account, job.Latest, still}
	return text, func(first *string) string { return a.news(t, first) }, nil
}

// tempNote tells an agent which folder for temporary files is its own. It stands with its notes, so a
// conversation from before it had one hears it too, and one whose agent has the ordinary one again
// hears that it does not count any more.
func tempNote(dir string) string {
	return "The folder for temporary files " + dir + " belongs to this session alone. It goes when the session is deleted, so put nothing there that a person should keep.\n"
}

// errRemoved names a skill in a message that was removed before the turn of that.
type errRemoved struct{ skill string }

func (e errRemoved) Error() string {
	return "the skill " + e.skill + " was removed while this message waited; send it again"
}

// telling is a message whose conversation may have to hear of its notes.
type telling struct {
	session, id, account string
	notes                func() string // as they are by now
	still                func(first *string) error
}

// hearing is the turn of such a message.
type hearing struct {
	id    string
	heard func()                              // when it ended well, if there was news
	again func(first *string) (string, error) // for a new agent, if the one before it did not get the message
}

// news gives what a conversation has to hear of its notes before a message whose turn
// begins, or nothing. It only counts as told once that turn ended well. Until then, and
// so also after a crash, nobody knows what the agent has, and then it gets all of its notes.
// Each account has a conversation of its own, so this only goes by what that one got.
func (a *App) news(t telling, first *string) string {
	news, w := a.noteNews(t, first), a.works.get(t.session)
	x, is := a.hears.Load(t.session)
	was := w.been(t.account)
	if was == "" || !is {
		return news
	}
	turn := x.(hearing)
	heard := turn.heard
	turn.heard = func() {
		if heard != nil {
			heard()
		}
		a.works.change(t.session, func(x *work) {
			if x.been(t.account) == was && x.Folder == w.Folder {
				x.hears(t.account)
			}
		})
	}
	a.hears.Store(t.session, turn)
	if news == "" {
		news = "---\n\nThe message:\n\n" // as notes.News ends
	}
	return "The user gave the folder of this session another name or place. It was " + was + " and it is " + w.Folder + " now. All that is in it went along, also your own copy if you work in one. What was said before can still name the old place: from now on use the new one.\n\n" + news
}

// been gives where the conversation of an account thinks that the folder is, if that is not where it
// is. One that begins later can still read of the old place, in what was said before.
func (w work) been(account string) string {
	if at, is := w.Been[account]; is {
		return at
	}
	return w.Been[""]
}

// hears is that the conversation of an account knows it. Once all that there are do, nothing is left
// of the old place.
func (w *work) hears(account string) {
	w.Been = having(w.Been, account, "")
	for _, id := range slices.Concat(slices.Collect(maps.Keys(w.Told)), slices.Collect(maps.Keys(w.First)), []string{w.Account}) {
		if w.been(id) != "" {
			return
		}
	}
	w.Been = nil
}

func (a *App) noteNews(t telling, first *string) string {
	session, account, text := t.session, t.account, t.notes()
	now, w := hashOf(text), a.works.get(session)
	if first != nil { // a new conversation got these as its instructions
		hash := hashOf(*first)
		w = a.works.change(session, func(w *work) {
			w.Told, w.First, w.Packed = having(w.Told, account, hash), having(w.First, account, hash), having(w.Packed, account, false)
		})
		a.keepTold(hash, *first)
	}
	had, packed := w.Told[account], w.Packed[account]
	was := had
	turn := hearing{id: t.id, again: func(first *string) (string, error) {
		if err := t.still(first); err != nil {
			return "", err
		}
		a.works.change(session, func(w *work) {
			w.Told, w.Packed = having(w.Told, account, was), having(w.Packed, account, packed)
		})
		return a.news(t, first), nil
	}}
	switch {
	case !packed && had == now:
		a.hears.Store(session, turn)
		return ""
	case packed && had == now:
		had = w.First[account]
	case packed: // the summary can still tell of what changed before it
		had = ""
	}
	news := notes.News(a.toldText(had), text)
	a.works.change(session, func(w *work) {
		w.Told, w.Packed = having(w.Told, account, ""), having(w.Packed, account, false)
	})
	turn.heard = func() {
		a.works.change(session, func(w *work) { w.Told = having(w.Told, account, now) })
		a.keepTold(now, text)
	}
	a.hears.Store(session, turn)
	return news
}

// having gives a copy of a list that has this too.
func having[V any](list map[string]V, key string, value V) map[string]V {
	if list = maps.Clone(list); list == nil {
		list = map[string]V{}
	}
	list[key] = value
	return list
}

// keepsNews follows what becomes of the news in a conversation. A summary takes its
// place, and leaves only what the agent got at its start. That counts from when it
// begins, and also if it failed: the app or the agent can stop before it tells that it
// was made. Then the conversation only hears once more what it may still have.
func (a *App) keepsNews(session string, ev wire.Event) {
	switch ev.Kind {
	case wire.Compacting, wire.Compacted:
		w := a.works.get(session)
		first := w.First[w.Account]
		if (ev.Kind == wire.Compacting || ev.OK) && !w.Packed[w.Account] && (first == "" || w.Told[w.Account] != first) {
			a.works.change(session, func(x *work) { x.Packed = having(x.Packed, w.Account, true) })
		}
	case wire.Done, wire.Stopped:
		if x, is := a.hears.LoadAndDelete(session); is && x.(hearing).heard != nil && ev.Kind == wire.Done && ev.Text == "" {
			x.(hearing).heard()
		}
	}
}

func hashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

func (a *App) toldDir() string { return filepath.Join(a.opt.Dir, "told") }

// toldText gives the notes with this hash, or nothing if they are not here or
// somebody changed the file. The agent then gets all of its notes again.
func (a *App) toldText(hash string) string {
	b, err := os.ReadFile(filepath.Join(a.toldDir(), filepath.Base(hash)))
	if err != nil || hashOf(string(b)) != hash {
		return ""
	}
	return string(b)
}

// keepTold keeps the notes that an agent got, to see later what changed. Sessions
// with the same notes share one file, and it goes when no session has them any
// more. Without the file nothing is lost, so an error is no problem.
func (a *App) keepTold(hash, text string) {
	a.toldMu.Lock()
	defer a.toldMu.Unlock()
	if a.toldText(hash) != "" {
		return
	}
	if os.MkdirAll(a.toldDir(), 0o700) != nil || store.WriteFile(filepath.Join(a.toldDir(), hash), []byte(text)) != nil {
		return
	}
	used := a.works.told()
	list, _ := os.ReadDir(a.toldDir())
	for _, f := range list {
		if !used[f.Name()] {
			os.Remove(filepath.Join(a.toldDir(), f.Name()))
		}
	}
}

// rulesAt is where the agent of a session finds what is closed to it, if that is long.
func (a *App) rulesAt(session string) string {
	return filepath.Join(a.opt.Dir, "closed", filepath.Base(session)+".json")
}

// skillsAt is where a session finds the files of its skills.
func (a *App) skillsAt(session, place string) string {
	if place != wire.Direct {
		return box.Skills
	}
	return filepath.Join(a.opt.Dir, "skills", filepath.Base(session))
}

// withPlaces tells in each skill where its files are.
func (a *App) withPlaces(list []wire.Note, session, place string) []wire.Note {
	list = slices.Clone(list)
	for i, n := range list {
		if len(n.Files) > 0 {
			dir := a.skillsAt(session, place)
			list[i].Text += "\n\n---\n\nThe files of this skill are in " + filepath.ToSlash(dir) + "/" + n.Name + ", and those of other skills beside it. You can run them there, but not change them."
		}
	}
	return list
}

// kindOf returns the kind of an account.
func (a *App) kindOf(account string) string {
	for _, x := range a.Config().Accounts {
		if x.ID == account {
			return x.Kind
		}
	}
	return ""
}

// readNote gives an agent one note of those that count in its folder.
func (a *App) readNote(session string, w work, input json.RawMessage) (string, bool) {
	var q struct{ Kind, Name string }
	json.Unmarshal(input, &q)
	list, err := a.notes(context.Background(), w.Folder, w.Apart)
	if err != nil {
		return err.Error(), false
	}
	out := []string{}
	for _, n := range a.withPlaces(list, session, w.Place) {
		if n.Kind == q.Kind && n.Name == q.Name && notes.May(n, a.kindOf(w.Account), w.Model) {
			out = append(out, n.Text)
		}
	}
	if len(out) == 0 {
		return "there is no such note for this folder", false
	}
	return strings.Join(out, "\n\n"), true
}

// remembers reports whether a session changes a note without a question. In auto mode it can
// remember things by itself. Skills and instructions tell others what to do, and one on a local
// model tells outside models something, so those ask.
func (a *App) remembers(w work, was, n wire.Note) bool {
	return n.Kind == wire.MemoryNote && (was.N == 0 || was.Kind == wire.MemoryNote) && a.kindOf(w.Account) != wire.Own && a.auto(w)
}

// proposeNote shows a person the whole text that an agent wants to keep, and
// keeps it after approval.
func (a *App) proposeNote(session string, w work, input json.RawMessage) (string, bool) {
	var q struct {
		Kind, Name, About, Text, Folder, Reason string
		Remove                                  bool
		Models                                  []string
		Files                                   *[]wire.NoteFile
	}
	if err := json.Unmarshal(input, &q); err != nil {
		return "unreadable input", false
	}
	cfg := a.Config()
	here := rights.Name(cfg.Folders, w.Folder)
	switch q.Folder {
	case "":
		q.Folder = here
	case "*":
		q.Folder = ""
	}
	var files []wire.NoteFile
	if q.Files != nil {
		files = *q.Files
	}
	n, err := notes.Tidy(wire.Note{Kind: q.Kind, Folder: q.Folder, Name: q.Name, About: q.About, Text: q.Text, Models: q.Models, Files: files, Gone: q.Remove})
	if err != nil {
		return err.Error(), false
	}
	if !slices.Contains(notes.Around(here), n.Folder) {
		return "a session only proposes notes for its own folder, the folders around it, or every folder", false
	}
	list, from, err := a.notesFrom(context.Background(), w.Folder, w.Apart)
	if err != nil {
		return err.Error(), false
	}
	// Of two with the same name an agent only gets the deepest one, so an
	// outer one could be changed without anyone having seen it.
	for _, x := range list {
		if x.Kind == n.Kind && x.Name == n.Name && x.Kind != wire.Instructions && len(x.Folder) > len(n.Folder) {
			return "there is one with this name for " + notes.Where(x.Folder) + ", which counts here; use another name or change that one", false
		}
	}
	was := notes.Find(list, n)
	if q.Files == nil && !n.Gone {
		n.Files = was.Files
	}
	switch {
	case was.N != 0 && !notes.May(was, a.kindOf(w.Account), w.Model):
		return "there is one with this name that is not for this model; use another name", false
	case n.Gone && was.N == 0:
		return "there is no such note", false
	case !n.Gone && was.N != 0 && notes.Equal(was, n):
		return "nothing would change: it is like that already", true
	}
	title, detail := noteQuestion(was, n)
	if a.kindOf(w.Account) == wire.Own && !n.Gone {
		detail += "\n\nThis comes from a session on a local model. Outside models that work there will read it too."
	}
	if !a.remembers(w, was, n) {
		if _, no := a.asksOr(session, w.use, wire.Event{Tool: "Notes", Text: title, Detail: detail + because(q.Reason), Why: whyNotes, At: time.Now().UnixMilli()},
			"The user did not approve this. Do not propose it again unless they ask."); no != "" {
			return no, false
		}
	}
	if a.heard() != from { // a person can answer late, and saw what the other one has
		return "This was not saved: " + errOtherServer.Error() + ". Propose it again if it still counts.", false
	}
	n.Session = session
	if err := a.sendNote(wire.NoteChange{Note: n, Was: was.N}); err != nil {
		return "The user approved this, but it was not saved: " + err.Error(), false
	}
	go a.Drafts(context.Background()) // also in the files
	return "Approved and saved.", true
}

// noteQuestion tells in Workmate's own words what would change.
func noteQuestion(was, n wire.Note) (title, detail string) {
	what := n.Kind
	if n.Name != "" {
		what += " " + n.Name
	}
	title = "Add " + what
	if n.Gone {
		title = "Remove " + what
	} else if was.N != 0 {
		title = "Change " + what
	}
	title += ", for " + notes.Where(n.Folder)
	detail = title + "\n"
	if n.Folder == "" {
		detail += "Every session will get this, also in folders that have nothing to do with this one.\n"
	}
	if len(was.Models)+len(n.Models) > 0 && !n.Gone {
		only := func(list []string) string {
			if len(list) == 0 {
				return "every model"
			}
			return strings.Join(list, ", ")
		}
		if was.N != 0 && !slices.Equal(was.Models, n.Models) {
			detail += "For " + only(was.Models) + " → " + only(n.Models) + "\n"
		} else {
			detail += "For " + only(n.Models) + "\n"
		}
	}
	if was.About != n.About {
		detail += "\n" + notes.Diff(was.About, n.About) + "\n"
	} else if n.About != "" {
		detail += "\n  " + n.About + "\n"
	}
	detail += "\n" + notes.Diff(was.Text, n.Text)
	text := func(list []wire.NoteFile, path string) string {
		for _, f := range list {
			if f.Path == path {
				return f.Text
			}
		}
		return ""
	}
	paths := []string{}
	for _, f := range slices.Concat(was.Files, n.Files) {
		paths = append(paths, f.Path)
	}
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		if old, now := text(was.Files, p), text(n.Files, p); old != now {
			detail += "\n\n== " + p + "\n" + notes.Diff(old, now)
		} else {
			detail += "\n\n== " + p + " stays the same"
		}
	}
	return title, detail
}

func (a *App) sendNote(c wire.NoteChange) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodPost, "/api/notes", bytes.NewReader(b))
	if err != nil {
		return err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return errors.New(strings.TrimSpace(string(why)))
	}
	return nil
}
