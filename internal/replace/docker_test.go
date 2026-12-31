package replace

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// Docker is made up here: a file, and only the commands that this program may give it. A
// real one is in check/release_test.go. The server in it is that of replace_test.go.

// dockerAt is the folder of the made-up Docker, for the processes of a test. Without it
// each question to Docker ends the process: then nothing had to ask.
const dockerAt = "WORKMATE_TEST_DOCKER"

type madeUp struct{ dir string }

// made is docker.json.
type made struct {
	Server, System, Host string
	Off, NoCompose, Full bool
	Wrong                bool              // what it loads is another image, with the right name
	ByList               bool              // it calls an image by its list, as containerd does
	Containers           int               // of the server
	Image                string            // of the container
	Images               map[string]string // IDs by name
	Does                 map[string]string // what the server in an image does, by ID; see renews
	Has, Wants           [][2]string       // what is different in the container and in compose.yaml
	Key                  string            // that the server knows
	Did                  []string          // what changed something
	Unknown              []string          // what this program may not ask
	Stops                bool              // the container is there and does not run
	Hash                 string            // of the service, when Compose made the container
	Net                  string            // how the network was made
	Real                 bool              // the server is that of real_test.go
}

const (
	itsFolder = "/home/me/workmate"
	itsHas    = `[{"Id":"c1","Name":"/workmate-server-1","Image":"IMAGE","State":{"Running":true},
"Config":{"Image":"workmate-server","Env":["PATH=/usr/bin","WORKMATE_NAME=workmate"],"Labels":{"com.docker.compose.project.working_dir":"/home/me/workmate","com.docker.compose.project.config_files":"/home/me/workmate/compose.yaml","com.docker.compose.config-hash":"HASH"}},
"HostConfig":{"Memory":268435456,"MemorySwap":268435456,"ReadonlyRootfs":true,"Privileged":false,"CapAdd":null,"CapDrop":["ALL"],"SecurityOpt":["no-new-privileges:true"],"PortBindings":{}},
"Mounts":[{"Type":"volume","Name":"workmate_data","Destination":"/data"}],"NetworkSettings":{"Networks":{"workmate_default":{}}}}]`
	itsWants = `{"name":"workmate","networks":{"default":{"name":"workmate_default","ipam":{}}},"services":{"server":{"build":{"context":"/home/me/workmate"},"cap_drop":["ALL"],"command":null,
"environment":{"GOMEMLIMIT":"200MiB","WORKMATE_NAME":"workmate"},"mem_limit":"268435456","memswap_limit":"268435456","networks":{"default":null},"read_only":true,"security_opt":["no-new-privileges:true"],
"volumes":[{"type":"volume","source":"data","target":"/data","volume":{}}]}},"volumes":{"data":{"name":"workmate_data"}}}`
	itsNet = `[{"Name":"workmate_default","Driver":"bridge","Internal":false,"Options":{"com.docker.network.enable_ipv4":"true"}}]`
)

// hashes is docker compose config --hash: of all in the service but these.
func (x made) hashes() string {
	var all struct{ Services map[string]map[string]any }
	json.Unmarshal([]byte(swapped(itsWants, x.Wants)), &all)
	for _, name := range []string{"build", "pull_policy", "scale", "depends_on", "profiles"} {
		delete(all.Services[service], name)
	}
	b, _ := json.Marshal(all.Services[service])
	return hashOf(b)
}

// read never gives a Docker without anything: what it says of the server would then be
// written in the folder where the test runs.
func (m madeUp) read() (x made) {
	if err := patient(20*time.Second, func() error {
		b, err := os.ReadFile(filepath.Join(m.dir, "docker.json"))
		if err == nil {
			err = json.Unmarshal(b, &x)
		}
		return err
	}); err != nil {
		panic(err)
	}
	return x
}

