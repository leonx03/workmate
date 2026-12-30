package git

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// History is a commit with all that it leads to, as it came from somebody who is not trusted. It is
// only in memory: no git looked at it yet, and nothing of the repository that it came from counts but
// what is in these commits.
type History struct {
	Tip     string
	Commits int
	Parts   []Part
	// Sum is of every byte of it. The name of a commit is not enough: two can be made with the same one.
	Sum [sha256.Size]byte

	all   map[string]object
	order []string // what goes along, each once
}

type object struct {
	kind string
	data []byte
}

// Part is a text in a history that a person can want to know about, with the newest commit that has it.
type Part struct {
	Commit string
	Is     int
	Name   string // of a file, with its folders
	Text   []byte
}

const (
	PartMessage = iota
	PartPeople  // the author, the committer, and what else is with a commit
	PartName    // only the name
	PartFile
	PartModule // another repository, that does not come along
)

var (
	errHistory = errors.New("these commits are not whole, or not in a form that Workmate knows")
	errWide    = errors.New("these commits have more files or folders than Workmate can look through")
	errFormat  = errors.New("the repository of this project names its commits in another way, so they cannot go there")
	errPut     = errors.New("git did not take these commits in that project")
)

const (
	mostEntries = 300000 // names in all folders of all commits together
	mostName    = 4096   // characters, with its folders
)

// ReadHistory reads what "git cat-file --batch" says of all objects, after a line with the last commit.
// It works out each name anew, and keeps only what that commit leads to. It keeps parts of b.
func ReadHistory(b []byte) (*History, error) {
	tip, b, _ := bytes.Cut(b, []byte("\n"))
	h := &History{Tip: string(tip), all: map[string]object{}}
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte("\n"))
		f := strings.Split(string(line[:min(len(line), 100)]), " ")
		if len(f) != 3 {
			return nil, errHistory
		}
		size, err := strconv.ParseUint(f[2], 10, 31)
		if err != nil || int(size) >= len(rest) || rest[size] != '\n' {
			return nil, errHistory
		}
		x := object{f[1], rest[:size:size]}
		if b = rest[size+1:]; nameOf(x) != f[0] {
			return nil, errHistory
		}
		h.all[f[0]] = x
	}
	return h, h.walk()
}

func nameOf(x object) string {
	sum := sha1.New()
	io.WriteString(sum, x.kind+" "+strconv.Itoa(len(x.data))+"\x00")
	sum.Write(x.data)
	return hex.EncodeToString(sum.Sum(nil))
}

// walk goes from the last commit to all that it leads to, always in the same order.
func (h *History) walk() error {
	sum, taken := sha256.New(), map[string]bool{}
	take := func(id, kind string) ([]byte, bool) {
		x, there := h.all[id]
		if !there || x.kind != kind {
			return nil, false
		}
		if !taken[id] {
			taken[id] = true
			h.order = append(h.order, id)
			io.WriteString(sum, kind+" "+strconv.Itoa(len(x.data))+"\x00")
			sum.Write(x.data)
		}
		return x.data, true
	}
	type folder struct{ id, name string }
	folders, names, files, entries := map[folder]bool{}, map[string]bool{}, map[string]bool{}, 0
	seen := map[string]bool{h.Tip: true}
	for next := []string{h.Tip}; len(next) > 0; next = next[1:] {
		commit := next[0]
		b, ok := take(commit, "commit")
		if !ok {
			return errHistory
		}
		h.Commits++
		root, people := "", []byte(nil)
		for {
			line, rest, more := bytes.Cut(b, []byte("\n"))
			if !more && len(line) > 0 {
				return errHistory
			}
			b = rest
			if len(line) == 0 {
				break
			}
			if id, is := strings.CutPrefix(string(line), "tree "); is && root == "" {
				root = id
			} else if id, is := strings.CutPrefix(string(line), "parent "); is {
				if !seen[id] {
					seen[id] = true
					next = append(next, id)
				}
			} else {
				people = append(append(people, line...), '\n')
			}
		}
		h.Parts = append(h.Parts, Part{Commit: commit, Is: PartMessage, Text: b}, Part{Commit: commit, Is: PartPeople, Text: people})
		for in := []folder{{root, ""}}; len(in) > 0; {
			at := in[len(in)-1]
			if in = in[:len(in)-1]; folders[at] {
				continue
			}
			folders[at] = true
			b, ok := take(at.id, "tree")
			if !ok {
				return errHistory
			}
			for len(b) > 0 {
				line, rest, _ := bytes.Cut(b, []byte{0})
				mode, name, _ := strings.Cut(string(line[:min(len(line), mostName)]), " ")
				if len(rest) < sha1.Size || name == "" || strings.Contains(name, "/") {
					return errHistory
				}
				id := hex.EncodeToString(rest[:sha1.Size])
				b, name = rest[sha1.Size:], at.name+name
				if entries++; entries > mostEntries || len(name) >= mostName {
					return errWide
				}
				if !names[name] {
					names[name] = true
					h.Parts = append(h.Parts, Part{Commit: commit, Is: PartName, Name: name, Text: []byte(name)})
				}
				switch mode {
				case "40000":
					in = append(in, folder{id, name + "/"})
				case "160000":
					if !files[id] {
						files[id] = true
						h.Parts = append(h.Parts, Part{Commit: commit, Is: PartModule, Name: name})
					}
				case "100644", "100755", "100664", "120000":
					data, ok := take(id, "blob")
					if !ok {
						return errHistory
					}
					if !files[id] {
						files[id] = true
						h.Parts = append(h.Parts, Part{Commit: commit, Is: PartFile, Name: name, Text: data})
					}
				default:
					return errHistory
				}
			}
		}
	}
	sum.Sum(h.Sum[:0])
	return nil
}

