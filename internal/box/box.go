// Package box runs agents in a sandbox: a container without a network, without
// any folder of this computer, and with one way out that the app watches.
package box

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed image
var files embed.FS

const (
	memory    = "4g"
	processes = "1000"
	startTime = 40 * time.Second
	buildTime = 20 * time.Minute
)

// answerTime is how long Docker and WSL may take for a question that needs no
// work. Only a test changes it.
var answerTime = 20 * time.Second

// Login is the folder that only the agent itself can read, and MCP the file
// that tells Claude Code about the tools of Workmate.
const (
	Login = "/login"
	Work  = "/work"
	MCP   = "/opt/box/mcp.json"
)

// Engine is Docker on this computer.
type Engine struct {
	Name  string // in front of what it makes; empty is "workmate"
	Image string // what its images are called; empty is "workmate-sandbox"

	finding sync.Mutex // held while it looks for Docker
	making  sync.Mutex // held while it makes the image, which can take minutes
	mu      sync.Mutex // for these two, so that nobody waits long for them
	path    []string   // the command, with what comes before the arguments
	image   string
}

// ErrGone says that somebody took the image away since it was made.
var ErrGone = errors.New("the image of the sandbox is gone from Docker")

// ErrNone says that this computer cannot run a sandbox.
var ErrNone = errors.New("the sandbox needs Docker, which does not answer on this computer")

func (e *Engine) name() string {
	if e.Name == "" {
		return "workmate"
	}
	return e.Name
}

func (e *Engine) images() string {
	if e.Image == "" {
		return "workmate-sandbox"
	}
	return e.Image
}

// find looks for a Docker that answers. On Windows it can also be inside WSL.
func (e *Engine) find(ctx context.Context) ([]string, error) {
	e.finding.Lock()
	defer e.finding.Unlock()
	if path, _ := e.known(); path != nil {
		return path, nil
	}
	found := func(cmd ...string) ([]string, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.path = cmd
		return cmd, nil
	}
	works := func(cmd ...string) bool {
		ctx, cancel := context.WithTimeout(ctx, answerTime)
		defer cancel()
		c := exec.CommandContext(ctx, cmd[0], append(cmd[1:len(cmd):len(cmd)], "version", "--format", "{{.Server.Os}}")...)
		c.WaitDelay = time.Second
		quiet(c)
		out, err := c.Output()
		return err == nil && strings.TrimSpace(string(out)) == "linux"
	}
	if p, err := exec.LookPath("docker"); err == nil && works(p) {
		return found(p)
	}
	if runtime.GOOS == "windows" {
		if wsl, err := exec.LookPath("wsl.exe"); err == nil {
			short, cancel := context.WithTimeout(ctx, answerTime)
			c := exec.CommandContext(short, wsl, "--list", "--quiet")
			c.WaitDelay = time.Second
			quiet(c)
			list, _ := c.Output()
			cancel()
			for _, d := range strings.Fields(strings.ReplaceAll(string(list), "\x00", "")) {
				if cmd := []string{wsl, "-d", d, "-u", "root", "--exec", "docker"}; !strings.HasPrefix(d, "docker-desktop") && works(cmd...) {
					return found(cmd...)
				}
			}
		}
	}
	return nil, ErrNone
}

// known gives the Docker that was found and the image that is there, or nothing
// as long as nobody looked.
func (e *Engine) known() (path []string, image string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.path, e.image
}

func (e *Engine) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path, err := e.find(ctx)
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, path[0], append(path[1:len(path):len(path)], args...)...)
	c.WaitDelay = 5 * time.Second
	quiet(c)
	return c, nil
}

func run(c *exec.Cmd, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	var out, problem bytes.Buffer
	if c.Stdout == nil {
		c.Stdout = &out
	}
	c.Stderr = &problem
	if err := c.Run(); err != nil {
		text := strings.TrimSpace(problem.String())
		if len(text) > 1500 {
			text = "… " + strings.ToValidUTF8(text[len(text)-1500:], "")
		}
		return nil, fmt.Errorf("%s (%w)", text, err)
	}
	return out.Bytes(), nil
}