func (m madeUp) change(f func(*made)) {
	free, err := lock(filepath.Join(m.dir, "docker.lock"))
	for began := time.Now(); err != nil; free, err = lock(filepath.Join(m.dir, "docker.lock")) {
		if time.Since(began) > 20*time.Second {
			panic(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer free()
	x := m.read()
	f(&x)
	b, _ := json.Marshal(x)
	whole(filepath.Join(m.dir, "docker.json"), b)
}

func swapped(text string, all [][2]string) string {
	for _, x := range all {
		if !strings.Contains(text, x[0]) {
			panic("nothing to change: " + x[0])
		}
		text = strings.ReplaceAll(text, x[0], x[1])
	}
	return text
}

func (m madeUp) Docker(ctx context.Context, in io.Reader, out io.Writer, args ...string) (int, error) {
	if m.dir == "" {
		panic(fmt.Sprintf("nothing may ask Docker here: %q", args))
	}
	x, call := m.read(), strings.Join(args, " ")
	no := func(says string) (int, error) { return 1, errors.New(says) }
	const compose = "compose --project-name workmate --project-directory " + itsFolder + " --file " + itsFolder + "/compose.yaml "
	switch {
	case x.Off:
		return -1, errors.New("there is no Docker")
	case strings.HasPrefix(call, "version "):
		fmt.Fprintln(out, x.System)
	case strings.HasPrefix(call, "context inspect "):
		fmt.Fprintln(out, x.Host)
	case call == "compose version":
		if x.NoCompose {
			return no("compose is not a docker command")
		}
	case strings.HasPrefix(call, "ps "):
		if !strings.Contains(call, "label=com.docker.compose.project=workmate ") || !strings.Contains(call, "label=com.docker.compose.service=server ") {
			return no("another container")
		}
		for i := range x.Containers {
			fmt.Fprintln(out, fmt.Sprint("c", i+1))
		}
	case call == "container inspect c1":
		text := strings.NewReplacer("IMAGE", x.Image, "HASH", x.Hash).Replace(swapped(itsHas, x.Has))
		if x.Stops {
			text = strings.Replace(text, `"Running":true`, `"Running":false`, 1)
		}
		fmt.Fprint(out, text)
	case call == "cp c1:/data/devices.json -":
		id := here
		if x.Real {
			b, _ := os.ReadFile(filepath.Join(x.Server, "computer"))
			id = string(b)
		}
		b := fmt.Appendf(nil, `[{"id":"other","key":"","computer":false},{"id":%q,"key":%q,"computer":true}]`, id, hashOf([]byte(x.Key)))
		w := tar.NewWriter(out)
		w.WriteHeader(&tar.Header{Name: "devices.json", Mode: 0o600, Size: int64(len(b)), Typeflag: tar.TypeReg})
		w.Write(b)
		w.Close()
	case call == compose+"config --format json":
		if len(x.Wants) > 0 && x.Wants[0][0] == "" {
			return no("open " + itsFolder + "/compose.yaml: no such file or directory")
		}
		fmt.Fprint(out, swapped(itsWants, x.Wants))
	case call == compose+"config --hash server":
		fmt.Fprintln(out, "server "+x.hashes())
	case call == "network inspect workmate_default":
		fmt.Fprint(out, x.Net)
	case len(args) > 3 && args[0] == "exec" && args[1] == "workmate-server-1" && args[2] == "workmate-server":
		code := 0
		if x.Real {
			if code = server.UpdateCommand(server.AdminSocket(x.Server), args[4:], out); code != 0 {
				return code, errors.New("it ended so")
			}
			return 0, nil
		}
		change(x.Server, func(f *fake) {
			if f.Silent {
				code = 1 // and Docker says that the container does not run, not on this side
				return
			}
			code = f.answers(x.Server, args[3:], out)
		})
		if code != 0 {
			return code, errors.New("it ended so")
		}
	case call == "load":
		b, err := io.ReadAll(in)
		if err != nil {
			return no(err.Error())
		}
		if x.Full {
			return no("write /blobs/sha256/x: no space left on device")
		}
		name, config, list := inImage(b)
		m.change(func(x *made) {
			id := config
			if x.ByList {
				id = list
			}
			if x.Wrong {
				id = "sha256:" + strings.Repeat("e", 64)
			}
			var is struct{ Does string }
			json.Unmarshal(blobOf(b, config), &is)
			x.Images[name], x.Does[id] = id, is.Does
			x.Did = append(x.Did, "load "+name)
		})
	case strings.HasPrefix(call, "image inspect --format {{.Id}} "):
		id := x.id(args[4])
		if id == "" {
			return no("no such image")
		}
		fmt.Fprintln(out, id)
	case len(args) == 3 && args[0] == "tag":
		if x.id(args[1]) == "" {
			return no("no such image")
		}
		m.change(func(x *made) {
			x.Images[args[2]] = x.id(args[1])
			x.Did = append(x.Did, "tag "+x.Does[x.id(args[1])]+" "+args[2])
		})
	case call == compose+"up -d --no-build --no-deps server":
		m.change(func(x *made) {
			x.Did = append(x.Did, "up")
			if x.Image != x.Images["workmate-server"] || x.Stops {
				x.Image, x.Stops, x.Hash = x.Images["workmate-server"], false, x.hashes()
				if x.Real {
					realRenew(x.Server, x.Does[x.Image])
				} else {
					renews(x.Server, x.Does[x.Image])
				}
			}
		})
	case strings.HasPrefix(call, "image ls --filter reference=workmate-server "):
		for _, name := range slices.Sorted(maps.Keys(x.Images)) {
			if name == "workmate-server" {
				name += ":latest"
			}
			fmt.Fprintln(out, name)
		}
	case len(args) == 3 && strings.HasPrefix(call, "image rm "):
		m.change(func(x *made) { delete(x.Images, args[2]); x.Did = append(x.Did, call) })
	default:
		m.change(func(x *made) { x.Unknown = append(x.Unknown, call) })
		return no("nothing may ask this: " + call)
	}
	return 0, nil
}

// id finds an image by its name or ID, as Docker does.
func (x made) id(name string) string {
	if id := x.Images[name]; id != "" {
		return id
	}
	if _, ok := x.Does[name]; ok {
		return name
	}
	return ""
}

// ---- Images ----

func tarOf(files ...[2]string) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		w.WriteHeader(&tar.Header{Name: f[0], Mode: 0o600, Size: int64(len(f[1])), Typeflag: tar.TypeReg})
		io.WriteString(w, f[1])
	}
	w.Close()
	return b.Bytes()
}

// imageOf is what docker save makes of an image.
func imageOf(name, does string) []byte { return tarOf(partsOf(name, does)...) }

func partsOf(name, does string) [][2]string {
	config := fmt.Sprintf(`{"architecture":"amd64","os":"linux","does":%q}`, does)
	at := func(s string) string { return "blobs/sha256/" + hashOf([]byte(s)) }
	list := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"sha256:%s"},"layers":[]}`, hashOf([]byte(config)))
	return [][2]string{{at(config), config}, {at(list), list},
		{"index.json", fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":"sha256:%s"}]}`, hashOf([]byte(list)))},
		{"manifest.json", fmt.Sprintf(`[{"Config":%q,"RepoTags":[%q],"Layers":[]}]`, at(config), name)}}
}

