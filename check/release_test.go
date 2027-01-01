//go:build check

package check

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/madeup"
	"github.com/leonx03/workmate/internal/mesh"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/replace"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/net/netns"
	"tailscale.com/tstest/integration/testcontrol"
)

// TestInstall replaces a real server in the real Docker, with the real workmate-update. It
// has a project, a volume and images with names of their own, but it works on the Docker of
// the whole computer. So it only runs where installMay says that this is fine: on a computer
// of GitHub that is thrown away, in the job linux-install.
const (
	installMay     = "WORKMATE_TEST_INSTALL"
	installProject = "workmate-install"
	installServer  = installProject + "-server"     // its image, as Compose calls it
	installVolume  = installProject + "_data"       // the same
	installKey     = "WORKMATE_TEST_INSTALL_KEY"    // the public key of this run, for workmate-update
	installNet     = "workmate-install-pc"          // the app, on the made-up network
	installTail    = "\nplays in the install test:" // and what, behind the end of a copy of this program
	installBroken  = "broken"                       // a version of the app that ends at once
)

// A copy of this program plays the app or workmate-update. The real update starts both by
// their file alone, so the file itself says which one it is.
func init() {
	self, err := os.Executable()
	if err != nil {
		return
	}
	f, err := os.Open(self)
	if err != nil {
		return
	}
	defer f.Close()
	b := make([]byte, 200)
	i, err := f.Stat()
	if err != nil {
		return
	}
	n, _ := f.ReadAt(b, max(0, i.Size()-int64(len(b))))
	switch _, plays, _ := strings.Cut(string(b[:n]), installTail); plays {
	case "":
	case "update":
		pub, err := hex.DecodeString(os.Getenv(installKey))
		if err != nil {
			log.Fatal(err)
		}
		ready.Keys = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }
		replace.Project = installProject
		os.Exit(replace.Main(os.Args[1:], nil, os.Stdout))
	default:
		os.Exit(installedApp(plays))
	}
}

// installedApp is the real app without its window.
func installedApp(version string) int {
	dir := os.Getenv("WORKMATE_DIR")
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(dir), "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
	}
	log.Print("app ", version, " begins")
	if version == installBroken {
		return 1
	}
	netns.SetEnabled(false) // the made-up network is on this computer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node := mesh.StartLater(ctx, filepath.Join(dir, "network"), installNet, func(string) {})
	defer node.Close()
	core, err := app.Open(app.Options{Dir: dir, Version: version, Client: node.Client(), Addrs: node.Addrs, Near: node, Network: node.State, Agent: &agent.Host{}, Close: cancel})
	if err != nil {
		log.Print(err)
		return 2
	}
	core.Run(ctx)
	log.Print("app ", version, " closes")
	return 0
}

// installCut is a docker command that comes before the real one. As long as there is a file
// with the name of a step, it ends the program that asks for that step the hard way, as a
// power cut would: after the step, or for up in the middle of it.
const installCut = `#!/bin/sh
real='REAL'; at='AT'
[ -f "$at" ] || exec "$real" "$@"
want=$(cat "$at")
case "$1:$*" in
load:*) step=load ;;
tag:*:before) step=keep ;;
tag:*) step=name ;;
compose:*" up -d --no-build --no-deps server") step=up ;;
exec:*" update quit") step=quit ;;
*) exec "$real" "$@" ;;
esac
its() { "$real" ps --quiet "$@" --filter label=com.docker.compose.project=PROJECT | wc -l; }
case "$want:$step" in
up-two:up | up-none:up)
  "$real" "$@" < /dev/null > /dev/null 2>&1 &
  pid=$!
  how=late
  while kill -0 $pid 2> /dev/null; do
    case $want in
    up-two) [ $(its --all) -gt 1 ] || continue ;;
    up-none) [ $(its) -eq 0 ] || continue ;;
    esac
    how=during
    break
  done
  pkill -9 -P $pid
  kill -9 $pid 2> /dev/null
  ;;
"$step:$step")
  "$real" "$@"
  how="after, with $?"
  ;;
*) exec "$real" "$@" ;;
esac
rm "$at"
echo "$how" > "$at.how"
kill -9 $PPID
`

type install struct {
	t       *testing.T
	dir     string // of all of it
	app     string // the place of the app
	running string // the release that it is
	env     []string
	key     ed25519.PrivateKey
	update  string // workmate-update
	control *testcontrol.Server
	files   map[string][]byte // each program and image once, packed
	first   same
	pcs     []string // what is on the network besides the server
	yaml    string   // compose.yaml, as it is at first
}