// pack packs the files of the image, and names them by what is in them.
func pack() ([]byte, string) {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	list, _ := files.ReadDir("image")
	for _, f := range list {
		data, _ := files.ReadFile("image/" + f.Name())
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		t.WriteHeader(&tar.Header{Name: f.Name(), Mode: 0o755, Size: int64(len(data))})
		t.Write(data)
	}
	t.Close()
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(sum[:6])
}

// Latest is what the image of this version is called. It asks Docker nothing.
func (e *Engine) Latest() string {
	_, version := pack()
	return e.images() + ":" + version
}

// Prepare makes sure that the image is there. The first time that takes some
// minutes, because it downloads the agents. It calls begins, if there is one,
// once it knows that the image has to be made.
func (e *Engine) Prepare(ctx context.Context, begins func()) error {
	data, version := pack()
	image := e.images() + ":" + version
	if _, err := e.find(ctx); err != nil {
		return err
	}
	e.making.Lock()
	defer e.making.Unlock()
	if _, there := e.known(); there == image {
		return nil
	}
	short, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	if _, err := run(e.command(short, "image", "inspect", "--format", "{{.Id}}", image)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		} else if short.Err() != nil {
			return ErrNone // it hangs, so it would not make the image either
		}
		if begins != nil {
			begins()
		}
		ctx, cancel := context.WithTimeout(ctx, buildTime)
		defer cancel()
		c, err := e.command(ctx, "build", "--quiet", "--tag", image, "-")
		if err != nil {
			return err
		}
		c.Stdin = bytes.NewReader(data)
		if _, err := run(c, nil); err != nil {
			return fmt.Errorf("the sandbox could not be built: %w", err)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.image = image
	return nil
}

// Clean removes the images of earlier versions, more than a gigabyte each.
// Docker keeps one that a sandbox still uses; that goes a next time.
func (e *Engine) Clean(ctx context.Context) error {
	_, version := pack()
	out, err := run(e.command(ctx, "image", "ls", "--filter", "reference="+e.images(), "--format", "{{.Repository}}:{{.Tag}}"))
	if err != nil {
		return err
	}
	var bad []error
	gone := false
	for _, image := range strings.Fields(string(out)) {
		name, tag, _ := strings.Cut(image, ":")
		if name != e.images() || tag == version || tag == "<none>" {
			continue
		}
		if _, err := run(e.command(ctx, "image", "rm", image)); err != nil {
			bad = append(bad, err)
			continue
		}
		gone = true
	}
	// What Docker keeps of a build holds on to the files as well. Only steps of
	// this image have these words. The last steps go first, as they stand on the
	// others.
	for _, word := range []string{"opt.box", "workmate-sandbox"} {
		if gone {
			if _, err := run(e.command(ctx, "builder", "prune", "--all", "--force", "--filter", "description~="+word)); err != nil {
				bad = append(bad, err)
			}
		}
	}
	return errors.Join(bad...)
}

// Box is one running sandbox.
type Box struct {
	engine *Engine
	name   string
	run    *exec.Cmd
	stdin  io.Closer
	over   chan struct{}
	once   sync.Once
	secret string

	giving sync.Mutex
	given  map[string][32]byte // the skills that have files there, with a hash of those
}

// Start starts a sandbox for a session, with the sign-in of an account. Both
// keep their files from one time to the next.
func (e *Engine) Start(ctx context.Context, session, account string, gate *Gate) (*Box, error) {
	volumes := []string{"--volume", e.name() + "-login-" + account + ":" + Login}
	if session != "" {
		volumes = append(volumes, "--volume", e.volume(session)+":"+Work)
	}
	return e.start(ctx, e.name()+"-"+strings.ToLower(rand.Text()[:12]), volumes, gate)
}

// start starts a sandbox with this name. With more come its volumes.
func (e *Engine) start(ctx context.Context, name string, more []string, gate *Gate) (*Box, error) {
	if err := e.Prepare(ctx, nil); err != nil {
		return nil, err
	}
	_, image := e.known()
	b := &Box{engine: e, name: name, over: make(chan struct{}), secret: rand.Text()}
	gate.Secret = b.secret
	args := []string{"run", "--rm", "--interactive", "--name", b.name, "--pull", "never", "--log-driver", "none",
		"--network", "none", "--cap-drop", "ALL", "--cap-add", "SETUID", "--cap-add", "SETGID", "--cap-add", "KILL",
		"--security-opt", "no-new-privileges", "--pids-limit", processes, "--memory", memory, "--memory-swap", memory,
		"--read-only", "--tmpfs", "/tmp:exec,mode=1777,size=2g"}
	args = append(args, more...)
	// Not with ctx: the sandbox lives as long as its agent.
	c, err := e.command(context.WithoutCancel(ctx), append(args, image)...)
	if err != nil {
		return nil, err
	}
	stdin, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var problem bytes.Buffer
	c.Stderr = &problem
	if err := c.Start(); err != nil {
		return nil, err
	}
	b.run, b.stdin = c, stdin
	m := newMux(stdin)
	go func() {
		m.read(stdout)
		c.Wait()
		close(b.over)
	}()
	s := &http.Server{Handler: gate, ReadHeaderTimeout: time.Minute}
	if gate.Private != nil {
		s.ErrorLog = silent
	}
	go s.Serve(m)
	select {
	case <-m.hello:
		return b, nil
	case <-b.over:
		if strings.Contains(strings.ToLower(problem.String()), "no such image") {
			e.mu.Lock()
			if e.image == image {
				e.image = "" // so that the next look asks Docker again
			}
			e.mu.Unlock()
			return nil, ErrGone
		}
		return nil, fmt.Errorf("the sandbox did not start: %s", strings.TrimSpace(problem.String()))
	case <-time.After(startTime):
		b.Close()
		return nil, errors.New("the sandbox did not start in time")
	case <-ctx.Done():
		b.Close()
		return nil, ctx.Err()
	}
}

func (e *Engine) volume(session string) string { return e.name() + "-session-" + session }

// ---- Private threads ----

// The sandbox of a private thread shares nothing with another one. All that Docker has of it
// carries its ID and nothing else that says something about it, and the names of ordinary
// sandboxes never look like these. Docker makes a volume that is missing by itself, so whether
// a thread is whole is looked at first.

var (
	// ErrTaken says that Docker already has something under the ID of a new private thread.
	ErrTaken = errors.New("there is something of a private thread with this ID already")
	// ErrNotWhole says that something of a private thread is gone, or that it never began.
	ErrNotWhole = errors.New("the sandbox of this private thread is not whole, so it does not go on")
	// ErrNotIn says that the chosen files are not in the sandbox. It never says which or why.
	ErrNotIn = errors.New("the chosen files did not get into the sandbox")
	// ErrOpen says that a gate has no mark of a private thread.
	ErrOpen = errors.New("the way out of this sandbox is not closed")
)

const privateMark = "-private-"

// PrivateNames names all that Docker can have of a private thread, whether it is there or not:
// the sandbox while it runs, and what stays of it.
func (e *Engine) PrivateNames(id string) (sandbox string, volumes []string) {
	sandbox = e.name() + privateMark + id
	return sandbox, []string{sandbox + "-work", sandbox + "-login"}
}

// privates lists what Docker has of private threads, by ID.
func (e *Engine) privates(ctx context.Context) (map[string][]string, error) {
	all, before := map[string][]string{}, e.name()+privateMark
	for _, ask := range [][]string{
		{"ps", "--all", "--filter", "name=" + before, "--format", "{{.Names}}"},
		{"volume", "ls", "--filter", "name=" + before, "--format", "{{.Name}}"},
	} {
		out, err := run(e.command(ctx, ask...))
		if err != nil {
			return nil, err
		}
		for _, name := range strings.Fields(string(out)) {
			if rest, ok := strings.CutPrefix(name, before); ok { // Docker also finds it in the middle
				id, _, _ := strings.Cut(rest, "-")
				all[id] = append(all[id], name)
			}
		}
	}
	return all, nil
}

// Privates gives the IDs of all private threads of which Docker still has something, also of
// those that a crash left halfway.
func (e *Engine) Privates(ctx context.Context) ([]string, error) {
	all, err := e.privates(ctx)
	return slices.Sorted(maps.Keys(all)), err
}

// MakePrivate makes the volumes of a new private thread. If something is there under its ID,
// that stays as it is, and nothing is made.
func (e *Engine) MakePrivate(ctx context.Context, id string) error {
	all, err := e.privates(ctx)
	if err != nil {
		return err
	} else if len(all[id]) > 0 {
		return ErrTaken
	}
	_, volumes := e.PrivateNames(id)
	for _, v := range volumes {
		if _, err := run(e.command(ctx, "volume", "create", v)); err != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			return errors.Join(err, e.ForgetPrivate(ctx, id))
		}
	}
	return nil
}