func blobOf(file []byte, id string) []byte {
	in := tar.NewReader(bytes.NewReader(file))
	for h, err := in.Next(); err == nil; h, err = in.Next() {
		if h.Name == id || h.Name == "blobs/sha256/"+strings.TrimPrefix(id, "sha256:") {
			b, _ := io.ReadAll(in)
			return b
		}
	}
	return nil
}

func inImage(file []byte) (name, config, list string) {
	var of []struct {
		Config   string
		RepoTags []string
	}
	json.Unmarshal(blobOf(file, "manifest.json"), &of)
	var top struct{ Manifests []struct{ Digest string } }
	json.Unmarshal(blobOf(file, "index.json"), &top)
	return of[0].RepoTags[0], "sha256:" + strings.TrimPrefix(of[0].Config, "blobs/sha256/"), top.Manifests[0].Digest
}

// What counts as the image is all that is in it, and not its name alone.
func TestWhichImageItIs(t *testing.T) {
	t.Parallel()
	const name = "workmate-server:2026.12.28"
	good := partsOf(name, "newer")
	_, config, list := inImage(tarOf(good...))
	if ids, err := means(tarOf(good...), name); err != nil || !slices.Equal(ids, []string{config, list}) {
		t.Fatalf("%q %v", ids, err)
	}
	// As Docker keeps it with containerd: a list of systems, and how it was built beside it.
	inner := fmt.Sprintf(`{"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":"sha256:%s","platform":{"os":"unknown"}}]}`, list, strings.Repeat("a", 64))
	outer := "sha256:" + hashOf([]byte(inner))
	deep := append(slices.Clone(good), [2]string{"blobs/sha256/" + outer[7:], inner})
	deep[2][1] = fmt.Sprintf(`{"manifests":[{"digest":%q}]}`, outer)
	if ids, err := means(tarOf(deep...), name); err != nil || !slices.Equal(ids, []string{config, outer, list}) {
		t.Errorf("%q %v", ids, err)
	}
	if ids, err := means(tarOf(good[0], good[1], good[3]), name); err != nil || !slices.Equal(ids, []string{config}) { // of an older Docker
		t.Errorf("%q %v", ids, err)
	}
	other := partsOf(name, "other")
	for what, parts := range map[string][][2]string{
		"another name":           partsOf("workmate-server:latest", "newer"),
		"no list":                good[:3],
		"no settings":            good[1:],
		"its list is of another": {good[0], other[1], other[2], good[3]},
		"its list is not there":  {good[0], good[2], good[3]},
		"its list changed":       {good[0], {good[1][0], good[1][1] + " "}, good[2], good[3]},
		"a file twice":           append(slices.Clone(good), other[3]),
		"two images":             {good[0], good[1], good[2], {"manifest.json", "[" + strings.Trim(good[3][1], "[]") + "," + strings.Trim(good[3][1], "[]") + "]"}},
		"two names":              {good[0], good[1], good[2], {"manifest.json", strings.Replace(good[3][1], `"`+name+`"`, `"`+name+`","postgres:latest"`, 1)}},
	} {
		if ids, err := means(tarOf(parts...), name); err == nil {
			t.Errorf("%s: %q", what, ids)
		}
	}
	if _, err := means([]byte("no image at all"), name); err == nil {
		t.Error("something else counts as an image")
	}
}

// ---- A computer with the server in Docker ----

type docked struct {
	*place
	docker madeUp
}

var ownImage = "sha256:" + strings.Repeat("0", 64) // that a person built, before the first release

func newDocked(t *testing.T, fresh string) *docked {
	t.Helper()
	p := &docked{place: newPlace(t, fresh)}
	p.docker.dir = filepath.Join(p.dir, "docker")
	if err := os.MkdirAll(p.docker.dir, 0o700); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(filepath.Join(p.docker.dir, "docker.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.docker.change(func(x *made) {
		*x = made{Server: p.at, System: "linux/amd64", Host: "unix:///var/run/docker.sock", Containers: 1, Image: ownImage, Key: "a-made-up-key",
			Images: map[string]string{"workmate-server": ownImage}, Does: map[string]string{ownImage: "old"}, Net: itsNet}
		x.Hash = x.hashes()
	})
	p.open()
	return p
}

func (p *docked) env(more ...string) []string {
	return p.place.env(append(more, dockerAt+"="+p.docker.dir)...)
}

// releases is a release with that app and that server. It gives its list.
func (p *docked) releases(version, app, does string) string {
	p.t.Helper()
	return p.drafts(version, app, imageOf("workmate-server:"+version, does)).signs()
}