// pack writes it in the form in which git takes objects.
func (h *History) pack(to io.Writer) error {
	sum := sha1.New()
	w := bufio.NewWriter(io.MultiWriter(to, sum))
	head := binary.BigEndian.AppendUint32([]byte("PACK\x00\x00\x00\x02"), uint32(len(h.order)))
	w.Write(head)
	z := zlib.NewWriter(w)
	for _, id := range h.order {
		x := h.all[id]
		n, first := len(x.data), byte(map[string]int{"commit": 1, "tree": 2, "blob": 3}[x.kind])<<4
		first, n = first|byte(n&15), n>>4
		for ; n > 0; n >>= 7 {
			w.WriteByte(first | 0x80)
			first = byte(n & 0x7f)
		}
		w.WriteByte(first)
		z.Reset(w)
		z.Write(x.data)
		if err := z.Close(); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := to.Write(sum.Sum(nil))
	return err
}

// asideName is what the folder is called in which git first puts objects that are not looked at yet. Git
// itself removes one that begins like this, some weeks later.
const asideName = "tmp_objdir-workmate-"

// ClearAside removes such a folder that a crash left, and nothing else.
func ClearAside(dir string) error {
	if !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), asideName) {
		return nil
	}
	return os.RemoveAll(dir)
}

// PutIn puts it in the repository of a folder, on a new branch, or changes nothing there. Git checks
// each object in a folder of its own first, of which it tells at with the place, and at the end with
// nothing. The files, settings, hooks and other branches of that repository do not count and do not
// change. Its errors have nothing of the history in them.
func (h *History) PutIn(ctx context.Context, repo, branch string, at func(dir string) error) (err error) {
	defer turn(repo)()
	where, err := run(ctx, repo, "rev-parse", "--path-format=absolute", "--git-path", "objects", "--show-object-format")
	if err != nil {
		return err
	}
	objects, format, _ := strings.Cut(strings.ReplaceAll(where, "\r\n", "\n"), "\n")
	if format != "sha1" {
		return errFormat
	}
	a, done, err := besides(ctx, repo, "", "", "")
	if err != nil {
		return err
	}
	defer done()
	dir, err := os.MkdirTemp(objects, asideName)
	if err != nil {
		return errPut
	}
	if err := at(dir); err != nil {
		os.RemoveAll(dir)
		return err
	}
	defer func() {
		if ClearAside(dir) == nil {
			at("")
		}
	}()
	r, w := io.Pipe()
	go func() { w.CloseWithError(h.pack(w)) }()
	err = feedWith(ctx, append(slices.Clone(a.env), "GIT_OBJECT_DIRECTORY="+dir), a.dir, r, nil, "index-pack", "--stdin", "--strict")
	r.Close()
	if err != nil {
		return errPut
	}
	moved, err := moveIn(filepath.Join(dir, "pack"), filepath.Join(objects, "pack"))
	if err == nil {
		_, err = run(ctx, repo, "update-ref", "refs/heads/"+branch, h.Tip, strings.Repeat("0", len(h.Tip)))
	}
	if err != nil {
		for _, x := range moved {
			os.Remove(x)
		}
		return errPut
	}
	return nil
}

// moveIn moves the files of a pack, and the one by which git finds it as the last. One that is there
// already is the same, so that stays.
func moveIn(from, to string) (moved []string, err error) {
	list, err := os.ReadDir(from)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(to, 0o777); err != nil {
		return nil, err
	}
	slices.SortStableFunc(list, func(a, b os.DirEntry) int {
		last := func(x os.DirEntry) int { return map[bool]int{true: 1}[filepath.Ext(x.Name()) == ".idx"] }
		return last(a) - last(b)
	})
	for _, x := range list {
		into := filepath.Join(to, x.Name())
		if _, err := os.Lstat(into); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(from, x.Name()), into); err != nil {
			return moved, err
		}
		moved = append(moved, into)
	}
	return moved, nil
}
