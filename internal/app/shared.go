package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxFile   = 100 << 20
	fileTime  = 10 * time.Minute
	sharedExt = "-files"               // behind the name of a session's copy: what it took from the shared files
	boxShared = box.Work + "/.shared/" // the same in the sandbox
)

func str(about string) map[string]any { return map[string]any{"type": "string", "description": about} }

var filesTool = agent.Tool{Name: "shared_files", Description: "The shared files of the folder of this session: loose files that the user and other sessions can use too, outside git. list: shows them. share: puts a copy of a file of yours there. take: gives you a copy, and says where it is.",
	Input: map[string]any{"type": "object", "required": []string{"do"}, "properties": map[string]any{
		"do":     map[string]any{"type": "string", "enum": []string{"list", "share", "take"}},
		"path":   str("For share: your file."),
		"name":   str("For take: its name. For share: another name than it has."),
		"folder": str("Only for a folder inside this one: its name, as list gives it."),
	}}}

// fetch sends a request and returns the answer if it went well.
func (a *App) fetch(ctx context.Context, method, path string, body io.Reader) (*http.Response, int, error) {
	r, err := a.request(ctx, method, path, body)
	if err != nil {
		return nil, 0, err
	}
	return a.does(r)
}

func (a *App) does(r *http.Request) (*http.Response, int, error) {
	resp, err := a.client().Do(r)
	if err != nil {
		return nil, 0, a.noServer()
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, resp.StatusCode, errors.New(strings.TrimSpace(string(why)))
	}
	return resp, resp.StatusCode, nil
}

func (a *App) sharedFiles(session string, w work, input json.RawMessage) (string, bool) {
	var q struct{ Do, Path, Name, Folder string }
	if json.Unmarshal(input, &q) != nil {
		return "unreadable input", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileTime)
	defer cancel()
	text, err := "", error(nil)
	switch q.Do {
	case "list", "take":
		text, err = a.takeFile(ctx, session, w, q.Do == "list", q.Name, strings.ToLower(q.Folder))
	case "share":
		text, err = a.shareFile(ctx, session, w, q.Path, q.Name, q.Folder)
	default:
		err = errors.New("choose list, share or take")
	}
	if err != nil {
		return err.Error(), false
	}
	return text, true
}