func (p *docked) drafts(version, app string, image []byte) *draft {
	p.t.Helper()
	d := newDraft(p.t, filepath.Join(p.dir, "release "+version), version, dayOf, programOf(p.t, app), programOf(p.t, "updater"))
	d.adds(ready.ForServer, image)
	d.file(ready.ForServer).System = "linux/amd64"
	return d
}

func (p *docked) runs(want int, env []string, args ...string) string {
	p.t.Helper()
	c := exec.Command(p.self, append([]string{"update"}, args...)...)
	c.Env = p.env(env...)
	b, err := c.CombinedOutput()
	if got := code(err); got != want {
		p.t.Fatalf("it ended with %d, want %d:\n%s\n%s\n%+v", got, want, b, p.has("replace.json"), p.docker.read())
	}
	return string(b)
}

func (p *docked) puts(want int, says, list string) {
	p.t.Helper()
	if out := p.runs(want, nil, "-ready", "-release", list, "-app", p.app); !strings.Contains(out, says) {
		p.t.Errorf("want %q, got %s", says, out)
	}
}

func (p *docked) goes(want int, id string) string {
	p.t.Helper()
	return p.runs(want, nil, "-go", id, "-settings", p.set)
}

// works looks whether app and server fit together at the end, and that nothing was asked
// that this program may not do.
func (p *docked) works(app, does string) made {
	p.t.Helper()
	x := p.docker.read()
	if len(x.Unknown) > 0 {
		p.t.Errorf("asked was also %q", x.Unknown)
	}
	if x.Does[x.Image] != does || x.Images["workmate-server"] != x.Image || p.server().Version != does || p.server().Silent {
		p.t.Errorf("the server is %q, want %q: %+v", x.Does[x.Image], does, x)
	}
	if got := roleOf(p.app); got != app {
		p.t.Errorf("the app is %q, want %q", got, app)
	}
	return x
}

func TestAReleaseReplacesTheServerInDocker(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		app, does, outcome string
		byList             bool
	}{
		"both are new":                   {"new", "newer", outcomeNew, false},
		"the same, with containerd":      {"new", "newer", outcomeNew, true},
		"the new app ends":               {"ends", "newer", outcomeBack, false},
		"the new server does not answer": {"new", "silent", outcomeBack, false},
		"the app cannot link to it":      {"new", "far", outcomeBack, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDocked(t, "new")
			older := "sha256:" + strings.Repeat("1", 64)
			p.docker.change(func(x *made) {
				x.ByList = c.byList
				x.Does[older] = "older"
				for _, tag := range []string{"2026.11.30", "2026.12.29", "mine", "before"} {
					x.Images["workmate-server:"+tag] = older
				}
			})
			was := linked(p.at)
			p.puts(exitDone, "Workmate 2026.12.28 is ready", p.releases("2026.12.28", c.app, c.does))
			x := p.offer()
			if !x.Docker || x.Reach+x.Replace+x.Back != "" || len(p.docker.read().Did) > 0 || linked(p.at) != was || p.has("replace.json") != "" {
				t.Fatalf("it did more than to put it ready: %+v %+v", x, p.docker.read())
			}
			cmd := exec.Command(x.Program.Path, "-go", x.ID, "-settings", p.set, "-apart") // as the button does
			cmd.Env = p.env()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			p.ends(c.outcome)
			begins := []string{"load workmate-server:2026.12.28", "tag old workmate-server:before", "tag " + c.does + " workmate-server", "up"}
			if c.outcome == outcomeBack {
				p.check("old", outcomeBack)
				now := p.works("old", "old")
				if want := append(begins, "tag old workmate-server", "up"); !slices.Equal(now.Did, want) {
					t.Errorf("it did %q, want %q", now.Did, want)
				}
				if s := p.state(); s.Server != partOld || c.app == "new" && linked(p.at) != was {
					t.Errorf("%+v", s)
				}
				if p.offer().ID != x.ID {
					t.Error("nobody can try it again")
				}
				return
			}
			p.check("new", outcomeNew)
			now := p.works("new", "newer")
			if want := append(begins, "image rm workmate-server:2026.11.30"); !slices.Equal(now.Did, want) {
				t.Errorf("it did %q, want %q", now.Did, want)
			}
			if now.Images["workmate-server:before"] != ownImage {
				t.Errorf("the old server is not kept: %+v", now.Images)
			}
			if s := p.state(); s.Server != partNew || s.OldServer != "old" || s.NewServer != "newer" || p.has("offer.json") != "" {
				t.Errorf("%+v", s)
			}
		})
	}
}

// more puts something in the service of compose.yaml.
func more(what string) func(*made) {
	return func(x *made) { x.Wants = append(x.Wants, [2]string{`"command":null,`, `"command":null,` + what + `,`}) }
}