// StartPrivate starts the sandbox of a private thread, with only its own volumes. What a crash
// left running of it ends first.
func (e *Engine) StartPrivate(ctx context.Context, id string, gate *Gate) (*Box, error) {
	if gate == nil || gate.Private == nil {
		return nil, ErrOpen
	}
	all, err := e.privates(ctx)
	if err != nil {
		return nil, err
	}
	name, volumes := e.PrivateNames(id)
	if slices.ContainsFunc(volumes, func(v string) bool { return !slices.Contains(all[id], v) }) {
		return nil, ErrNotWhole
	}
	if slices.Contains(all[id], name) {
		if _, err := run(e.command(ctx, "rm", "--force", name)); err != nil {
			return nil, err
		}
	}
	more := []string{"--volume", volumes[1] + ":" + Login, "--volume", volumes[0] + ":" + Work}
	// Docker can be set up to give each container the proxy of this computer.
	for _, v := range []string{"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		more = append(more, "--env", v+"=", "--env", strings.ToLower(v)+"=")
	}
	return e.start(ctx, name, more, gate)
}

// ForgetPrivate removes all that Docker has of a private thread, also what a crash left. An
// error means that something can still be there; then it can be done again.
func (e *Engine) ForgetPrivate(ctx context.Context, id string) error {
	all, err := e.privates(ctx)
	if err != nil {
		return err
	}
	name, volumes := e.PrivateNames(id)
	if slices.Contains(all[id], name) {
		if _, err := run(e.command(ctx, "rm", "--force", name)); err != nil {
			return err
		}
	}
	var bad error
	for _, v := range volumes {
		if slices.Contains(all[id], v) {
			_, err := run(e.command(ctx, "volume", "rm", "--force", v))
			bad = errors.Join(bad, err)
		}
	}
	if bad != nil {
		return bad
	}
	if all, err = e.privates(ctx); err == nil && len(all[id]) > 0 {
		err = errors.New("something of a private thread is still there")
	}
	return err
}

