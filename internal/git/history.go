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
	"time"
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
	errWide    = errors.New("these commits have more files or folders, or longer names, than Workmate can look through")
	errFormat  = errors.New("the repository of this project names its commits in another way, so they cannot go there")
	errPut     = errors.New("git did not take these commits in that project")
	errUnsure  = errors.New("git did not say in time whether the branch is there; look in that project before you do it again")
)

const (
	// So it is known how much memory a history can take at most, whatever was sent.
	mostEntries = 300000   // names in all folders of all commits together, and parents
	mostObjects = 500000   // also those that nothing leads to
	mostNames   = 32 << 20 // characters of all those names together, each with its folders
	mostName    = 4096     // characters of one, with its folders. One that is longer is never cut, but refused
	mostHead    = 100      // what stands before an object: its name, its kind and its size
	idSize      = 2 * sha1.Size
)

// lastTime is what the last step gets, also if the time of all the rest is over.
var lastTime = 8 * time.Second

// ReadHistory reads what "git cat-file --batch" says of all objects, after a line with the last commit.
// It works out each name anew, and keeps only what that commit leads to. It keeps parts of b.
func ReadHistory(b []byte) (*History, error) {
	tip, b, _ := bytes.Cut(b, []byte("\n"))
	if len(tip) != idSize {
		return nil, errHistory
	}
	h := &History{Tip: string(tip), all: map[string][]byte{}}
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte("\n"))
		if len(line) > mostHead {
			return nil, errHistory
		} else if len(h.all) == mostObjects {
			return nil, errWide
		}
		id, about, _ := strings.Cut(string(line), " ")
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
	sum, commit, entries, names := sha256.New(), "", 0, 0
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
		leads := func(is string) (id string) { // as git reads it: first the tree, then the parents, and no more of those
			if line, rest, _ := bytes.Cut(about, []byte("\n")); len(line) == len(is)+idSize && bytes.HasPrefix(line, []byte(is)) {
				id, about = string(line[len(is):]), rest
			}
			return id
		}
		root := leads("tree ")
		for id := leads("parent "); id != ""; id = leads("parent ") {
			if entries++; entries > mostEntries {
				return errWide
			}
			next = append(next, id)
		}
		add(PartMessage, "", message)
		add(PartPeople, "", about)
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
				mode, last, _ := bytes.Cut(line, []byte(" "))
				if len(rest) < sha1.Size || len(last) == 0 || bytes.IndexByte(last, '/') >= 0 {
					return errHistory
				}
				long := len(where) + len(last)
				entries, names = entries+1, names+long
				if entries > mostEntries || long >= mostName || names > mostNames {
					return errWide
				}
				id, name := hex.EncodeToString(rest[:sha1.Size]), where+string(last)
				b = rest[sha1.Size:]
				if first("n" + name) {
					add(PartName, name, []byte(name))
				}
				switch string(mode) {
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
	over, err := turnUntil(ctx, repo)
	if err != nil {
		return err
	}
	defer over()
	a, done, err := besides(ctx, repo, "", "", "")
	if err != nil {
		return err
	}
	defer done()
	if a.format != "sha1" {
		return errFormat
	}
	dir, err := os.MkdirTemp(a.objects, asideName)
	if err != nil {
		return errPut
	}
	if err := at(dir); err != nil {
		os.RemoveAll(dir)
		return err
	}
	defer func() {
		ClearAside(dir)
		at("")
	}()
	r, w := io.Pipe()
	go func() { w.CloseWithError(h.pack(w)) }()
	// What git says of it can be long, and is not passed on.
	err = start(ctx, append(slices.Clone(a.env), "GIT_OBJECT_DIRECTORY="+dir), a.dir, r, nil, nil, "index-pack", "--stdin", "--strict")
	r.Close()
	if err != nil || ctx.Err() != nil {
		return errPut
	}
	moved, err := moveIn(filepath.Join(dir, "pack"), filepath.Join(a.objects, "pack"))
	if err == nil {
		if err = h.names(ctx, repo, "refs/heads/"+branch); err == nil || err == errUnsure {
			return err
		}
	}
	for _, x := range moved {
		os.Remove(x)
	}
	return errPut
}

// names makes the branch. From here on nothing breaks it off but a short time of its own, because the
// objects are there already. They have to stay with an errUnsure: then the branch can be there, or still
// come, as a git that was ended can leave another one that goes on.
func (h *History) names(ctx context.Context, repo, ref string) error {
	last := func(args ...string) (said string, late bool, err error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastTime)
		defer cancel()
		said, err = run(ctx, repo, args...)
		return said, ctx.Err() != nil, err
	}
	_, late, err := last("update-ref", ref, h.Tip, strings.Repeat("0", idSize))
	if err == nil {
		return nil
	}
	is, _, unknown := last("for-each-ref", "--format=%(objectname)", ref)
	if is == h.Tip {
		return nil
	} else if late || unknown != nil {
		return errUnsure
	}
	return err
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