func (a *App) takeFile(ctx context.Context, session string, w work, look bool, name, folder string) (string, error) {
	about := "session=" + url.QueryEscape(session)
	resp, _, err := a.fetch(ctx, http.MethodGet, "/api/app/files?"+about, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var list []wire.File
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return "", err
	}
	here := rights.Name(a.Config().Folders, w.Folder)
	if look {
		if len(list) == 0 {
			return "There are no shared files yet.", nil
		}
		var b strings.Builder
		if slices.ContainsFunc(list, nameless) {
			b.WriteString("Of a file from a session on a local model you see no name. Take it with the one that stands here: the user is asked first, and sees which file it is.\n")
		}
		for _, x := range list {
			fmt.Fprintf(&b, "%s (%d bytes, %s", x.Name, x.Size, time.UnixMilli(x.At).Format("2006-01-02 15:04"))
			if x.Folder != here {
				b.WriteString(", folder " + x.Folder)
			}
			b.WriteString(")\n")
		}
		return b.String(), nil
	}
	if folder == "" {
		folder = here
	}
	i := slices.IndexFunc(list, func(x wire.File) bool { return x.Folder == folder && strings.EqualFold(x.Name, name) })
	if i < 0 {
		return "", errors.New("there is no shared file with this name; list shows them")
	}
	x := list[i]
	if x.Name != filepath.Base(x.Name) || x.Name != path.Base(x.Name) || strings.HasPrefix(x.Name, ".") {
		return "", errors.New("this name cannot be used here")
	}
	if w.Place != wire.Sandbox {
		if f := rights.Around(a.rules(w), w.Folder); f == nil || rights.Least(rights.Of(f, w.Account).Write, wire.Yes) == wire.No {
			return "", errors.New("this account may not change files in this folder, so it cannot take a copy")
		}
	}
	from := "/api/app/files/" + x.ID + "?" + about
	resp, code, err := a.fetch(ctx, http.MethodGet, from, nil)
	if code == http.StatusPreconditionRequired {
		real := x.Name
		var said wire.File
		if json.Unmarshal([]byte(err.Error()), &said) == nil && said.Name != "" { // an older server gave it in the list
			real = said.Name
		}
		if ext := filepath.Ext(real); nameless(x) && plainExt.MatchString(ext) {
			x.Name += ext
		}
		if _, no := a.asksOr(session, w.use, wire.Event{Tool: wire.PrivateFile, Text: wire.PrivateText(x.ID), At: time.Now().UnixMilli(), Why: "This file comes from a session on a local model",
			Detail: "file: " + real + "\nsession: " + a.accountName(w.Account) + " in " + w.Folder + "\n\nThis file comes from a session on a local model. After a yes, an outside model can read it."},
			"The user did not allow this. Do not ask it again unless they say so."); no != "" {
			return "", errors.New(no)
		}
		resp, _, err = a.fetch(ctx, http.MethodGet, from+"&ok=1", nil)
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if w.Place == wire.Sandbox {
		b := a.boxOf(session)
		if b == nil {
			return "", errors.New("the sandbox of this session is gone")
		}
		return "It is in " + boxShared + x.Name, b.Put(ctx, boxShared, x.Name, resp.Body)
	}
	dir, err := takenAt(w.Folder, session)
	if err != nil {
		return "", err
	}
	base := filepath.Dir(filepath.Dir(dir))
	if err := git.Hide(ctx, base); err != nil {
		return "", err
	}
	if err := keepAt(base, dir, x.Name, resp.Body); err != nil {
		return "", err
	}
	return "It is in " + filepath.Join(dir, x.Name), nil
}

// nameless reports whether the server gave no name of a file, because it is from a session on a local model.
func nameless(x wire.File) bool { return x.Name == wire.PrivateName(x.ID) }

// plainExt is what may stay behind such a name, so that programs know what it is.
var plainExt = regexp.MustCompile(`^\.[A-Za-z0-9]{1,5}$`)

// keepAt writes a file in a folder that may not be a link to elsewhere, and neither may what is
// between that and base, the folder that a person chose. A link with the name of the file is
// replaced, not followed.
func keepAt(base, dir, name string, from io.Reader) error {
	in, err := openKept(base, dir)
	if err != nil {
		return err
	}
	defer in.Close()
	return keepIn(in, name, func(out *os.File) error { _, err := io.Copy(out, from); return err })
}

// openKept opens the folder for such a file, and makes it if it is not there.
func openKept(base, dir string) (*os.Root, error) {
	in, err := openWay(base, dir, true)
	if errors.Is(err, errAway) {
		err = errors.New("the folder for shared files is a link to another one")
	}
	return in, err
}

const newFile = ".new-*" // of what is not whole yet

// keepIn is keepAt for who has the folder open, and writes the file in more than one step.
func keepIn(in *os.Root, name string, write func(*os.File) error) error {
	temp := strings.Replace(newFile, "*", store.NewID(), 1)
	f, err := in.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer in.Remove(temp)
	if err := errors.Join(write(f), f.Close()); err != nil {
		return err
	}
	return in.Rename(temp, name)
}

func (a *App) shareFile(ctx context.Context, session string, w work, file, name, folder string) (string, error) {
	if file == "" {
		return "", errors.New("say which file")
	}
	var body io.Reader
	if w.Place == wire.Sandbox {
		if !path.IsAbs(file) {
			file = path.Join(w.Box, file)
		}
		b := a.boxOf(session)
		if b == nil {
			return "", errors.New("the sandbox of this session is gone")
		}
		// First to a file of our own, so that a half one is never shared.
		f, err := os.CreateTemp(a.opt.Dir, "shared-*")
		if err != nil {
			return "", err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if err := b.Get(ctx, file, maxFile, f); err != nil {
			return "", err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		body = f
	} else {
		if !filepath.IsAbs(file) {
			dir := w.Dir
			if dir == "" {
				dir = w.Folder
			}
			file = filepath.Join(dir, file)
		}
		real, err := a.realOf(w, file)
		if err != nil || !a.mayRead(w, real) {
			return "", errors.New("this file is outside what this session may read")
		}
		f, err := openFile(real)
		if err != nil {
			return "", err
		}
		defer f.Close()
		body = f
	}
	if name == "" {
		name = filepath.Base(filepath.FromSlash(file))
	}
	resp, _, err := a.fetch(ctx, http.MethodPost, "/api/app/files?session="+url.QueryEscape(session)+"&name="+url.QueryEscape(name)+"&folder="+url.QueryEscape(folder), body)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	about := ""
	if ext := strings.ToLower(filepath.Ext(name)); ext == ".html" || ext == ".htm" {
		about = " They can open it there as a page. It has no internet and cannot load other files, so all of it must be in this one file."
	}
	return "Shared as " + name + ". The user finds it in Workmate, in this conversation and under Settings, Shared files." + about, nil
}

// openFile opens an ordinary file that is not too large to share.
func openFile(path string) (*os.File, error) {
	if st, err := os.Stat(path); err != nil { // before opening: a pipe would wait
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, errors.New("this is not a file")
	} else if st.Size() > maxFile {
		return nil, errors.New("this file is larger than 100 MB")
	}
	return os.Open(path)
}

var goodID = regexp.MustCompile(`^[a-z0-9]+$`)

// saveFile puts a shared file, or one of a message in a session, in the
// downloads of the person at this computer.
func (a *App) saveFile(ctx context.Context, session, id, name string) (string, error) {
	if !goodID.MatchString(id) || session != "" && !goodID.MatchString(session) || !filepath.IsLocal(name) || name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", errors.New("this file cannot be saved here")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(fileTime, cancel) // one of a message can be large, so this is about silence
	defer quiet.Stop()
	from := "/api/files/" + id
	if session != "" {
		from = "/api/sessions/" + session + "/files/" + id
	}
	resp, _, err := a.fetch(ctx, http.MethodGet, from, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := store.Fits(store.DiskOf, dir, resp.ContentLength); err != nil {
		return "", fmt.Errorf("the disk with your downloads %w", err)
	}
	ext := filepath.Ext(name)
	for n := 1; ; n++ {
		path := filepath.Join(dir, name)
		if n > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			return "", err
		}
		_, err = io.Copy(f, flowing{resp.Body, quiet})
		if err = errors.Join(err, f.Close()); err != nil {
			os.Remove(path)
			if store.Full(err) {
				err = errors.New("the disk with your downloads is full; make room")
			}
			return "", err
		}
		return path, nil
	}
}
