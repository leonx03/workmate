package release

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// How the owner makes the draft of the night a release: cmd/workmate-release. All that is
// done at GitHub goes through gh, and by the number of the draft, because two drafts can
// have one name. Each step can be cut off: what was done is seen at the next start.

const (
	listFile   = "release.json" // in a draft, before it is signed
	signedFile = Signed         // takes its place
	madeBy     = "github-actions[bot]"
	signer     = "https://github.com/" + Repo + "/.github/workflows/release.yml@refs/heads/main"
	inRepo     = "repos/" + Repo + "/"
	uploads    = "https://uploads.github.com/" + inRepo

	another  = "the next night brings a new one, or the button of the workflow release at GitHub"
	shortest = 12 // letters in a password
	tries    = 3
	longCall = 15 * time.Minute // for one call of gh, with a slow connection
)

// Exit codes.
const (
	exitDone   = 0
	exitOff    = 1 // nothing to release, or the owner stopped
	exitCannot = 2
)

// Owner is that program, with all that it needs of the outside.
type Owner struct {
	Session func() bool // whether a session started it
	Window  bool        // whether a person can type here, and sees what it says
	Out     io.Writer
	Line    func(ask string) (string, error)
	Secret  func(ask string) ([]byte, error) // without showing what is typed
	GH      func(ctx context.Context, out io.Writer, args ...string) error
	Dir     string // for the key
	Temp    string // a folder that is not there yet, which the caller takes away

	cost cost // only another one in tests
	keys func() (Keys, error)
}

// errOff ends it without a complaint.
type errOff string

func (e errOff) Error() string { return string(e) }

// Run is the whole program. It gives the exit code.
func (o *Owner) Run(ctx context.Context, args []string) int {
	err := o.may(args)
	if err == nil {
		err = o.run(ctx)
	}
	if off := errOff(""); errors.As(err, &off) {
		o.say("\n%s", off)
		return exitOff
	} else if err != nil {
		o.say("\nThis cannot go on: %s", tidy(err.Error()))
		return exitCannot
	}
	return exitDone
}

// may comes before anything else.
func (o *Owner) may(args []string) error {
	switch {
	case o.Session():
		return errors.New("a session started this, and only the owner of the project releases; use a window of your own")
	case !o.Window:
		return errors.New("this asks for a password, so it needs a window in which a person types")
	case len(args) > 0:
		return errors.New("this takes no words; it asks for what it needs")
	}
	return nil
}

func (o *Owner) say(form string, args ...any) { fmt.Fprintf(o.Out, form+"\n", args...) }

func (o *Owner) run(ctx context.Context) error {
	if o.cost == (cost{}) {
		o.cost = usualCost
	}
	if o.keys == nil {
		o.keys = Trusted
	}
	file, err := o.key()
	if file == nil || err != nil {
		return err
	}
	own, err := parse(file.Keys)
	if err != nil {
		return err
	}
	if trusted, err := o.keys(); err != nil && !errors.Is(err, ErrNoKey) {
		return err
	} else if !trusted[file.Name].Equal(own[file.Name]) {
		o.say("\nThis program does not know your key yet, and then the apps do not either.")
		o.lines(file.Keys)
		return errOff("Nothing was released.")
	}
	if err := os.Mkdir(o.Temp, 0o700); err != nil {
		return err
	}
	d, last, err := o.find(ctx)
	if err != nil {
		return err
	}
	l, err := o.check(ctx, d, Keys{file.Name: own[file.Name]})
	if err != nil {
		return err
	}
	if err := o.show(l, last); err != nil {
		return err
	}
	signed, err := o.sign(l, file)
	if err != nil {
		return err
	}
	return o.publish(ctx, d, last, l, signed)
}

// ---- The keys ----

