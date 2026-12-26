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
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// notes asks the server what the user wants agents in a folder to know.
func (a *App) notes(ctx context.Context, folder string) ([]wire.Note, error) {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodGet, "/api/app/notes?folder="+url.QueryEscape(rights.Name(a.Config().Folders, folder)), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.opt.Client.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound { // an older server, without notes
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("server: " + resp.Status)
	}
	var list []wire.Note
	return list, json.NewDecoder(resp.Body).Decode(&list)
}

// withNotes gives a job the notes that count for it, and returns the message
// with what belongs in there. Afterwards told remembers what the agent knows.
func (a *App) withNotes(ctx context.Context, c wire.Command, job *agent.Job) (text string, told func(), err error) {
	all, err := a.notes(ctx, c.Folder)
	if err != nil {
		return "", nil, errors.New("the server did not give your instructions, so nothing started; send this again. " + err.Error())
	}
	// What a model may not have, it does not get as files either.
	may := func(n wire.Note) bool { return notes.May(n, job.Account.Kind, c.Model) }
	job.Files = map[string]string{}
	for _, n := range all {
		if len(n.Files) == 0 || !may(n) {
			continue
		}
		job.Files[n.Name+"/"+notes.Main] = notes.Page(n)
		for _, f := range n.Files {
			job.Files[n.Name+"/"+f.Path] = f.Text
		}
	}
	if c.Place == wire.Direct {
		if err := a.giveFiles(c.Session, job.Files); err != nil {
			return "", nil, err
		}
	}
	all = a.withPlaces(all, c.Session, c.Place)
	if text, err = notes.Expand(c.Text, all, job.Account.Kind, c.Model); err != nil {
		return "", nil, err
	}
	job.Notes = notes.Prompt(slices.DeleteFunc(all, func(n wire.Note) bool { return !may(n) }))
	if a.isLoose(ctx, c) {
		job.Notes = strings.TrimSpace(looseNote + "\n" + job.Notes)
	}
	if role := roleNote(c.Role); role != "" {
		job.Notes = role + "\n\n" + job.Notes
	}
	if c.Type == wire.Compact { // its text is for the summary, so news in it would be lost
		return text, func() {}, nil
	}
	now := hashOf(job.Notes)
	if had := a.works.get(c.Session).Told[c.Account]; c.Agent != "" && had != now {
		text = notes.News(a.toldText(had), job.Notes) + text
	}
	return text, func() {
		a.works.change(c.Session, func(w *work) {
			w.Told = with(w.Told, c.Account, now)
			if c.Agent == "" {
				w.First = with(w.First, c.Account, now)
			}
		})
		a.keepTold(now, job.Notes)
	}, nil
}

// with gives a copy of a list that has this too.
func with(list map[string]string, key, value string) map[string]string {
	if list = maps.Clone(list); list == nil {
		list = map[string]string{}
	}
	list[key] = value
	return list
}

// summarised remembers that a summary took the place of the conversation. The
// agent still has the notes that it got at its start, but not what changed since,
// so that comes again with its next message. If the app does not know what it
// began with, all of its notes come.
func (a *App) summarised(session string) {
	if w := a.works.get(session); w.Told[w.Account] != w.First[w.Account] {
		a.works.change(session, func(w *work) { w.Told = with(w.Told, w.Account, w.First[w.Account]) })
	}
}

// untold forgets what the agent of a session knows, because a message, maybe
// with news, did not reach it. With its next message it gets all of its notes
// again.
func (a *App) untold(session string) {
	if len(a.works.get(session).Told) > 0 {
		a.works.change(session, func(w *work) { w.Told = nil })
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

// giveFiles writes the files of the skills of a session that works directly on
// the computer. It writes all of them each time: what was approved counts, and
// not what is there.
func (a *App) giveFiles(session string, all map[string]string) error {
	dir := a.skillsAt(session, wire.Direct)
	if err := os.RemoveAll(dir); err != nil || len(all) == 0 {
		return err
	}
	for name, text := range all {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
			return err
		}
	}
	return nil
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
	list, err := a.notes(context.Background(), w.Folder)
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
	list, err := a.notes(context.Background(), w.Folder)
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
		detail += "\n\nThis comes from a private session. Outside models that work there will read it too."
	}
	// In auto mode a session can remember things by itself. Skills and
	// instructions tell others what to do, and a private session tells outside
	// models something, so those ask.
	free := n.Kind == wire.MemoryNote && (was.N == 0 || was.Kind == wire.MemoryNote) && a.kindOf(w.Account) != wire.Own && a.auto(w)
	if !free && !a.opt.Agent.Ask(session, wire.Event{Tool: "Notes", Text: title, Detail: detail + because(q.Reason), Why: whyNotes, At: time.Now().UnixMilli()}) {
		return "The user did not approve this. Do not propose it again unless they ask.", false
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
	resp, err := a.opt.Client.Do(r)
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