// same is what no update may change.
type same struct {
	Volume   string // with the moment that it was made
	Networks string
	Name     string // on the network of the person
	Node     string // what that network calls it; another key would make another one
	Key      string // the hash of its key for that network
	Known    string // the computers that it knows, with the hash of the key of each
}

func (w *install) docker(in string, args ...string) (string, error) {
	c := exec.Command("docker", args...)
	c.Stdin = strings.NewReader(in)
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w\n%s", args[0], err, bad.String())
	}
	return strings.TrimSpace(out.String()), nil
}

func (w *install) must(in string, args ...string) string {
	w.t.Helper()
	out, err := w.docker(in, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *install) compose(args ...string) []string {
	return append([]string{"compose", "--project-name", installProject, "--file", filepath.Join(w.dir, "server", "compose.yaml")}, args...)
}

// containers gives all of the server, also those that do not run.
func (w *install) containers() []string {
	w.t.Helper()
	return strings.Fields(w.must("", "ps", "--all", "--quiet", "--no-trunc", "--filter", "label=com.docker.compose.project="+installProject))
}

// file reads one of the volume through the container.
func (w *install) file(container, path string, to any) {
	w.t.Helper()
	in := tar.NewReader(strings.NewReader(w.must("", "cp", container+":"+path, "-")))
	_, err := in.Next()
	if err == nil {
		err = json.NewDecoder(in).Decode(to)
	}
	if err != nil {
		w.t.Fatalf("%s: %v", path, err)
	}
}

func (w *install) now(container string) (s same) {
	w.t.Helper()
	s.Volume = w.must("", "volume", "inspect", "--format", "{{.Name}} {{.CreatedAt}} {{.Mountpoint}}", installVolume)
	s.Networks = w.must("", "container", "inspect", "--format", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", container)
	for _, kv := range strings.Fields(w.must("", "container", "inspect", "--format", "{{range .Config.Env}}{{.}} {{end}}", container)) {
		if name, ok := strings.CutPrefix(kv, "WORKMATE_NAME="); ok {
			s.Name = name
		}
	}
	for _, n := range w.control.AllNodes() {
		if !slices.Contains(w.pcs, n.Hostinfo.Hostname()) {
			s.Node += fmt.Sprintf("%s %s ", n.StableID, n.Name)
		}
	}
	var state map[string][]byte
	w.file(container, "/data/network/tailscaled.state", &state)
	if len(state["_machinekey"]) == 0 {
		w.t.Fatal("the server has no key for its network")
	}
	sum := sha256.Sum256(state["_machinekey"])
	s.Key = hex.EncodeToString(sum[:])
	var known []struct {
		ID, Key  string
		Computer bool
	}
	w.file(container, "/data/devices.json", &known)
	for _, d := range known {
		if d.Computer {
			s.Known += d.ID + " " + d.Key + " "
		}
	}
	return s
}

func (w *install) status() (x server.UpdateState) {
	all, err := w.docker("", w.compose("ps", "--quiet", "server")...)
	if err != nil || all == "" {
		return
	}
	// Its code says how an update is doing, and that is in the text too.
	c := exec.Command("docker", "exec", strings.Fields(all)[0], "workmate-server", "update", "status")
	out, _ := c.Output()
	json.Unmarshal(out[max(0, bytes.IndexByte(out, '{')):], &x)
	return x
}

// works makes sure that this app is linked to a server of this image, that no update goes on
// there, and that nothing changed that may not.
func (w *install) works(version, image, commit string) {
	w.t.Helper()
	var x server.UpdateState
	what, end := "", time.Now().Add(time.Minute)
	for ; ; time.Sleep(500 * time.Millisecond) {
		x = w.status()
		all := w.containers()
		switch {
		case len(all) != 1:
			what = fmt.Sprintf("there are %d containers of the server", len(all))
		case len(x.Apps) != 1 || x.Apps[0].Version != version:
			what = "another app is linked, or none"
		case x.Phase == wire.UpdateGathering || x.Phase == wire.UpdateReady:
			what = "the sessions still rest"
		case x.Server != commit[:7]:
			what = "it is another server than " + commit[:7]
		default:
			if is := w.must("", "container", "inspect", "--format", "{{.Image}}", all[0]); is != image {
				w.t.Fatalf("the server has the image %s and not %s", is, image)
			}
			s := w.now(all[0])
			if w.first == (same{}) {
				w.first = s
			} else if s != w.first {
				w.t.Fatalf("an update changed what it may not. It was\n%+v\nand is\n%+v", w.first, s)
			}
			return
		}
		if time.Now().After(end) {
			w.t.Fatalf("app %s and image %s: %s\n%+v", version, image, what, x)
		}
	}
}

// updates runs workmate-update until it ends, or is ended.
func (w *install) updates(program string, words ...string) (code int, said string) {
	w.t.Helper()
	log := filepath.Join(w.dir, "said.txt") // a file, because the app can outlive this and hold a pipe
	f, err := os.Create(log)
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(w.t.Context(), 6*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, program, append(words, "-settings", filepath.Join(w.dir, "settings"), "-running", w.running)...)
	c.Env, c.Stdout, c.Stderr = w.env, f, f
	err = c.Run()
	f.Close()
	b, _ := os.ReadFile(log)
	if c.ProcessState == nil || ctx.Err() != nil {
		w.t.Fatalf("workmate-update did not end: %v\n%s", err, b)
	}
	return c.ProcessState.ExitCode(), string(b)
}

// play gives a copy of this program that plays something, packed too.
func (w *install) play(to, what string) {
	w.t.Helper()
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err == nil {
		b = append(b, installTail+what...)
		err = os.WriteFile(to, b, 0o700)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// offers makes a release, and puts it ready. It gives the exit code and what was said.
func (w *install) offers(version, commit string, app, image []byte) (int, string) {
	w.t.Helper()
	dir := filepath.Join(w.dir, "release-"+version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	number, err := release.Number(version)
	if err != nil {
		w.t.Fatal(err)
	}
	l := release.List{Repo: release.Repo, Version: version, Number: number, Commit: commit, Time: time.Now().UTC().Truncate(time.Second)}
	for _, f := range []struct {
		name, use, system string
		b                 []byte
	}{{"app.zst", ready.ForApp, ready.System, app}, {"update.zst", ready.ForUpdate, ready.System, w.files["update"]},
		{"server.tar.zst", ready.ForServer, "linux/amd64", image}} {
		whole, err := packed.OpenTo(f.b, 1<<30)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, f.name), f.b, 0o600)
		}
		if err != nil {
			w.t.Fatal(err)
		}
		of := func(b []byte) release.Content {
			sum := sha256.Sum256(b)
			return release.Content{Size: int64(len(b)), Sum: hex.EncodeToString(sum[:])}
		}
		inside := of(whole)
		l.Files = append(l.Files, release.File{Name: f.name, For: f.use, System: f.system, Content: of(f.b), Unpacked: &inside})
	}
	b, err := release.Sign(l, "test", w.key)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, release.Signed), b, 0o600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return w.updates(w.update, "-ready", "-release", filepath.Join(dir, release.Signed), "-app", w.app)
}

// goes replaces with what is ready, as the button does. With a step it is cut off there.
func (w *install) goes(cut string, want int, says string) {
	w.t.Helper()
	settings := filepath.Join(w.dir, "settings")
	b, err := os.ReadFile(filepath.Join(settings, "offer.json"))
	var x ready.Offer
	if err == nil {
		err = json.Unmarshal(b, &x)
	}
	if err != nil || !x.Docker {
		w.t.Fatalf("no release with a server is ready: %v", err)
	}
	at := filepath.Join(w.dir, "cut")
	if cut != "" {
		if err := os.WriteFile(at, []byte(cut), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	began := time.Now()
	code, said := w.updates(x.Program.Path, "-go", x.ID)
	how, _ := os.ReadFile(at + ".how")
	os.Remove(at + ".how")
	if code != want || !strings.Contains(said, says) || cut != "" && len(how) == 0 {
		w.t.Fatalf("cut %q (%s): it ended with %d and not %d, or did not say %q:\n%s", cut, how, code, want, says, said)
	}
	if cut != "" {
		w.t.Logf("✓ cut off at %s (%s), with containers of the server: %d", cut, strings.TrimSpace(string(how)), len(w.containers()))
	} else {
		w.t.Logf("  it ended with %d after %s", code, time.Since(began).Round(time.Second))
	}
}

func (w *install) names() []string {
	w.t.Helper()
	all := strings.Fields(w.must("", "image", "ls", "--filter", "reference="+installServer, "--format", "{{.Tag}}"))
	slices.Sort(all)
	return all
}

func (w *install) id(image string) string {
	w.t.Helper()
	return w.must("", "image", "inspect", "--format", "{{.Id}}", image)
}

// newInstall is a made-up network, and on it the folder of a person with the server. Nothing
// runs yet.
func newInstall(t *testing.T) *install {
	t.Helper()
	real, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	w := &install{t: t, dir: t.TempDir(), running: "2000.01.01", files: map[string][]byte{}, pcs: []string{installNet}}
	t.Logf("Docker %s, with its images in %s", w.must("", "version", "--format", "{{.Server.Version}}"), w.must("", "info", "--format", "{{.Driver}} {{.DriverStatus}}"))
	t.Logf("Compose %s", w.must("", "compose", "version", "--short"))
	ip := w.must("", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
	w.control = madeup.Network(t, ip, false)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	w.key = key

	// The folder of a person, with the compose.yaml of Workmate. Only the names in it are
	// others, and it leads to the made-up network.
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, x := range [][2]string{
		{"\nname: workmate\n", "\nname: " + installProject + "\n"},
		{"      context: .\n", "      context: " + root + "\n"},
		{"    environment:\n", "    environment:\n      WORKMATE_CONTROL_URL: " + w.control.HTTPTestServer.URL + "\n      TS_AUTHKEY: check\n"},
	} {
		if strings.Count(text, x[0]) != 1 {
			t.Fatalf("compose.yaml does not have %q once", x[0])
		}
		text = strings.Replace(text, x[0], x[1], 1)
	}
	at := filepath.Join(w.dir, "server", "compose.yaml")
	w.yaml = text
	w.writes(at, text, 0o600)
	w.writes(filepath.Join(w.dir, "bin", "docker"), strings.NewReplacer("REAL", real, "AT", filepath.Join(w.dir, "cut"), "PROJECT", installProject).Replace(installCut), 0o700)
	home := filepath.Join(w.dir, "home")
	w.writes(filepath.Join(home, "about.txt"), "the home of the app", 0o600)
	w.env = append(os.Environ(), "PATH="+filepath.Join(w.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"), "HOME="+home, "XDG_CONFIG_HOME="+home,
		"DOCKER_CONFIG="+cmp.Or(os.Getenv("DOCKER_CONFIG"), filepath.Join(os.Getenv("HOME"), ".docker")), // where the parts of docker can be, such as Compose
		"WORKMATE_CONTROL_URL="+w.control.HTTPTestServer.URL, "TS_AUTHKEY=check", installKey+"="+hex.EncodeToString(pub))
	return w
}

// writes makes a file, and its folder.
func (w *install) writes(path, text string, mode os.FileMode) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	} else if err := os.WriteFile(path, []byte(text), mode); err != nil {
		w.t.Fatal(err)
	}
}

// clean takes away all of the test in Docker.
func (w *install) clean() {
	w.docker("", w.compose("down", "--volumes")...)
	for _, tag := range w.names() {
		w.docker("", "image", "rm", "--force", installServer+":"+tag)
	}
}

// starts builds the server of before, and starts it. It gives the ID of its image.
func (w *install) starts(commit string) string {
	w.t.Helper()
	w.t.Setenv("WORKMATE_COMMIT", commit)
	w.must("", w.compose("up", "--build", "--detach")...)
	w.t.Setenv("WORKMATE_COMMIT", "") // what a person gave then is not there any more
	return w.must("", "container", "inspect", "--format", "{{.Image}}", w.containers()[0])
}

// builds makes the image of a version from this source, or from the lines that it gets.
func (w *install) builds(version, from string, more ...string) string {
	w.t.Helper()
	name, where := installServer+":"+version, "-"
	if from == "" {
		var err error
		if where, err = filepath.Abs(".."); err != nil {
			w.t.Fatal(err)
		}
	}
	w.must(from, slices.Concat([]string{"build", "--quiet", "--platform", "linux/amd64", "--provenance=false", "--sbom=false", "--tag", name}, more, []string{where})...)
	return w.id(name)
}

// saved is the image of a version as docker save gives it.
func (w *install) saved(version string) ([]byte, error) {
	w.t.Helper()
	tar := filepath.Join(w.dir, version+".tar")
	w.must("", "save", "--output", tar, installServer+":"+version)
	return os.ReadFile(tar)
}

// commit is a made-up one.
func commit(n int) string { return strings.Repeat(strconv.Itoa(n), 40) }

func TestInstall(t *testing.T) {
	if os.Getenv(installMay) != "1" {
		t.Skipf("it replaces a server in the real Docker of this computer, so it only runs on one that is thrown away. The job linux-install at GitHub has %s=1", installMay)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the job for this is on Linux")
	}
	madeup.Listens(t)
	step := func(format string, a ...any) { t.Helper(); t.Logf("✓ "+format, a...) }

	w := newInstall(t)
	text, at := w.yaml, filepath.Join(w.dir, "server", "compose.yaml")

	// The programs, before anything is started: Linux starts no file that is open to write.
	w.app, w.update = filepath.Join(w.dir, "app", "workmate"), filepath.Join(w.dir, "workmate-update")
	w.writes(w.app, "", 0o700)
	w.play(w.app, "one")
	w.play(w.update, "update")
	const five, six = "five", "six"
	for _, what := range []string{installBroken, five, six} {
		w.play(filepath.Join(w.dir, what), what)
	}

	// Two servers from this source, with other commits. The others are made of the second.
	w.clean()
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", w.compose("logs", "--tail", "40")...).CombinedOutput()
			b, _ := os.ReadFile(filepath.Join(w.dir, "app.log"))
			how, _ := os.ReadFile(filepath.Join(w.dir, "settings", "replace.json"))
			t.Logf("the server:\n%s\nthe app:\n%s\nreplace.json:\n%s", out, b[max(0, len(b)-4000):], how)
		}
		exec.Command("pkill", "-9", "-f", w.app).Run()
		w.clean()
	})
	old := w.starts(commit(1))
	w.must("", "tag", old, installServer+":mine") // a person did this
	ids := map[string]string{"2000.01.05": w.builds("2000.01.05", "", "--build-arg", "COMMIT="+commit(5), "--build-arg", "RELEASE=2000.01.05")}
	from := "FROM " + installServer + ":2000.01.05\n"
	ids["2000.01.02"] = w.builds("2000.01.02", from+"ENTRYPOINT [\"/no-such-program\"]\n")
	ids["2000.01.03"] = w.builds("2000.01.03", from+"ENTRYPOINT [\"/usr/bin/workmate-server\", \"no-such-word\"]\n")
	ids["2000.01.04"] = w.builds("2000.01.04", from+"LABEL made-for=four\n")
	ids["2000.01.06"] = w.builds("2000.01.06", from+"LABEL made-for=six\n")
	var wg sync.WaitGroup
	var mu sync.Mutex
	packs := func(name string, b []byte, err error) {
		wg.Go(func() {
			if err == nil {
				b, err = packed.Pack(b)
			}
			mu.Lock()
			defer mu.Unlock()
			if w.files[name] = b; err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
	for version := range ids {
		b, err := w.saved(version)
		packs(version, b, err)
	}
	for name, path := range map[string]string{"update": w.update, installBroken: "", five: "", six: ""} {
		b, err := os.ReadFile(cmp.Or(path, filepath.Join(w.dir, name)))
		packs(name, b, err)
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	// Else loading would bring nothing new.
	for version := range ids {
		w.must("", "image", "rm", installServer+":"+version)
	}
	step("the images are built, and only the old one is left in Docker")

	// The app of the person, linked to it.
	c := exec.Command(w.app)
	c.Env = append(slices.Clone(w.env), "WORKMATE_DIR="+filepath.Join(w.dir, "settings"))
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go c.Wait()
	for end := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
		out, err := w.docker("y\n", w.compose("exec", "-T", "server", "workmate-server", "approve")...)
		if strings.Contains(out, "Linked.") {
			break
		} else if time.Now().After(end) {
			t.Fatalf("the app does not come to the server: %v\n%s", err, out)
		}
	}
	w.works("one", old, commit(1))
	step("an app and a server from before the release work")

	// One that does not fit any more.
	w.writes(at, strings.Replace(text, "mem_limit: 256m", "mem_limit: 200m", 1), 0o600)
	if code, said := w.offers("2000.01.02", commit(2), w.files[five], w.files["2000.01.02"]); code != 2 || !strings.Contains(said, "does not have the limits that") {
		t.Fatalf("other limits in compose.yaml: %d\n%s", code, said)
	}
	if _, err := os.Stat(filepath.Join(w.dir, "settings", "offer.json")); err == nil {
		t.Fatal("it was put ready all the same")
	}
	w.writes(at, text, 0o600)
	step("with other limits in compose.yaml nothing is put ready")

	// More than it had when it was made: before it is ready, and after that.
	mounts := strings.Replace(text, "      - data:/data\n", "      - data:/data\n      - /var/run/docker.sock:/var/run/docker.sock\n", 1)
	if mounts == text {
		t.Fatal("compose.yaml has no line for the volume")
	}
	const another = "is not the one that Docker Compose would make now"
	made := w.containers()[0]
	stays := func() {
		t.Helper()
		w.works("one", old, commit(1))
		if is := w.containers()[0]; is != made {
			t.Fatal("the container was made again")
		} else if on := w.must("", "container", "inspect", "--format", "{{.State.Running}} {{.RestartCount}} {{len .Mounts}}", is); on != "true 0 1" {
			t.Fatalf("the container is not as it was: %s", on)
		}
	}
	w.writes(at, mounts, 0o600)
	if code, said := w.offers("2000.01.02", commit(2), w.files[five], w.files["2000.01.02"]); code != 2 || !strings.Contains(said, another) {
		t.Fatalf("an extra mount in compose.yaml: %d\n%s", code, said)
	}
	if _, err := os.Stat(filepath.Join(w.dir, "settings", "offer.json")); err == nil {
		t.Fatal("it was put ready all the same")
	}
	stays()
	w.writes(at, text, 0o600)
	if code, said := w.offers("2000.01.02", commit(2), w.files[five], w.files["2000.01.02"]); code != 0 {
		t.Fatalf("the server as it was made: %d\n%s", code, said)
	}
	w.writes(at, mounts, 0o600)
	w.goes("", 2, another)
	stays()
	w.writes(at, text, 0o600)
	step("with an extra mount in compose.yaml nothing is put ready, what was ready is refused, and the server keeps running")

	for _, x := range []struct{ version, app, what, says string }{
		{"2000.01.02", five, "a server that cannot begin goes back", "the new server does not work"},
		{"2000.01.03", five, "a server that ends again and again goes back", "the new server does not work"},
		{"2000.01.04", installBroken, "an app that does not work takes the server back too", "the new app ended by itself"},
	} {
		if code, said := w.offers(x.version, commit(int(x.version[9]-'0')), w.files[x.app], w.files[x.version]); code != 0 {
			t.Fatalf("%s: %d\n%s", x.version, code, said)
		}
		w.goes("", 5, x.says)
		w.works("one", old, commit(1))
		if is := w.id(installServer + ":before"); is != old {
			t.Fatalf("the old server is not kept: %s", is)
		}
		step("%s", x.what)
	}

	if code, said := w.offers("2000.01.05", commit(5), w.files[five], w.files["2000.01.05"]); code != 0 {
		t.Fatalf("%d\n%s", code, said)
	}
	for _, at := range []string{"keep", "name", "up-two", "up-none", "up"} {
		w.goes(at, -1, "")
		w.goes("", 5, "The last time was cut off")
		w.works("one", old, commit(1))
	}
	step("cut off while it replaces the server, the next start puts back what worked")

	w.goes("load", -1, "")
	w.works("one", old, commit(1))
	w.goes("", 0, "Done. The new version is there")
	w.running = "2000.01.05"
	w.works(five, ids["2000.01.05"], commit(5))
	if is, want := w.names(), []string{"2000.01.05", "before", "latest", "mine"}; !slices.Equal(is, want) {
		t.Fatalf("the images are called %v, not %v", is, want)
	} else if w.id(installServer+":before") != old {
		t.Fatal("the old server is not kept")
	}
	step("cut off after loading, the next start replaces the server and the app")

	if code, said := w.offers("2000.01.06", commit(6), w.files[six], w.files["2000.01.06"]); code != 0 {
		t.Fatalf("%d\n%s", code, said)
	}
	// Another service that somebody added is not started with it.
	w.writes(at, strings.Replace(text, "\nvolumes:\n", "\n  another:\n    image: "+installServer+":mine\nvolumes:\n", 1), 0o600)
	w.goes("quit", -1, "")
	w.goes("", 5, "The last time was cut off")
	w.works(five, ids["2000.01.06"], commit(5))
	w.goes("", 0, "Done. The new version is there")
	w.works(six, ids["2000.01.06"], commit(5))
	if is, want := w.names(), []string{"2000.01.06", "before", "latest", "mine"}; !slices.Equal(is, want) {
		t.Fatalf("the images are called %v, not %v", is, want)
	} else if w.id(installServer+":before") != ids["2000.01.05"] {
		t.Fatal("the server from before is not kept")
	}
	step("cut off while the old app closes, that one works with the new server; and then only the app is replaced")
}