// key gives the key file to sign with. The first time it makes both, and gives nothing.
func (o *Owner) key() (*keyFile, error) {
	at := filepath.Join(o.Dir, mainKey+".key")
	f, err := readKey(at)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			err = fmt.Errorf("%s: %w", at, err)
		}
		return f, err
	}
	o.say("There is no key to sign with at %s", at)
	where, err := o.Line("If you have a key file, type where it is. If you never made one, press Enter: ")
	if err != nil {
		return nil, err
	}
	if where = path(where); where != "" {
		if f, err = readKey(where); err != nil {
			err = fmt.Errorf("%s: %w", where, err)
		}
		return f, err
	}
	if k, err := o.keys(); err == nil && len(k) > 0 {
		return nil, errors.New("Workmate has its keys already, and apps refuse what a new one signs; look for the file of the spare key")
	} else if err != nil && !errors.Is(err, ErrNoKey) {
		return nil, err
	}
	return nil, o.first(at)
}

func (o *Owner) first(at string) error {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	if inRepository(o.Dir) {
		return fmt.Errorf("%s: %w", o.Dir, errInside)
	}
	o.say(`
This makes two keys: one to release with, and a spare one for when that is lost. Each
has a password of its own, of %d letters or more. Nobody can get a password back.`, shortest)
	word, err := o.choose("Password of the key: ", nil)
	if err != nil {
		return err
	}
	defer clear(word)
	var spareAt string
	for spareAt == "" {
		dir, err := o.Line("\nFolder for the spare key, such as that of a USB stick: ")
		if err != nil {
			return err
		}
		if dir = path(dir); dir == "" {
			return errOff("Stopped. No key was made.")
		}
		if why := o.unfit(dir); why != "" {
			o.say("%s", why)
			continue
		}
		spareAt = filepath.Join(dir, "workmate-release-"+spareKey+".key")
		if _, err := os.Lstat(spareAt); !errors.Is(err, os.ErrNotExist) {
			o.say("There is a key already, and it is never overwritten: %s", spareAt)
			spareAt = ""
		}
	}
	spare, err := o.choose("Password of the spare key: ", word)
	if err != nil {
		return err
	}
	defer clear(spare)
	o.say("\nThis takes some seconds.")
	line, err := makeKeys(at, spareAt, word, spare, o.cost)
	if err != nil {
		return fmt.Errorf("no key was made: %w", err)
	}
	o.say("\nBoth keys are made.\n  The key:        %s\n  The spare key:  %s\nKeep the spare one in another place than this computer.", at, spareAt)
	o.lines(line)
	return nil
}

// unfit says why a folder is not for the spare key.
func (o *Owner) unfit(dir string) string {
	st, err := os.Stat(dir)
	own, e := os.Stat(o.Dir)
	switch {
	case !filepath.IsAbs(dir):
		return `Type the whole name of the folder, with the drive or the first "/".`
	case err != nil || !st.IsDir():
		return "That folder is not there."
	case e != nil || os.SameFile(st, own):
		return "That is where the key itself is. Choose another place."
	case inRepository(dir):
		return "That folder is in a repository, and a key never goes in one."
	}
	return ""
}

func (o *Owner) choose(ask string, not []byte) ([]byte, error) {
	for {
		word, err := o.Secret(ask)
		if err != nil {
			return nil, err
		}
		switch {
		case len(word) == 0:
			return nil, errOff("Stopped. No key was made.")
		case utf8.RuneCount(word) < shortest:
			o.say("That is too short: %d letters or more.", shortest)
		case not != nil && bytes.Equal(word, not):
			o.say("That is the password of the other key. Choose another one.")
		default:
			again, err := o.Secret("Once more: ")
			if err != nil {
				return nil, err
			}
			same := bytes.Equal(word, again)
			clear(again)
			if same {
				return word, nil
			}
			o.say("These two are not the same.")
		}
		clear(word)
	}
}

func (o *Owner) lines(keys string) {
	o.say("Give these lines to a session, for internal/release/keys.go. They are public:\n")
	for one := range strings.SplitSeq(keys, ",") {
		o.say("  %s", one)
	}
	o.say("\nOnce Workmate has them, build this program again and start it to release.")
}