// Chosen is a file that a person chose for a private thread. Open gives what is in it, and an
// error in the place of its end if that is not what the person chose.
type Chosen struct {
	Name string
	Size int64
	Open func() (io.ReadCloser, error)
}

const (
	Files     = Work + "/files" // each chosen file is in a folder there with its number
	MaxChosen = 100 << 20       // bytes in one of them
	mostFiles = 20
)

// takeFiles puts the files in their place as a whole, or not at all.
const takeFiles = `set -e; umask 022; cd /work; [ ! -e files ]; rm -rf .files; mkdir .files
tar --extract --no-same-owner --directory .files; [ "$(ls -A .files | wc -l)" = "$1" ]; mv -T .files files`

// Fill puts the files of a private thread in its sandbox. They go there from where they are,
// without a copy on this computer, and their names are only in what goes through that pipe.
func (b *Box) Fill(ctx context.Context, list []Chosen) error {
	if len(list) > mostFiles {
		return fmt.Errorf("%w: there are more than %d", ErrNotIn, mostFiles)
	}
	for i, f := range list {
		if f.Name == "" || f.Name == "." || f.Name == ".." || len(f.Name) > 255 || strings.ContainsAny(f.Name, "/\x00") || !utf8.ValidString(f.Name) {
			return fmt.Errorf("%w: file %d has a name that cannot be used there", ErrNotIn, i+1)
		} else if f.Size < 0 || f.Size > MaxChosen {
			return fmt.Errorf("%w: file %d is larger than %d MB", ErrNotIn, i+1, MaxChosen>>20)
		}
	}
	c, err := b.Command(ctx, "/", "/bin/bash", "-c", takeFiles, "take", fmt.Sprint(len(list)))
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	c.Stdin = r
	var bad error
	packed := make(chan struct{})
	go func() { bad = packChosen(w, list); w.CloseWithError(bad); close(packed) }()
	_, err = run(c, nil)
	r.Close()
	<-packed
	if bad != nil && !errors.Is(bad, io.ErrClosedPipe) {
		return bad
	} else if err != nil { // what tar says can have a name in it
		return ErrNotIn
	}
	return nil
}

