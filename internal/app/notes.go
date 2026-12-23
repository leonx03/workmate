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
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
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
	if text, err = notes.Expand(c.Text, all, job.Account.Kind, c.Model); err != nil {
		return "", nil, err
	}
	job.Notes = notes.Prompt(slices.DeleteFunc(all, func(n wire.Note) bool { return !notes.May(n, job.Account.Kind, c.Model) }))
	sum := sha256.Sum256([]byte(job.Notes))
	now := hex.EncodeToString(sum[:8])
	if c.Agent != "" && a.works.get(c.Session).Told[c.Account] != now {
		text = notes.News(job.Notes) + text
	}
	return text, func() {
		a.works.change(c.Session, func(w *work) {
			w.Told = maps.Clone(w.Told)
			if w.Told == nil {
				w.Told = map[string]string{}
			}
			w.Told[c.Account] = now
		})
	}, nil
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
func (a *App) readNote(w work, input json.RawMessage) (string, bool) {
	var q struct{ Kind, Name string }
	json.Unmarshal(input, &q)
	list, err := a.notes(context.Background(), w.Folder)
	if err != nil {
		return err.Error(), false
	}
	out := []string{}
	for _, n := range list {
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
	n, err := notes.Tidy(wire.Note{Kind: q.Kind, Folder: q.Folder, Name: q.Name, About: q.About, Text: q.Text, Models: q.Models, Gone: q.Remove})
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
	switch {
	case was.N != 0 && !notes.May(was, a.kindOf(w.Account), w.Model):
		return "there is one with this name that is not for this model; use another name", false
	case n.Gone && was.N == 0:
		return "there is no such note", false
	case !n.Gone && was.N != 0 && was.Text == n.Text && was.About == n.About && slices.Equal(was.Models, n.Models):
		return "nothing would change: it is like that already", true
	}
	title, detail := noteQuestion(was, n)
	if a.kindOf(w.Account) == wire.Own && !n.Gone {
		detail += "\n\nThis comes from a private session. Outside models that work there will read it too."
	}
	if !a.opt.Agent.Ask(session, wire.Event{Tool: "Notes", Text: title, Detail: detail + because(q.Reason), At: time.Now().UnixMilli()}) {
		return "The user did not approve this. Do not propose it again unless they ask.", false
	}
	n.Session = session
	if err := a.sendNote(wire.NoteChange{Note: n, Was: was.N}); err != nil {
		return "The user approved this, but it was not saved: " + err.Error(), false
	}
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
	return title, detail + "\n" + notes.Diff(was.Text, n.Text)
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