// path takes off what a window puts around a name that is dragged into it.
func path(s string) string { return strings.Trim(strings.TrimSpace(s), `"'`) }

// ---- The draft ----

type asset struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // uploaded, unless it was cut off
	Size  int64  `json:"size"`
}

type draft struct {
	ID        int64     `json:"id"`
	Draft     bool      `json:"draft"`
	Tag       string    `json:"tag_name"`
	Target    string    `json:"target_commitish"`
	Published time.Time `json:"published_at"`
	Page      string    `json:"html_url"`
	Name      string    `json:"name"` // the title
	Body      string    `json:"body"`
	Author    struct {
		Login string `json:"login"`
	} `json:"author"`
	Assets []asset `json:"assets"`
}

func (d *draft) asset(name string) *asset {
	for i := range d.Assets {
		if d.Assets[i].Name == name {
			return &d.Assets[i]
		}
	}
	return nil
}

// GitHub is gh, as the person signed it in. What would send it elsewhere, or let it show
// each request, is taken out of its environment.
func GitHub(ctx context.Context, out io.Writer, args ...string) error {
	return GitHubReads(ctx, nil, out, args...)
}

// GitHubReads is GitHub with something for gh to read. Nobody else can see that, as they can
// see its arguments.
func GitHubReads(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	program, err := exec.LookPath("gh")
	if err != nil {
		return fmt.Errorf("this needs gh, the program of GitHub, signed in as the owner: %w", err)
	}
	c := exec.CommandContext(ctx, program, args...)
	c.Env = append(slices.DeleteFunc(os.Environ(), func(s string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(s), "=")
		return slices.Contains([]string{"GH_HOST", "GH_REPO", "GH_DEBUG", "DEBUG", "GH_FORCE_TTY", "CLICOLOR_FORCE"}, name)
	}), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	var said bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = in, out, &said
	if err := c.Run(); err != nil {
		if text := strings.TrimSpace(said.String()); text != "" {
			return errors.New(text)
		}
		return err
	}
	return nil
}

func (o *Owner) gh(ctx context.Context, out io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, longCall)
	defer cancel()
	return o.GH(ctx, out, args...)
}

// api asks GitHub something. With pages the answer is more than one list.
func (o *Owner) api(ctx context.Context, each func(*json.Decoder) error, args ...string) error {
	var b bytes.Buffer
	if err := o.gh(ctx, &b, append([]string{"api", "--hostname", "github.com"}, args...)...); err != nil {
		return err
	}
	if each == nil {
		return nil
	}
	in := json.NewDecoder(&b)
	for {
		if err := each(in); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("the answer of GitHub cannot be read: %w", err)
		}
	}
}

func missing(err error) bool { return err != nil && strings.Contains(err.Error(), "HTTP 404") }

// releases gives the drafts and the newest release.
func (o *Owner) releases(ctx context.Context) (drafts []draft, last *draft, err error) {
	var all []draft
	if err := o.api(ctx, func(in *json.Decoder) error {
		var page []draft
		err := in.Decode(&page)
		all = append(all, page...)
		return err
	}, inRepo+"releases?per_page=100", "--paginate"); err != nil {
		return nil, nil, err
	}
	high := int64(0)
	for i, d := range all {
		n, err := Number(d.Tag)
		switch {
		case err != nil:
		case d.Draft && d.Author.Login == madeBy:
			drafts = append(drafts, d)
		case !d.Draft && n > high:
			high, last = n, &all[i]
		}
	}
	return drafts, last, nil
}

// fresh refuses what is no step forward: never two releases of one name, and never one
// that is lower than what there is.
func (o *Owner) fresh(ctx context.Context, tag string, last *draft) error {
	n, err := Number(tag)
	if err != nil {
		return err
	}
	if last != nil {
		if before, err := Number(last.Tag); err != nil || n <= before {
			return fmt.Errorf("the draft %s is not newer than the release %s", tag, last.Tag)
		}
	}
	if err := o.api(ctx, nil, inRepo+"git/ref/tags/"+tag); err == nil {
		return fmt.Errorf("the name %s is used already, by a tag; the next draft gets another name", tag)
	} else if !missing(err) {
		return err
	}
	return nil
}