func packChosen(w io.Writer, list []Chosen) error {
	t := tar.NewWriter(w)
	for i, f := range list {
		if err := t.WriteHeader(&tar.Header{Name: fmt.Sprintf("%d/%s", i+1, f.Name), Mode: 0o644, Size: f.Size}); err != nil {
			return io.ErrClosedPipe
		}
		in, err := f.Open()
		if err != nil {
			return fmt.Errorf("%w: file %d: %w", ErrNotIn, i+1, err)
		}
		n, err := io.Copy(t, in)
		in.Close()
		if errors.Is(err, io.ErrClosedPipe) {
			return err
		} else if err == nil && n != f.Size {
			err = errors.New("it is not whole")
		}
		if err != nil {
			return fmt.Errorf("%w: file %d: %w", ErrNotIn, i+1, err)
		}
	}
	return t.Close()
}

const begun = Login + "/.workmate-begun" // no command of the agent can write there

// Begun notes that a private thread has all that it begins with. Without that it never goes on.
func (b *Box) Begun(ctx context.Context) error {
	_, err := run(b.exec(ctx, "login", "/", nil, "/usr/bin/touch", begun))
	return err
}

// HasBegun reports whether that was noted.
func (b *Box) HasBegun(ctx context.Context) bool {
	_, err := run(b.exec(ctx, "login", "/", nil, "/usr/bin/test", "-f", begun))
	return err == nil
}

// Over reports whether the sandbox ended.
func (b *Box) Over() bool {
	select {
	case <-b.over:
		return true
	default:
		return false
	}
}

// Close ends the sandbox and everything in it. The files stay.
func (b *Box) Close() {
	b.once.Do(func() {
		b.stdin.Close() // its relay sees that, and is the first process
		go func() {
			select {
			case <-b.over:
			case <-time.After(5 * time.Second):
				run(b.engine.command(context.Background(), "kill", b.name))
			}
		}()
	})
}

// Agent makes the command that runs an agent, as the user with the sign-in.
func (b *Box) Agent(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	proxy := "http://agent:" + b.secret + "@127.0.0.1:3128"
	env = append([]string{"HTTPS_PROXY=" + proxy, "HTTP_PROXY=" + proxy, "https_proxy=" + proxy, "http_proxy=" + proxy, "LANG=C.UTF-8"}, env...)
	return b.exec(ctx, "login", dir, env, args...)
}

// Command makes a command that runs as the agent's own commands do.
func (b *Box) Command(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	return b.exec(ctx, "work", dir, nil, args...)
}

func (b *Box) exec(ctx context.Context, who, dir string, env []string, args ...string) (*exec.Cmd, error) {
	all := []string{"exec", "--interactive", "--user", "0:0", "--workdir", dir}
	for _, e := range env {
		all = append(all, "--env", e)
	}
	return b.engine.command(ctx, append(append(all, b.name, "/opt/box/enter", who), args...)...)
}