// itChanged is what a change in the files of the server can bring that only the hash shows.
var itChanged = map[string]func(*made){
	"an extra mount": func(x *made) {
		x.Wants = [][2]string{{`"volumes":[`, `"volumes":[{"type":"bind","source":"/var/run/docker.sock","target":"/var/run/docker.sock"},`}}
	},
	"another user":       more(`"user":"root"`),
	"the pids of all":    more(`"pid":"host"`),
	"a device":           more(`"devices":[{"source":"/dev/sda","target":"/dev/sda","permissions":"rwm"}]`),
	"another entrypoint": more(`"entrypoint":["/bin/sh"]`),
	"another command":    func(x *made) { x.Wants = [][2]string{{`"command":null`, `"command":["devices"]`}} },
	"more environment": func(x *made) {
		x.Wants = [][2]string{{`"environment":{`, `"environment":{"WORKMATE_CONTROL_URL":"https://example.com",`}}
	},
	"a changed .env": func(x *made) { x.Wants = [][2]string{{`"GOMEMLIMIT":"200MiB"`, `"GOMEMLIMIT":"off"`}} },
}

const itIsAnother = "is not the one that Docker Compose would make now"

// Whatever changed after the container was made, nothing is put ready, and what was ready
// before that change does not touch the server.
func TestWhatChangedAfterTheServerWasMade(t *testing.T) {
	t.Parallel()
	p := newDocked(t, "new")
	list := p.releases("2026.12.28", "new", "newer")
	good := p.docker.read()
	is := func(change func(*made)) {
		p.docker.change(func(x *made) {
			b, _ := json.Marshal(good) // its maps are its own
			*x = made{}
			json.Unmarshal(b, x)
			if change != nil {
				change(x)
			}
		})
	}
	for what, change := range itChanged {
		is(change)
		out := p.runs(exitCannot, nil, "-ready", "-release", list, "-app", p.app)
		if !strings.Contains(out, itIsAnother) || !strings.Contains(out, "by hand with docker compose up -d") || strings.Count(strings.TrimSpace(out), "\n") > 0 {
			t.Errorf("%s: %s", what, out)
		}
		if x := p.docker.read(); p.has("offer.json") != "" || len(x.Did)+len(x.Unknown) > 0 {
			t.Errorf("%s: something was put ready or done: %+v", what, x)
		}
	}
	is(nil)
	p.puts(exitDone, "is ready", list)
	id := p.offer().ID
	for what, change := range itChanged {
		is(change)
		out := p.goes(exitCannot, id)
		x := p.docker.read()
		if !strings.Contains(out, itIsAnother) || len(x.Did)+len(x.Unknown) > 0 || x.Image != ownImage || roleOf(p.app) != "old" || p.server().Version != "old" {
			t.Errorf("%s, after it was ready: %s\n%+v", what, out, x)
		}
	}
	// Once a person made it again by hand, it is the one that Compose would make.
	is(itChanged["more environment"])
	p.docker.change(func(x *made) { x.Hash = x.hashes() })
	p.goes(exitDone, id)
	p.check("new", outcomeNew)
	p.works("new", "newer")
}

// A file that changed after a cut does not get in with the old server either.
func TestWhatChangedBeforeTheOldServerComesBack(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{false, true} {
		t.Run(fmt.Sprint(byHand), func(t *testing.T) {
			t.Parallel()
			p := newDocked(t, "new")
			p.puts(exitDone, "is ready", p.releases("2026.12.28", "new", "silent"))
			id := p.offer().ID
			p.runs(99, []string{cutAt + "=ran a command"}, "-go", id, "-settings", p.set)
			p.docker.change(itChanged["an extra mount"])
			did := p.docker.read().Did
			out := p.goes(exitBack, id)
			if x := p.docker.read(); !strings.Contains(out, itIsAnother) || !slices.Equal(x.Did, did) || p.state().Step != stepBack || p.state().Left == "" {
				t.Fatalf("%s\n%+v %+v", out, x, p.state())
			}
			p.docker.change(func(x *made) {
				if byHand {
					x.Hash = x.hashes()
				} else {
					x.Wants = nil
				}
			})
			p.goes(exitBack, id)
			p.check("old", outcomeBack)
			p.works("old", "old")
		})
	}
}