// find gives the newest draft and the newest release.
func (o *Owner) find(ctx context.Context) (*draft, *draft, error) {
	o.say("Looking at GitHub.")
	may := false
	if err := o.api(ctx, func(in *json.Decoder) error {
		var repo struct {
			Permissions struct {
				Push bool `json:"push"`
			} `json:"permissions"`
		}
		err := in.Decode(&repo)
		may = may || repo.Permissions.Push
		return err
	}, strings.TrimSuffix(inRepo, "/")); err != nil {
		return nil, nil, err
	}
	if !may {
		return nil, nil, errors.New("gh is signed in here with an account that does not see drafts; sign in as the owner with: gh auth login")
	}
	drafts, last, err := o.releases(ctx)
	if err != nil {
		return nil, nil, err
	}
	since := "There is no release yet."
	if last != nil {
		since = fmt.Sprintf("The newest release is %s, of %s.", last.Tag, last.Published.Format("2 January 2006"))
	}
	if len(drafts) == 0 {
		return nil, nil, errOff("There is no draft to release. " + since + "\nGitHub makes a draft at night, if something changed for people.")
	}
	// The highest name first. Of two with one name, that which was signed before and cut
	// off, because a nightly run leaves that one alone.
	rank := func(d draft) (n, signed int64) {
		n, _ = Number(d.Tag)
		if d.asset(signedFile) != nil {
			signed = 1
		}
		return n, signed
	}
	slices.SortFunc(drafts, func(a, b draft) int {
		an, as := rank(a)
		bn, bs := rank(b)
		return slices.Compare([]int64{bn, bs, b.ID}, []int64{an, as, a.ID})
	})
	d := drafts[0]
	for _, x := range drafts[1:] {
		if x.asset(signedFile) != nil {
			o.say("There is also an older draft that was signed and never released: %s. You can delete it at GitHub.", x.Tag)
		}
	}
	return &d, last, o.fresh(ctx, d.Tag, last)
}

// fetch gets one file of the draft, and tells what it is.
func (o *Owner) fetch(ctx context.Context, a *asset, to string) (c Content, err error) {
	f, err := os.Create(to)
	if err != nil {
		return c, err
	}
	sum := sha256.New()
	err = o.gh(ctx, io.MultiWriter(f, sum), "api", "--hostname", "github.com", "-H", "Accept: application/octet-stream", fmt.Sprintf("%sreleases/assets/%d", inRepo, a.ID))
	st, e := f.Stat()
	if err = errors.Join(err, e, f.Close()); err != nil {
		return c, fmt.Errorf("%s: %w", a.Name, err)
	}
	return Content{Size: st.Size(), Sum: hex.EncodeToString(sum.Sum(nil))}, nil
}

// small gets one of the two lists.
func (o *Owner) small(ctx context.Context, a *asset, to string) ([]byte, error) {
	if a.State != "uploaded" || a.Size > 4*MaxList {
		return nil, fmt.Errorf("%s is not right", a.Name)
	}
	if _, err := o.fetch(ctx, a, to); err != nil {
		return nil, err
	}
	return os.ReadFile(to)
}

// attested asks for a proof that our workflow made this file, on main, from this commit
// and on a computer of GitHub.
func (o *Owner) attested(ctx context.Context, name, file, commit string) error {
	err := o.gh(ctx, io.Discard, "attestation", "verify", file, "--hostname", "github.com", "--repo", Repo, "--cert-identity", signer,
		"--source-ref", "refs/heads/main", "--source-digest", commit, "--deny-self-hosted-runners")
	if err != nil {
		return fmt.Errorf("%s has no proof that GitHub built it from main: %w", name, err)
	}
	return nil
}