// TakeIn gives the session its own copy of a repository, if it has none yet.
// The bundle comes from the real one, in which nothing changes.
func (b *Box) TakeIn(ctx context.Context, folder, commit, branch, name, email, origin string, bundle func(io.Writer) error) error {
	c, err := b.Command(ctx, "/", "/opt/box/take-in", folder, commit, branch, name, email, origin)
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	c.Stdin = r
	var bad error
	made := make(chan struct{})
	go func() { bad = bundle(w); w.CloseWithError(bad); close(made) }()
	_, err = run(c, nil)
	r.Close()
	<-made
	if bad != nil && !errors.Is(bad, io.ErrClosedPipe) {
		return bad
	}
	return err
}

// Folder makes a folder for several copies.
func (b *Box) Folder(ctx context.Context, name string) error {
	_, err := run(b.Command(ctx, "/", "mkdir", "-p", Work+"/"+name))
	return err
}

// Only reports whether a folder holds nothing besides these names.
func (b *Box) Only(ctx context.Context, folder string, names []string) (bool, error) {
	out, err := run(b.Command(ctx, "/", "ls", "-A", Work+"/"+folder))
	for _, n := range strings.Fields(string(out)) {
		if !slices.Contains(names, n) {
			return false, err
		}
	}
	return true, err
}

// Skills is where the files of skills are in a sandbox, by the name of the skill.
const Skills = "/tmp/skills"

// Give makes these the files in the sandbox that commands can read and run, but not
// change. The names begin with that of a skill, with "/". A skill that is the same as
// before is not touched, and without a difference nothing runs in the sandbox.
func (b *Box) Give(ctx context.Context, all map[string]string) error {
	b.giving.Lock()
	defer b.giving.Unlock()
	names, sums := slices.Sorted(maps.Keys(all)), map[string][32]byte{}
	for _, name := range names {
		skill, _, _ := strings.Cut(name, "/")
		sum := sums[skill]
		sums[skill] = sha256.Sum256(fmt.Appendf(sum[:], "%q %q", name, all[name]))
	}
	var t bytes.Buffer
	w := tar.NewWriter(&t)
	for _, name := range names {
		skill, _, _ := strings.Cut(name, "/")
		if b.given[skill] == sums[skill] {
			continue
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(all[name]))}); err != nil {
			return err
		}
		io.WriteString(w, all[name])
	}
	if err := w.Close(); err != nil {
		return err
	}
	gone := []string{}
	for skill := range b.given {
		if _, stays := sums[skill]; !stays {
			gone = append(gone, skill)
		}
	}
	if len(gone) == 0 && maps.Equal(b.given, sums) {
		return nil
	}
	return b.skills(ctx, &t, gone, sums)
}

// Take takes the files of these skills away again, and leaves the others alone.
func (b *Box) Take(ctx context.Context, skills []string) error {
	b.giving.Lock()
	defer b.giving.Unlock()
	left := maps.Clone(b.given)
	maps.DeleteFunc(left, func(skill string, _ [32]byte) bool { return slices.Contains(skills, skill) })
	if len(left) == len(b.given) {
		return nil
	}
	var none bytes.Buffer
	if err := tar.NewWriter(&none).Close(); err != nil {
		return err
	}
	return b.skills(ctx, &none, skills, left)
}

// skills changes those files, after which these are there. If that fails, nobody knows
// what is there, and the next time all of it counts as changed.
func (b *Box) skills(ctx context.Context, files io.Reader, gone []string, then map[string][32]byte) error {
	c, err := b.engine.command(ctx, append([]string{"exec", "--interactive", "--user", "0:0", b.name, "/opt/box/skills"}, gone...)...)
	if err != nil {
		return err
	}
	c.Stdin = files
	if _, err := run(c, nil); err != nil {
		then = maps.Clone(then)
		maps.Copy(then, b.given)
		for skill := range then {
			then[skill] = [32]byte{}
		}
		b.given = then
		return err
	}
	b.given = then
	return nil
}

// Has reports whether the session has its copy already.
func (b *Box) Has(ctx context.Context, folder string) bool {
	_, err := run(b.Command(ctx, "/", "test", "-d", Work+"/"+folder+"/.git"))
	return err == nil
}