func TestAServerInDockerThatDoesNotFit(t *testing.T) {
	t.Parallel()
	p := newDocked(t, "new")
	list := p.releases("2026.12.28", "new", "newer")
	good := p.docker.read()
	has := func(from, to string) func(*made) {
		return func(x *made) { x.Has = [][2]string{{from, to}} }
	}
	wants := func(from, to string) func(*made) {
		return func(x *made) { x.Wants = [][2]string{{from, to}} }
	}
	for _, c := range []struct {
		says   string
		change func(*made)
	}{
		{"Docker does not answer", func(x *made) { x.Off = true }},
		{"has no Docker Compose", func(x *made) { x.NoCompose = true }},
		{"does not lead to Docker on this computer", func(x *made) { x.Host = "ssh://me@example.com" }},
		{"does not lead to Docker on this computer", func(x *made) { x.Host = "tcp://192.0.2.1:2375" }},
		{"no container on this computer", func(x *made) { x.Containers = 0 }},
		{"more than one container", func(x *made) { x.Containers = 2 }},
		{"does not run", func(x *made) { x.Stops = true }},
		{"does not know this computer by its key", func(x *made) { x.Key = "another key" }},
		{"no packed server for linux/arm64", func(x *made) { x.System = "linux/arm64" }},
		{"not made from a folder with compose.yaml", has(itsFolder+"/compose.yaml", itsFolder+"/other.yaml")},
		{"not made from a folder with compose.yaml", has(`"com.docker.compose.project.working_dir":"`+itsFolder+`"`, `"com.docker.compose.project.working_dir":"/elsewhere"`)},
		{"not made from a folder with compose.yaml", has("com.docker.compose.project.config_files", "x")},
		{"cannot read compose.yaml", wants("", "")},
		{"has no service server", wants(`"server":`, `"another":`)},
		{"has another name than workmate-server", has(`"Image":"workmate-server"`, `"Image":"mine"`)},
		{"has another name than workmate-server", wants(`"build":`, `"image":"example.com/server:1","build":`)},
		{"the name on the network that", wants(`"WORKMATE_NAME":"workmate"`, `"WORKMATE_NAME":"other"`)},
		{"the name on the network that", wants(`"WORKMATE_NAME":"workmate"`, `"WORKMATE_NAME":null`)},
		{"the volume for its data that", wants("workmate_data", "other_data")},
		{"the volume for its data that", wants(`"target":"/data"`, `"target":"/other"`)},
		{"the volume for its data that", has(`"Type":"volume"`, `"Type":"bind"`)},
		{"the network of Docker that", wants("workmate_default", "other_default")},
		{"the network of Docker that", wants(`"networks":{"default":null}`, `"network_mode":"host"`)},
		{"the limits that", wants(`"mem_limit":"268435456"`, `"mem_limit":"1073741824"`)},
		{"the limits that", wants(`"memswap_limit":"268435456"`, `"memswap_limit":"-1"`)},
		{"the limits that", wants(`"cap_drop":["ALL"]`, `"cap_drop":[]`)},
		{"the limits that", wants(`"cap_drop":["ALL"]`, `"cap_drop":["ALL"],"cap_add":["SYS_ADMIN"]`)},
		{"the limits that", wants(`"cap_drop":["ALL"]`, `"cap_drop":["ALL"],"privileged":true`)},
		{"the limits that", wants(`"cap_drop":["ALL"]`, `"cap_drop":["ALL"],"ports":[{"target":80,"published":"80"}]`)},
		{"the limits that", wants(`"read_only":true`, `"read_only":false`)},
		{"the limits that", wants("no-new-privileges:true", "seccomp=unconfined")},
		// What the hash of Compose does not tell, or only by name.
		{"with pull_policy", more(`"pull_policy":"always"`)},
		{"another number of servers", more(`"scale":2`)},
		{"another number of servers", more(`"deploy":{"replicas":2}`)},
		{"secrets, configs, models or volumes_from", more(`"secrets":[{"source":"a","target":"/run/secrets/a"}]`)},
		{"secrets, configs, models or volumes_from", more(`"configs":[{"source":"a","target":"/a"}]`)},
		{"secrets, configs, models or volumes_from", more(`"volumes_from":["another"]`)},
		{"the volumes that", wants(`"volumes":[`, `"volumes":[{"type":"volume","source":"data","target":"/more"},`)},
		{"the network workmate_default of the server is another one", wants(`"ipam":{}`, `"ipam":{},"driver":"macvlan"`)},
		{"the network workmate_default of the server is another one", wants(`"ipam":{}`, `"ipam":{},"driver_opts":{"com.docker.network.bridge.gateway_mode_ipv4":"routed"}`)},
		{"the network workmate_default of the server is another one", func(x *made) { x.Net = strings.Replace(x.Net, `"Internal":false`, `"Internal":true`, 1) }},
		{"does not say how the network", func(x *made) { x.Net = "" }},
	} {
		p.docker.change(func(x *made) {
			b, _ := json.Marshal(good) // its maps are its own
			*x = made{}
			json.Unmarshal(b, x)
			c.change(x)
		})
		out := p.runs(exitCannot, nil, "-ready", "-release", list, "-app", p.app)
		if !strings.Contains(out, c.says) || strings.Count(strings.TrimSpace(out), "\n") > 0 {
			t.Errorf("want one sentence with %q, got %s", c.says, out)
		}
		if x := p.docker.read(); p.has("offer.json") != "" || p.seen() != 0 || is(p.set, "releases/2026.12.28") || len(x.Did)+len(x.Unknown) > 0 {
			t.Errorf("%s: something was put ready or done: %+v", c.says, x)
		}
	}
	// The own way still works then, and asks Docker nothing.
	p.docker.change(func(x *made) { x.Off = true })
	p.update(exitDone, append(append(p.appArgs(), p.serverArgs("newer")...), "-ready")...)
	x := p.offer()
	if x.Docker || x.Replace == "" {
		t.Errorf("%+v", x)
	}
	p.presses(exitDone, x.ID)
	p.ends(outcomeNew)
	p.check("new", outcomeNew)
	if p.server().Version != "newer" || p.state().Docker != nil {
		t.Errorf("%+v %+v", p.server(), p.state())
	}
}

// An app that is its own server, or where nobody chose yet, has none in Docker to replace.
func TestNoServerInDocker(t *testing.T) {
	t.Parallel()
	if homeHere != app.HomeHere || homeAsk != app.HomeAsk {
		t.Error("the app has other words for where the work is")
	}
	p := newDocked(t, "new")
	list := p.releases("2026.12.28", "new", "newer")
	p.docker.dir = "" // any question ends it
	for _, settings := range []string{`{"name":"pc","home":"here"}`, `{"name":"pc","home":"ask"}`, `{"name":"pc"}`} {
		p.put("config.json", settings)
		p.puts(exitCannot, "nothing answers at", list)
	}
}

