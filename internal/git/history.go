package git

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/adler32"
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
	Sum string

	all   map[string][]byte // by name: what it is and how large, a new line, and then the object itself
	order []string          // what goes along, each once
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
	h := &History{Tip: string(tip), all: map[string][]byte{}}
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte("\n"))
		id, about, _ := strings.Cut(string(line[:min(len(line), 100)]), " ")
		_, n, _ := strings.Cut(about, " ")
		size, err := strconv.Atoi(n)
		if err != nil || size < 0 || size >= len(rest) || rest[size] != '\n' {
			return nil, errHistory
		}
		name := sha1.New()
		io.WriteString(name, about+"\x00")
		name.Write(rest[:size])
		if hex.EncodeToString(name.Sum(nil)) != id {
			return nil, errHistory
		}
		h.all[id], b = b[len(id)+1:len(line)+1+size], rest[size+1:]
	}
	return h, h.walk()
}

// walk goes from the last commit to all that it leads to, always in the same order.
func (h *History) walk() error {
	sum, commit, entries := sha256.New(), "", 0
	seen := map[string]bool{}
	first := func(what string) bool { // of its kind, which is the first letter
		was := seen[what]
		seen[what] = true
		return !was
	}
	take := func(id, kind string) (b []byte, ok bool) {
		x := h.all[id]
		if !bytes.HasPrefix(x, []byte(kind+" ")) {
			return nil, false
		}
		if first("o" + id) {
			h.order = append(h.order, id)
			sum.Write(x)
		}
		_, b, _ = bytes.Cut(x, []byte("\n"))
		return b, true
	}
	add := func(is int, name string, text []byte) { h.Parts = append(h.Parts, Part{commit, is, name, text}) }
	for next := []string{h.Tip}; len(next) > 0; next = next[1:] {
		commit = next[0]
		if !first("c" + commit) {
			continue
		}
		b, ok := take(commit, "commit")
		if !ok {
			return errHistory
		}
		h.Commits++
		about, message, _ := bytes.Cut(b, []byte("\n\n"))
		root, people := "", []byte(nil)
		for line := range bytes.Lines(about) {
			if is, id, _ := strings.Cut(strings.TrimSuffix(string(line), "\n"), " "); is == "tree" && root == "" {
				root = id
			} else if is == "parent" {
				next = append(next, id)
			} else {
				people = append(people, line...)
			}
		}
		if len(root) != 2*sha1.Size {
			return errHistory
		}
		add(PartMessage, "", message)
		add(PartPeople, "", people)
		for in := []string{root + ":"}; len(in) > 0; { // the name of a folder, and where it is
			at := in[len(in)-1]
			if in = in[:len(in)-1]; !first("t" + at) {
				continue
			}
			id, where, _ := strings.Cut(at, ":")
			b, ok := take(id, "tree")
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
				b, name = rest[sha1.Size:], where+name
				if entries++; entries > mostEntries || len(name) >= mostName {
					return errWide
				}
				if first("n" + name) {
					add(PartName, name, []byte(name))
				}
				switch mode {
				case "40000":
					in = append(in, id+":"+name+"/")
				case "160000":
					if first("m" + id) {
						add(PartModule, name, nil)
					}
				case "100644", "100755", "100664", "120000":
					data, ok := take(id, "blob")
					if !ok {
						return errHistory
					}
					if first("f" + id) {
						add(PartFile, name, data)
					}
				default:
					return errHistory
				}
			}
		}
	}
	h.Sum = string(sum.Sum(nil))
	return nil
}

// pack writes it in the form in which git takes objects.
func (h *History) pack(to io.Writer) error {
	sum := sha1.New()
	w := bufio.NewWriter(io.MultiWriter(to, sum))
	w.Write(binary.BigEndian.AppendUint32([]byte("PACK\x00\x00\x00\x02"), uint32(len(h.order))))
	z, _ := flate.NewWriter(w, flate.DefaultCompression)
	for _, id := range h.order {
		about, b, _ := bytes.Cut(h.all[id], []byte("\n"))
		n, first := len(b), byte(1+strings.Index("ctb", string(about[:1])))<<4 // commit, tree, blob
		first, n = first|byte(n&15), n>>4
		for ; n > 0; n >>= 7 {
			w.WriteByte(first | 0x80)
			first = byte(n & 0x7f)
		}
		w.WriteByte(first)
		w.WriteString("\x78\x9c") // each one in the form of zlib
		z.Reset(w)
		z.Write(b)
		z.Close()
		w.Write(binary.BigEndian.AppendUint32(nil, adler32.Checksum(b)))
	}
	w.Flush() // each error of before comes here again, or git misses the end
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
	if err == nil {
		err = os.MkdirAll(to, 0o777)
	}
	for _, last := range []bool{false, true} {
		for _, x := range list {
			into := filepath.Join(to, x.Name())
			if _, none := os.Lstat(into); err != nil || none == nil || last != strings.HasSuffix(into, ".idx") {
				continue
			}
			if err = os.Rename(filepath.Join(from, x.Name()), into); err == nil {
				moved = append(moved, into)
			}
		}
	}
	return moved, err
}