// Keep commits all that is in a copy. That is work of the other side of the
// wall like any other.
func (b *Box) Keep(ctx context.Context, folder string) error {
	_, err := run(b.Command(ctx, Work+"/"+folder, "/bin/bash", "-c", `rm -f .git/index.lock; git add -A && { git diff --cached --quiet || git -c commit.gpgSign=false commit -q --no-verify -m "Work of this session"; }`))
	return err
}

// Clean reports whether nothing would be lost with the files of the session:
// all is committed, and the app has those commits.
func (b *Box) Clean(ctx context.Context, folder, since string) (bool, error) {
	out, err := run(b.Command(ctx, "/", "/opt/box/clean", folder, since))
	return strings.TrimSpace(string(out)) == "clean", err
}

// Forget removes the files of a session. Its sandbox must have ended.
func (e *Engine) Forget(ctx context.Context, session string) error {
	_, err := run(e.command(ctx, "volume", "rm", "--force", e.volume(session)))
	return err
}

const maxBundle = 1 << 30

// GiveBack writes the commits since a known one as a bundle. It reports
// whether there were any. The bundle was made by the other side of the wall,
// so whoever reads it must not trust it.
func (b *Box) GiveBack(ctx context.Context, folder, since string, w io.Writer) (bool, error) {
	c, err := b.Command(ctx, "/", "/opt/box/give-back", folder, since)
	if err != nil {
		return false, err
	}
	l := &limited{w: w, left: maxBundle}
	c.Stdout = l
	_, err = run(c, nil)
	return l.left < maxBundle, err
}

type limited struct {
	w    io.Writer
	left int64
}

func (l *limited) Write(p []byte) (int, error) {
	if l.left -= int64(len(p)); l.left < 0 {
		return 0, errors.New("too much at once")
	}
	return l.w.Write(p)
}

// Real tells where a path in the sandbox really leads, for the agent.
func (b *Box) Real(ctx context.Context, path string) (string, error) {
	out, err := run(b.exec(ctx, "login", "/", nil, "/usr/bin/realpath", "--canonicalize-missing", "--", path))
	return strings.TrimSuffix(string(out), "\n"), err
}

// Put writes a file in the sandbox, for the commands of the agent.
func (b *Box) Put(ctx context.Context, dir, name string, from io.Reader) error {
	c, err := b.Command(ctx, "/", "/bin/bash", "-c", `mkdir -p "$1" && cat > "$1/.new" && mv -T "$1/.new" "$1/$2"`, "put", dir, name)
	if err != nil {
		return err
	}
	c.Stdin = from
	_, err = run(c, nil)
	return err
}

// drop removes folders by their names in another one. A folder in them that is
// read-only is made writable first. No link is followed, also not in the place
// of one of these folders, and only folders change: a file can have a second
// name elsewhere.
const drop = `[ -d "$1" ] && [ ! -L "$1" ] || exit 0
chmod u+rwx "$1" 2>/dev/null; cd -P -- "$1" || exit; shift; bad=0
for name; do
  [ -L "$name" ] || [ ! -d "$name" ] || find -P "./$name" -type d ! -perm -700 -exec chmod u+rwx {} \; 2>/dev/null
  rm -rf -- "./$name" || bad=1
done
exit $bad`

// Drop removes folders in a folder of the sandbox, as a command of the agent
// could, and leaves what else is there.
func (b *Box) Drop(ctx context.Context, dir string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	_, err := run(b.Command(ctx, "/", append([]string{"/bin/bash", "-c", drop, "drop", dir}, names...)...))
	return err
}

// Get reads a file as a command of the agent could, so never the sign-in.
func (b *Box) Get(ctx context.Context, path string, most int64, to io.Writer) error {
	c, err := b.Command(ctx, "/", "/bin/bash", "-c", `[ -f "$1" ] || { echo "there is no such file" >&2; exit 1; }; cat -- "$1"`, "get", path)
	if err != nil {
		return err
	}
	l := &limited{w: to, left: most}
	c.Stdout = l
	_, err = run(c, nil)
	if l.left < 0 {
		return errors.New("this file is too large")
	}
	return err
}