func TestTheImageIsLookedAtOnceMore(t *testing.T) {
	t.Parallel()
	p := newDocked(t, "new")
	d := p.drafts("2026.12.28", "new", imageOf("postgres:latest", "newer"))
	p.puts(exitCannot, "not one that Docker made of workmate-server:2026.12.28", d.signs())
	b, _ := os.ReadFile(filepath.Join(d.dir, "server.zst"))
	d.puts("server.zst", append(b, ' '))
	p.puts(exitCannot, "server.zst is not the file of the release", d.signs())
	if p.has("offer.json") != "" || p.seen() != 0 {
		t.Error("something is ready")
	}

	p.puts(exitDone, "is ready", p.releases("2026.12.28", "new", "newer"))
	x := p.offer()
	nothing := func(what, says string) {
		t.Helper()
		out := p.goes(exitCannot, x.ID)
		if !strings.Contains(out, says) || roleOf(p.app) != "old" || p.server().Version != "old" || slices.Contains(p.server().Asked, "prepare") {
			t.Errorf("%s: %s", what, out)
		}
		if did := p.docker.read().Did; slices.ContainsFunc(did, func(s string) bool { return !strings.HasPrefix(s, "load ") }) {
			t.Errorf("%s: it did %q", what, did)
		}
	}
	at := filepath.Join(p.set, "releases", "2026.12.28", imageName)
	b, _ = os.ReadFile(at)
	os.WriteFile(at, append(slices.Clone(b), ' '), 0o600)
	nothing("the image changed", "changed after")
	// Somebody who writes in the offer too does not get further.
	i := slices.IndexFunc(x.Files, func(f ready.File) bool { return f.Path == at })
	x.Files[i], _ = ready.Of(at)
	x.Write(p.set)
	nothing("the image changed, and the offer with it", "is not the file of the release")
	if len(p.docker.read().Did) > 0 {
		t.Error("it was loaded")
	}
	os.WriteFile(at, b, 0o600)
	x.Files[i], _ = ready.Of(at)
	x.Write(p.set)

	p.docker.change(func(x *made) { x.Full = true })
	nothing("a full disk", "the disk of Docker is full")
	p.docker.change(func(x *made) { x.Full, x.Wrong = false, true })
	nothing("Docker has another image under this name", "not the image of the release")
	x.Release = nil
	x.Write(p.set)
	if out := p.goes(exitCannot, x.ID); !strings.Contains(out, "not whole") {
		t.Error(out)
	}
}

// A session that was still at work can change something until all of them rest.
func TestTheServerChangesWhileItWaits(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		says   string
		change func(*made)
	}{
		"compose.yaml":  {"the volume for its data", func(x *made) { x.Wants = [][2]string{{"workmate_data", "other"}} }},
		"a mount":       {itIsAnother, itChanged["an extra mount"]},
		"the container": {"replaced meanwhile", func(x *made) { x.Image = "sha256:" + strings.Repeat("2", 64) }},
		"the new image": {"not in Docker any more", func(x *made) {
			maps.DeleteFunc(x.Does, func(id, _ string) bool { return id != ownImage })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDocked(t, "new")
			p.puts(exitDone, "is ready", p.releases("2026.12.28", "new", "newer"))
			x := p.offer()
			os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
			cmd := exec.Command(x.Program.Path, "-go", x.ID, "-settings", p.set, "-apart")
			cmd.Env = p.env()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			p.soon("it waits", func() bool { return p.server().Phase == wire.UpdateGathering })
			p.docker.change(c.change)
			p.goesOn()
			p.ends(outcomeNothing)
			if s := p.state(); !strings.Contains(s.Why, c.says) || p.server().Phase != wire.UpdateOff || roleOf(p.app) != "old" || p.server().Version != "old" {
				t.Errorf("%+v %+v", s, p.server())
			}
			if did := p.docker.read().Did; len(did) != 1 {
				t.Errorf("it did %q", did)
			}
		})
	}
}

// Wherever it is cut off, a next start gives an app and a server that work, and needs no
// words for the server.
func TestCutOffWithTheServerInDocker(t *testing.T) {
	t.Parallel()
	const parts = 4
	for _, role := range []string{"new", "ends"} {
		for part := range parts {
			t.Run(fmt.Sprint(role, part+1), func(t *testing.T) {
				t.Parallel()
				p := newDocked(t, role)
				list := p.releases("2026.12.28", role, "newer")
				good := p.docker.read()
				for point := part + 1; ; point += parts {
					p.puts(exitDone, "is ready", list)
					id := p.offer().ID
					c := exec.Command(p.self, "update", "-go", id, "-settings", p.set)
					c.Env = p.env(cutAt + "=" + strconv.Itoa(point))
					out, err := c.CombinedOutput()
					if code(err) != 99 {
						if want := map[string]int{"new": exitDone, "ends": exitBack}[role]; code(err) != want || point < 12 {
							t.Fatalf("point %d: %v\n%s", point, err, out)
						}
						return
					}
					if point > 60 {
						t.Fatal("it never comes to an end")
					}
					if point%2 == 0 {
						if list, _ := runsFrom(p.app); len(list) == 0 {
							p.open()
						}
					}
					if p.state().Step == stepOver { // only tidying was left, which the next start does
						if role == "new" {
							p.works("new", "newer")
						} else {
							p.works("old", "old")
						}
						p.again(good)
						continue
					}
					c = exec.Command(p.self, "update", "-go", id, "-settings", p.set)
					c.Env = p.env()
					out, err = c.CombinedOutput()
					if got := code(err); got != exitDone && got != exitBack {
						t.Fatalf("point %d: %d\n%s", point, got, out)
					}
					now := roleOf(p.app)
					p.check(now, map[string]string{"new": outcomeNew, "old": outcomeBack}[now])
					does := p.server().Version
					if does != "newer" && (does != "old" || now == "new") {
						t.Errorf("the server is %q with the app %q", does, now)
					}
					p.works(now, does)
					if t.Failed() {
						t.Fatalf("point %d\n%s", point, out)
					}
					p.again(good)
				}
			})
		}
	}
}