// check looks at each file of the draft, and gives its list. A draft that was cut off
// after its release.json was gone has only release.signed: then that has to be of our key.
func (o *Owner) check(ctx context.Context, d *draft, own Keys) (*List, error) {
	if !commitForm.MatchString(d.Target) {
		return nil, errors.New("the draft does not say of which commit it is")
	}
	var l *List
	if a := d.asset(listFile); a != nil {
		at := filepath.Join(o.Temp, listFile)
		b, err := o.small(ctx, a, at)
		if err != nil {
			return nil, err
		}
		if err := o.attested(ctx, listFile, at, d.Target); err != nil {
			return nil, err
		}
		l = &List{}
		if err := json.Unmarshal(b, l); err != nil {
			return nil, fmt.Errorf("%s cannot be read: %w", listFile, err)
		}
		if err := l.right(); err != nil {
			return nil, err
		}
	} else if a := d.asset(signedFile); a != nil {
		b, err := o.small(ctx, a, filepath.Join(o.Temp, "before"))
		if err != nil {
			return nil, err
		}
		if l, err = Open(b, own); err != nil {
			return nil, fmt.Errorf("the draft was signed before, but not with this key: %w", err)
		}
		o.say("This draft was signed before, and not released yet.")
	} else {
		return nil, errors.New("the draft is not whole: it has no list; " + another)
	}
	if l.Version != d.Tag || l.Commit != d.Target {
		return nil, errors.New("the list is of another release than the draft")
	}
	for _, a := range d.Assets {
		if a.Name != listFile && a.Name != signedFile && !slices.ContainsFunc(l.Files, func(f File) bool { return f.Name == a.Name }) {
			return nil, fmt.Errorf("the draft has a file that is not in its list: %s", tidy(a.Name))
		}
	}
	for _, f := range l.Files { // all of them, before a long download
		if strings.EqualFold(f.Name, listFile) { // that one goes away before the release
			return nil, fmt.Errorf("the list has itself in it, as %s", f.Name)
		}
		if a := d.asset(f.Name); a == nil || a.State != "uploaded" {
			return nil, fmt.Errorf("the draft is not whole: %s is not there; %s", f.Name, another)
		}
	}
	o.say("Checking the %d files of %s.", len(l.Files), d.Tag)
	for i, f := range l.Files {
		at := filepath.Join(o.Temp, fmt.Sprintf("file%d", i))
		c, err := o.fetch(ctx, d.asset(f.Name), at)
		if err != nil {
			return nil, err
		}
		if c != f.Content {
			return nil, fmt.Errorf("%s is another file than the list says", f.Name)
		}
		if err := o.attested(ctx, f.Name, at, l.Commit); err != nil {
			return nil, err
		}
		os.Remove(at) // the next ones need the room
		o.say("  %s is right", f.Name)
	}
	return l, nil
}

// plain is a text that shows as what it is: one line, and nothing in it that is not seen
// or turns the text around.
func plain(s string) bool { return s != "" && s == Line(s) }

// tidy is for what others wrote and that is no part of the list, such as an error.
func tidy(s string) string {
	before := ' '
	return strings.Map(func(r rune) rune {
		if r != '\n' && !shows(r, before) {
			r = '?'
		}
		before = r
		return r
	}, s)
}

