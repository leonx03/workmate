package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const filesEvery = 30 * time.Second

// noteFiles keeps the notes of each linked folder in that folder as well, where
// a person can read and change them. Sessions never read those files: they get
// what was approved. A change in a file waits here until a person decides.
type noteFiles struct {
	waiting atomic.Int64 // how many drafts there are
	mu      sync.Mutex   // held while the files are compared
	from    *newest      // the server that the next two are of
	n       string       // the version of its list
	list    []wire.Note
	drafts  []Draft
	written map[string]map[string]string // by folder and file: what Workmate last saw there and agreed with
}

// behind stands before what Workmate last saw in a file whose note went along with this
// folder on another computer. No note counts for that file here any more, and it stays as
// it is: only a person removes it. An app from before this takes it for a changed file.
const behind = "behind "

// Draft is a file that differs from what was approved.
type Draft struct {
	ID     string `json:"id"` // of exactly this content
	Folder string `json:"folder"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Broken string `json:"broken,omitempty"` // why it cannot be used

	note wire.Note
	was  wire.Note
}

func (a *App) writtenFile() string { return filepath.Join(a.opt.Dir, "files.json") }

func sumOf(n wire.Note) string {
	b, _ := json.Marshal([]any{n.Kind, n.Name, n.About, n.Text, n.Models, n.Files})
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:12])
}

func (a *App) watchFiles(ctx context.Context) {
	a.sweepFiles()
	for ctx.Err() == nil {
		if a.LinkState() == Linked {
			a.Drafts(ctx)
		}
		a.works.pending.Go(a.closeFiles)
		pause(ctx, filesEvery)
	}
}

// Drafts brings the files up to date, and returns what a person has to look at.
func (a *App) Drafts(ctx context.Context) ([]Draft, error) {
	f := &a.files
	f.mu.Lock()
	defer f.mu.Unlock()
	return a.compare(ctx, "")
}

// compare goes over all linked folders. The draft with the id of put is not
// kept: its file goes back to what was approved.
func (a *App) compare(ctx context.Context, put string) ([]Draft, error) {
	f := &a.files
	a.readWritten()
	// A folder that gets another name waits until the server has that too, or each of its files
	// would look like a change. That is looked at first, as it can end while the notes come.
	moves, waits := a.moves.get()
	held := func(path string) bool { return waits && moves.has(path) }
	if err := a.fetchNotes(ctx); err != nil {
		return nil, err
	}
	old, _ := json.Marshal(f.written)
	f.drafts = []Draft{}
	folders := a.Config().Folders
	paths := map[string]bool{}
	for _, l := range folders {
		if paths[l.Path] = true; held(l.Path) {
			continue
		}
		mine := slices.DeleteFunc(slices.Clone(f.list), func(n wire.Note) bool { return n.Folder != rights.Name(folders, l.Path) })
		if err := a.compareIn(ctx, l.Path, rights.Name(folders, l.Path), mine, put); err != nil {
			f.drafts = append(f.drafts, Draft{Folder: l.Path, Path: filepath.Join(l.Path, git.Dir), Title: "These files cannot be read or written", Broken: err.Error()})
		}
	}
	maps.DeleteFunc(f.written, func(path string, _ map[string]string) bool { return !paths[path] && !held(path) })
	if now, err := json.Marshal(f.written); err == nil && string(now) != string(old) {
		if err := store.WriteFile(a.writtenFile(), now); err != nil {
			return nil, err
		}
	}
	f.waiting.Store(int64(len(f.drafts)))
	return slices.Clone(f.drafts), nil
}

// readWritten reads what an app before this one saw. The caller holds the files.
func (a *App) readWritten() {
	if f := &a.files; f.written == nil {
		f.written = map[string]map[string]string{}
		if b, err := os.ReadFile(a.writtenFile()); err == nil {
			json.Unmarshal(b, &f.written)
		}
	}
}

func (a *App) fetchNotes(ctx context.Context) error {
	f, from := &a.files, a.heard()
	if f.from != from {
		f.from, f.n, f.list = from, "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	went := 0
	for _, n := range f.list {
		if n.Moved != "" {
			went++
		}
	}
	r, err := a.request(ctx, http.MethodGet, fmt.Sprintf("/api/app/notes?moved=1&went=%d&since=%s", went, f.n), nil)
	if err != nil {
		return err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("server: " + resp.Status)
	}
	var all wire.AllNotes
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return err
	}
	if a.heard() != from {
		return errOtherServer
	}
	if all.New {
		f.n, f.list = fmt.Sprint(all.N), all.Notes
		from.hearAll(all)
		a.works.pending.Go(a.closeFiles)
	}
	return nil
}

// compareIn compares the files in one folder with what was approved for it.
func (a *App) compareIn(ctx context.Context, folder, name string, approved []wire.Note, put string) error {
	dir := filepath.Join(folder, git.Dir)
	f := &a.files
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		if !slices.ContainsFunc(approved, func(n wire.Note) bool { return !n.Gone }) && len(f.written[folder]) == 0 {
			return nil // nothing to show yet
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		if err := git.Hide(ctx, folder); err != nil {
			return err
		}
	}
	// An agent that works outside the sandbox could put links here. They do not
	// lead out of the linked folder.
	outer, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer outer.Close()
	root, err := outer.OpenRoot(git.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	there, broken, err := notes.Load(root, name)
	if err != nil {
		return err
	}
	seen := f.written[folder]
	if seen == nil {
		seen = map[string]string{}
		f.written[folder] = seen
	}
	at := map[string]bool{}
	for _, n := range slices.Concat(there, approved) {
		at[notes.Path(n)] = true
	}
	for _, b := range broken {
		delete(at, b.Path)
		f.drafts = append(f.drafts, Draft{Folder: folder, Path: filepath.Join(dir, filepath.FromSlash(b.Path)), Title: b.Path, Broken: b.Why.Error()})
	}
	for _, p := range slices.Sorted(maps.Keys(at)) {
		is := func(n wire.Note) bool { return notes.Path(n) == p }
		var was, now wire.Note // nothing is a note without a kind
		if i := slices.IndexFunc(approved, is); i >= 0 {
			was = approved[i]
		}
		i := slices.IndexFunc(there, is)
		if i >= 0 {
			now = there[i]
		}
		good := was.Kind != "" && !was.Gone
		sum := "gone"
		if i >= 0 {
			sum = sumOf(now)
		}
		known, ever := seen[p]
		known, stayed := strings.CutPrefix(known, behind)
		switch {
		case good && i >= 0 && sum == sumOf(was):
			seen[p] = sum // the same
			continue
		case !good && i < 0:
			delete(seen, p)
			continue
		case was.Gone && known == sum && (stayed || was.Moved != "" && ever):
			seen[p] = behind + sum
			continue
		// Nobody touched the file since, so what changed is what was approved.
		// Without a trace of a removal the server forgot it, and then the file
		// may be the only one left.
		case ever && known == sum && (good || was.Gone), !ever && i < 0:
			if err := a.putFile(root, p, was, good, seen); err != nil {
				return err
			}
			continue
		}
		if i < 0 {
			now = was
			now.About, now.Text, now.Models, now.Files, now.Gone = "", "", nil, nil, true
		}
		old := was
		if !good {
			old = wire.Note{}
		}
		d := Draft{Folder: folder, Path: filepath.Join(dir, filepath.FromSlash(p)), note: now, was: old}
		id := sha256.Sum256([]byte(folder + "\x00" + p + "\x00" + sum + "\x00" + fmt.Sprint(old.N, sumOf(old))))
		d.ID = hex.EncodeToString(id[:12])
		if d.ID == put && was.Moved != "" && i >= 0 { // there is nothing to put back, and it may be the only one
			seen[p] = behind + sum
			continue
		}
		if d.ID == put {
			if err := a.putFile(root, p, was, good, seen); err != nil {
				return err
			}
			continue
		}
		d.Title, d.Detail = noteQuestion(old, now)
		f.drafts = append(f.drafts, d)
	}
	return nil
}

// putFile makes a file what was approved.
func (a *App) putFile(root *os.Root, path string, was wire.Note, good bool, seen map[string]string) error {
	if !good {
		delete(seen, path)
		return root.RemoveAll(path)
	}
	if err := notes.Save(root, was); err != nil {
		return err
	}
	seen[path] = sumOf(was)
	return nil
}

var errOtherFile = errors.New("this file changed meanwhile; look at it again")

// Decide keeps what is in a file, or puts back what was approved. The id says
// which content the person saw.
func (a *App) Decide(ctx context.Context, id string, keep bool) error {
	f := &a.files
	f.mu.Lock()
	defer f.mu.Unlock()
	list, err := a.compare(ctx, "")
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(d Draft) bool { return d.ID == id && id != "" })
	if i < 0 {
		return errOtherFile
	}
	if keep {
		if err := a.sendNote(wire.NoteChange{Note: list[i].note, Was: list[i].was.N}); err != nil {
			return err
		}
		id = ""
	}
	_, err = a.compare(ctx, id)
	return err
}