// again makes it the computer of before the update, for the next point.
func (p *docked) again(good made) {
	p.t.Helper()
	if roleOf(p.app) == "new" {
		for list, _ := runsFrom(p.app); len(list) > 0; list, _ = runsFrom(p.app) {
			end(list[0])
			time.Sleep(20 * time.Millisecond)
		}
		from := p.app + keptExt
		if is(p.app+oldExt, "") { // it was not tidied yet
			from = p.app + oldExt
		}
		if err := patient(5*time.Second, func() error { return os.Rename(from, p.app) }); err != nil {
			p.t.Fatal(err)
		}
		p.open()
	}
	p.docker.change(func(x *made) {
		b, _ := json.Marshal(good) // its maps are its own
		*x = made{}
		json.Unmarshal(b, x)
	})
	change(p.at, func(f *fake) { f.Phase, f.Version = "", "old" })
}

// The new server works, and the app was not replaced: then only the app is left to do, and
// the server from before is still the one that is kept.
func TestOnlyTheAppIsLeft(t *testing.T) {
	t.Parallel()
	p := newDocked(t, "new")
	p.puts(exitDone, "is ready", p.releases("2026.12.28", "new", "newer"))
	x := p.offer()
	p.runs(99, []string{cutAt + "=wrote app"}, "-go", x.ID, "-settings", p.set)
	p.goes(exitBack, x.ID) // it is repaired: the old app, with the server that worked
	p.works("old", "newer")
	did := len(p.docker.read().Did)
	p.goes(exitDone, x.ID)
	now := p.works("new", "newer")
	if len(now.Did) != did || now.Images["workmate-server:before"] != ownImage || p.state().Server != "" {
		t.Errorf("%q %+v", now.Did[did:], p.state())
	}
}

// What was cut off is repaired by what is on disk, whatever is ready by then.
func TestAnotherVersionIsReadyAfterACut(t *testing.T) {
	t.Parallel()
	p := newDocked(t, "new")
	p.puts(exitDone, "is ready", p.releases("2026.12.28", "ends", "far"))
	p.runs(99, []string{cutAt + "=ran a command"}, "-go", p.offer().ID, "-settings", p.set)
	if v := p.server().Version; v != "far" {
		t.Fatalf("it is cut off at another point: %q", v)
	}
	at := filepath.Join(p.dir, "later.exe")
	stand(t, at, "new")
	own := ready.Offer{ID: "own", App: ready.File{Path: p.app}, Reach: p.quoted(p.self, "reach", p.at), Dir: p.dir}
	own.New, _ = ready.Of(at)
	own.Program, _ = ready.Of(p.self)
	own.Write(p.set)
	p.goes(exitDone, "own")
	p.check("new", outcomeNew)
	p.works("new", "old")
}

// compose.yaml is what a person starts, and this program goes by these names in it.
func TestTheNamesInComposeFile(t *testing.T) {
	b, err := os.ReadFile("../../" + composeFile)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "\r", "")
	for _, want := range []string{"\nname: " + Project + "\n", "\nservices:\n  " + service + ":\n    build:", "- data:" + data + "\n", "WORKMATE_NAME: "} {
		if !strings.Contains(text, want) {
			t.Errorf("there is no %q in it", want)
		}
	}
	if strings.Contains(text, "    image:") {
		t.Error("it gives the image a name of its own")
	}
}

// What Docker itself says is no answer of the server.
func TestAnswersOfDockerItself(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		code, want int
		says       string
	}{{0, 0, "x"}, {1, server.UpdateNoServer, ""}, {1, 1, "off"}, {2, 2, "no"}, {4, 4, "x"}, {5, 5, ""}, {126, server.UpdateNoServer, ""}, {-1, server.UpdateNoServer, ""}} {
		d := &dock{docker: answering{c.code, c.says}}
		var out bytes.Buffer
		if got := d.asks(t.Context(), &out, "status"); got != c.want || out.String() != c.says {
			t.Errorf("%+v: %d %q", c, got, &out)
		}
	}
}

type answering struct {
	code int
	says string
}

func (a answering) Docker(_ context.Context, _ io.Reader, out io.Writer, _ ...string) (int, error) {
	io.WriteString(out, a.says)
	if a.code == 0 {
		return 0, nil
	}
	return a.code, errors.New("no")
}