// show says all that is signed. Who wrote a pull request can change its title until the
// draft is made, so each line is there, with a number, and one that hides something ends it.
func (o *Owner) show(l *List, last *draft) error {
	o.say("\nWorkmate %s, from commit %s of %s", l.Version, l.Commit, l.Time.UTC().Format("2 January 2006, 15:04 UTC"))
	if last == nil {
		o.say("This is the first release.")
	} else {
		o.say("The release before it is %s, of %s.", last.Tag, last.Published.Format("2 January 2006"))
	}
	o.say("\nFiles:")
	for _, f := range l.Files {
		if !plain(f.For) || !plain(f.System) {
			return fmt.Errorf("what the list says of %s does not show as it is", f.Name)
		}
		o.say("  %s: %s, %s, %d bytes", f.Name, f.For, f.System, f.Size)
	}
	// The newest last, so that it stands just above the question.
	for i, n := range slices.Backward(l.News) {
		if (i == 0) != (n.Version == l.Version) {
			return errors.New("what is new does not begin with this release")
		}
		o.say("\nNew in %s:", n.Version)
		at := 0
		for _, part := range []struct {
			head  string
			lines []string
		}{{"New", n.New}, {"Repaired", n.Fixed}} {
			for _, line := range part.lines {
				if at++; !plain(line) {
					return fmt.Errorf("a line of what is new in %s has something in it that does not show: %s", n.Version, tidy(line))
				}
				o.say("  %3d. %s: %s", at, part.head, line)
			}
		}
	}
	if len(l.News) == 0 {
		return errors.New("the list does not say what is new")
	}
	o.say("\nWho wrote a change also wrote its line here. Read each of them before you sign.")
	return nil
}

func (o *Owner) sign(l *List, file *keyFile) ([]byte, error) {
	for i := range tries {
		word, err := o.Secret(fmt.Sprintf("\nPassword of the key %q, to release %s (only Enter stops): ", file.Name, l.Version))
		if err != nil {
			return nil, err
		}
		if len(word) == 0 {
			break
		}
		key, err := file.open(word)
		clear(word)
		if errors.Is(err, errPassword) {
			if o.say("That is not the password."); i == tries-1 {
				return nil, errOff("Nothing was signed or released.")
			}
			continue
		} else if err != nil {
			return nil, err
		}
		defer clear(key)
		signed, err := Sign(*l, file.Name, key)
		if err != nil {
			return nil, err
		}
		_, err = Open(signed, Keys{file.Name: key.Public().(ed25519.PublicKey)})
		return signed, err
	}
	return nil, errOff("Stopped. Nothing was signed or released.")
}

// ---- The release ----

func (o *Owner) look(ctx context.Context, id int64) (*draft, error) {
	var d draft
	err := o.api(ctx, func(in *json.Decoder) error { return in.Decode(&d) }, fmt.Sprintf("%sreleases/%d", inRepo, id))
	if missing(err) {
		return nil, errors.New("the draft is gone: GitHub made a new one meanwhile; start again")
	}
	return &d, err
}

// unchanged reports whether these are still the files that were checked.
func unchanged(was, now *draft, l *List) error {
	if !now.Draft {
		return errors.New("the draft became a release meanwhile")
	}
	same := now.Tag == was.Tag && now.Target == was.Target
	for _, f := range l.Files {
		a, b := was.asset(f.Name), now.asset(f.Name)
		same = same && b != nil && *a == *b // another content is another number
	}
	for _, a := range now.Assets {
		same = same && (a.Name == listFile || a.Name == signedFile || was.asset(a.Name) != nil)
	}
	if !same {
		return errors.New("the draft changed while you looked at it; start again")
	}
	return nil
}

func (o *Owner) remove(ctx context.Context, a *asset) error {
	return o.api(ctx, nil, "--method", "DELETE", fmt.Sprintf("%sreleases/assets/%d", inRepo, a.ID))
}

// edit changes the draft itself. What it sends goes through a file, because the text can be
// longer than a command on Windows. The name of the tag has to be there each time, or
// GitHub takes it away.
func (o *Owner) edit(ctx context.Context, id int64, fields map[string]any) error {
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	at := filepath.Join(o.Temp, "fields.json")
	if err := os.WriteFile(at, b, 0o600); err != nil {
		return err
	}
	return o.api(ctx, nil, "--method", "PATCH", "-H", "Content-Type: application/json", fmt.Sprintf("%sreleases/%d", inRepo, id), "--input", at)
}

// publish brings the draft to what it has to be, step by step, and skips what was done
// before it was cut off. The signature is made in the same way each time. The title and the
// text come from the list and from the release before it, as they were shown, and never
// from the draft.
func (o *Owner) publish(ctx context.Context, was, before *draft, l *List, signed []byte) error {
	d, err := o.look(ctx, was.ID)
	if err != nil {
		return err
	}
	if err := unchanged(was, d, l); err != nil {
		return err
	}
	back := filepath.Join(o.Temp, "back")
	// An answer that fails is not another signature: it can be the only list of the draft.
	is := func(a *asset) (bool, error) {
		if a.State != "uploaded" || a.Size != int64(len(signed)) {
			return false, nil
		}
		b, err := o.small(ctx, a, back)
		return bytes.Equal(b, signed), err
	}
	if a := d.asset(signedFile); a != nil {
		same, err := is(a)
		if err != nil {
			return err
		}
		if !same { // half, or of another key
			if err := o.remove(ctx, a); err != nil {
				return err
			}
			if d, err = o.look(ctx, was.ID); err != nil {
				return err
			}
			if d.asset(signedFile) != nil { // somebody else's, that nobody compared
				return errors.New("the signature in the draft changed; start again")
			}
		}
	}
	if d.asset(signedFile) == nil {
		at := filepath.Join(o.Temp, signedFile)
		if err := os.WriteFile(at, signed, 0o600); err != nil {
			return err
		}
		o.say("Putting the signature in the draft.")
		if err := o.api(ctx, nil, "--method", "POST", "-H", "Content-Type: application/octet-stream",
			fmt.Sprintf("%sreleases/%d/assets?name=%s", uploads, was.ID, signedFile), "--input", at); err != nil {
			return err
		}
		if d, err = o.look(ctx, was.ID); err != nil {
			return err
		}
		same := false
		if a := d.asset(signedFile); a != nil {
			if same, err = is(a); err != nil {
				return err
			}
		}
		if !same {
			return errors.New("GitHub gives back another signature than was sent; start again")
		}
	}
	good := *d.asset(signedFile)
	if a := d.asset(listFile); a != nil {
		if err := o.remove(ctx, a); err != nil {
			return err
		}
	}
	since := ""
	if before != nil {
		since = before.Tag
	}
	text := Page(l.News[0], since, l.Commit) // show looked whether that is of this release
	o.say("Setting its title and text.")
	if err := o.edit(ctx, was.ID, map[string]any{"tag_name": l.Version, "name": l.Version, "body": text}); err != nil {
		return err
	}
	// Once more, because a nightly run or another window can have changed it.
	if d, err = o.look(ctx, was.ID); err != nil {
		return err
	}
	if err := unchanged(was, d, l); err != nil {
		return err
	}
	if a := d.asset(signedFile); a == nil || *a != good || d.asset(listFile) != nil {
		return errors.New("the signature in the draft changed; start again")
	}
	if d.Name != l.Version || d.Body != text {
		return errors.New("GitHub gives back another title or text than was sent; start again")
	}
	_, last, err := o.releases(ctx)
	if err != nil {
		return err
	}
	if err := o.fresh(ctx, l.Version, last); err != nil {
		return err
	}
	o.say("Making it a release.")
	// With the title and text again, so that nothing can come between that look and this.
	failed := o.edit(ctx, was.ID, map[string]any{"tag_name": l.Version, "target_commitish": l.Commit, "name": l.Version, "body": text,
		"draft": false, "prerelease": false, "make_latest": "true"})
	// Looked at also after an error, because only the answer can have been lost.
	d, err = o.look(ctx, was.ID)
	switch {
	case err != nil:
		return fmt.Errorf("it is not sure whether this is a release now; start again to see it: %w", errors.Join(failed, err))
	case d.Draft && failed != nil:
		return failed
	case d.Draft:
		return errors.New("GitHub did not make it a release; start again")
	}
	o.say("\nWorkmate %s is released: %s", l.Version, tidy(d.Page))
	return nil
}
