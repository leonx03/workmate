package replace

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
)

// A release replaces the server in Docker on this computer without a command of a person.
// It does so only if it is sure which container that is, and that compose.yaml makes the
// same one again. It never touches a volume. What does not fit is said in one sentence.

// Project and service are those of compose.yaml. Only a test has another project here, so
// that it never meets the server of a person.
var Project = "workmate"

const service = "server"

// What the settings of the app say of where the work is; see internal/app/home.go.
const (
	homeAsk  = "ask"
	homeHere = "here"
)

const (
	composeFile = "compose.yaml"
	imageName   = "workmate-server.tar.zst" // in the folder of a release in the settings
	data        = "/data"
	keptTag     = "before"    // the image of the server from before the last update
	question    = time.Minute // for one answer of Docker
	mostSmall   = 4 << 20     // for what is read of a server or an image besides its layers
	labels      = "com.docker.compose."
)

// docker carries out one command of Docker. It gives how that ended, or -1 if it did not
// begin.
type docker interface {
	Docker(ctx context.Context, in io.Reader, out io.Writer, args ...string) (code int, err error)
}

// theDocker finds it in the way of the sandbox. Only a test has another function here.
var theDocker = func() docker { return &box.Engine{} }

// dock is the server in Docker. It is in replace.json before anything of it is touched, so
// that a next start can put it back without looking for it again.
type dock struct {
	Name    string   `json:"name"`              // of the container
	Compose []string `json:"compose"`           // the words with which Compose finds the project
	Image   string   `json:"image"`             // what the service calls its image
	Old     string   `json:"old"`               // the ID of the image that it had
	New     []string `json:"new,omitempty"`     // the IDs that Docker can give the new one, that of here first
	Release string   `json:"release,omitempty"` // the version of that
	Made    string   `json:"made"`              // what Compose would make when all fitted; see composed.print

	docker    docker
	system    string // of Docker, such as linux/amd64
	container string // its ID
	computer  string // this one, as that server calls it
}

// container is what docker container inspect says of one.
type container struct {
	ID     string `json:"Id"`
	Name   string
	Image  string
	State  struct{ Running bool }
	Config struct {
		Image  string
		Env    []string
		Labels map[string]string
	}
	HostConfig struct {
		Memory, MemorySwap           int64
		ReadonlyRootfs, Privileged   bool
		CapAdd, CapDrop, SecurityOpt []string
		PortBindings                 map[string]any
	}
	Mounts          []struct{ Type, Name, Destination string }
	NetworkSettings struct{ Networks map[string]any }
}

// composed is what docker compose config makes of compose.yaml.
type composed struct {
	Services map[string]struct {
		Image       string
		Environment map[string]*string
		Networks    map[string]any
		NetworkMode string `json:"network_mode"`
		Memory      amount `json:"mem_limit"`
		Swap        amount `json:"memswap_limit"`
		ReadOnly    bool   `json:"read_only"`
		Privileged  bool
		CapAdd      []string `json:"cap_add"`
		CapDrop     []string `json:"cap_drop"`
		SecurityOpt []string `json:"security_opt"`
		Volumes     []struct{ Type, Source, Target string }
		Ports       []any

		// Of these the hash of Compose has nothing, or only the name of something else.
		PullPolicy string `json:"pull_policy"`
		Scale      *int
		Deploy     struct{ Replicas *int }
		Secrets    any
		Configs    any
		Models     any
		From       any `json:"volumes_from"`
	}
	Volumes  map[string]struct{ Name string }
	Networks map[string]struct {
		Name, Driver string
		Options      map[string]any `json:"driver_opts"`
		Internal     bool
		External     any
	}

	hash string // of the service, as Compose calls it
}

// amount is a number of bytes, which Compose writes with quotes.
type amount int64

func (a *amount) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	*a = amount(n)
	return err
}

// shape is what has to be the same in the container and in compose.yaml: with another
// volume the conversations would be gone, with another name nobody would find the server,
// and with other limits the update would change what a person never saw.
type shape struct {
	name, volume string
	networks     []string
	limits       string
}

func limits(memory, swap int64, readOnly, privileged, ports bool, add, drop, security []string) string {
	if swap == 0 {
		swap = 2 * memory // as Docker fills it in
	}
	for _, list := range [][]string{add, drop, security} {
		slices.Sort(list)
	}
	return fmt.Sprint(memory, swap, readOnly, privileged, ports, add, drop, security)
}

func (c *container) shape() (s shape) {
	h := c.HostConfig
	for _, kv := range c.Config.Env {
		if name, ok := strings.CutPrefix(kv, "WORKMATE_NAME="); ok {
			s.name = name
		}
	}
	for _, m := range c.Mounts {
		if m.Destination == data && m.Type == "volume" {
			s.volume = m.Name
		}
	}
	for name := range c.NetworkSettings.Networks {
		s.networks = append(s.networks, name)
	}
	slices.Sort(s.networks)
	s.limits = limits(h.Memory, h.MemorySwap, h.ReadonlyRootfs, h.Privileged, len(h.PortBindings) > 0, h.CapAdd, h.CapDrop, h.SecurityOpt)
	return s
}

func (c *composed) shape() (s shape) {
	x := c.Services[service]
	if name := x.Environment["WORKMATE_NAME"]; name != nil {
		s.name = *name
	}
	for _, v := range x.Volumes {
		if v.Target == data && v.Type == "volume" {
			s.volume = c.Volumes[v.Source].Name
		}
	}
	for name := range x.Networks {
		s.networks = append(s.networks, c.Networks[name].Name)
	}
	if x.NetworkMode != "" {
		s.networks = []string{x.NetworkMode}
	}
	slices.Sort(s.networks)
	s.limits = limits(int64(x.Memory), int64(x.Swap), x.ReadOnly, x.Privileged, len(x.Ports) > 0, x.CapAdd, x.CapDrop, x.SecurityOpt)
	return s
}

// ---- Which one it is ----

// says asks Docker something that changes nothing.
func (d *dock) says(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), question)
	defer cancel()
	var b bytes.Buffer
	_, err := d.docker.Docker(ctx, nil, &b, args...)
	return strings.TrimSpace(b.String()), err
}

// inDocker gives the container with the server that this computer uses, if it can be replaced.
func (o *options) inDocker() (*dock, error) {
	d := &dock{docker: theDocker()}
	var err error
	if d.system, err = d.says("version", "--format", "{{.Server.Os}}/{{.Server.Arch}}"); err != nil {
		return nil, errors.New("the server of Workmate is not in this app, and Docker does not answer on this computer")
	}
	// Docker can lead to another computer. What is there is not for this program.
	if host, err := d.says("context", "inspect", "--format", "{{.Endpoints.docker.Host}}"); err != nil || !strings.HasPrefix(host, "unix://") && !strings.HasPrefix(host, "npipe://") {
		return nil, errors.New("the docker command here does not lead to Docker on this computer itself")
	}
	if _, err := d.says("compose", "version"); err != nil {
		return nil, errors.New("Docker on this computer has no Docker Compose, which has to replace the server")
	}
	c, err := d.only()
	if err != nil {
		return nil, err
	}
	if !c.State.Running {
		return nil, errors.New("the server in Docker does not run")
	}
	d.Name, d.Old, d.container = strings.TrimPrefix(c.Name, "/"), c.Image, c.ID
	if d.computer, err = d.knows(o.key); err != nil {
		return nil, err
	}
	dir, files := c.Config.Labels[labels+"project.working_dir"], strings.Split(c.Config.Labels[labels+"project.config_files"], ",")
	// The path can be of Linux in WSL while this is Windows, so its last name is cut off here.
	if at := strings.LastIndexAny(files[0], `/\`); dir == "" || at < 0 || files[0][at+1:] != composeFile || strings.TrimRight(dir, `/\`) != files[0][:at] {
		return nil, errors.New("the server in Docker was not made from a folder with compose.yaml of Workmate")
	}
	d.Compose = []string{"compose", "--project-name", Project, "--project-directory", dir}
	for _, f := range files {
		d.Compose = append(d.Compose, "--file", f)
	}
	if env := c.Config.Labels[labels+"project.environment_file"]; env != "" {
		for _, f := range strings.Split(env, ",") {
			d.Compose = append(d.Compose, "--env-file", f)
		}
	}
	d.Image = Project + "-" + service
	want, err := d.composed()
	if err != nil {
		return nil, err
	}
	if err := d.fits(&c, want); err != nil {
		return nil, err
	}
	d.Made = want.print()
	return d, nil
}

// composed asks Compose what it would make now, and refuses what nobody can compare.
func (d *dock) composed() (*composed, error) {
	dir := d.dir()
	config := append(slices.Clone(d.Compose), "config")
	text, err := d.says(append(config, "--format", "json")...)
	if err != nil {
		return nil, fmt.Errorf("Docker Compose cannot read compose.yaml of the server in %s: %s", dir, clip(err.Error(), 200))
	}
	var want composed
	if err := json.Unmarshal([]byte(text), &want); err != nil {
		return nil, fmt.Errorf("what Docker Compose says of compose.yaml in %s cannot be read: %w", dir, err)
	}
	x, ok := want.Services[service]
	if !ok {
		return nil, fmt.Errorf("compose.yaml in %s has no service %s any more", dir, service)
	}
	if x.Image != "" && latest(x.Image) != d.Image {
		return nil, fmt.Errorf("the image of the server in Docker has another name than %s", d.Image)
	}
	if !slices.Contains([]string{"", "missing", "if_not_present", "never", "build"}, x.PullPolicy) {
		return nil, fmt.Errorf("compose.yaml in %s lets Docker fetch the image of the server from elsewhere, with pull_policy", dir)
	}
	if one := func(n *int) bool { return n == nil || *n == 1 }; !one(x.Scale) || !one(x.Deploy.Replicas) {
		return nil, fmt.Errorf("compose.yaml in %s asks for another number of servers than one", dir)
	}
	if given(x.Secrets) || given(x.Configs) || given(x.Models) || given(x.From) {
		return nil, fmt.Errorf("compose.yaml in %s gives the server secrets, configs, models or volumes_from, and nobody can compare what is in those", dir)
	}
	text, err = d.says(append(config, "--hash", service)...)
	hash, ok := strings.CutPrefix(text, service+" ")
	if err != nil || !ok || strings.TrimSpace(hash) == "" {
		return nil, fmt.Errorf("Docker Compose does not give the hash of the server in %s", dir)
	}
	want.hash = strings.TrimSpace(hash)
	return &want, nil
}

// given reports whether a part of compose.yaml is there and not empty.
func given(part any) bool {
	switch x := part.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func latest(image string) string { return strings.TrimSuffix(image, ":latest") }

// dir is the folder of the project, which is behind the first words for Compose.
func (d *dock) dir() string { return d.Compose[4] }

// print holds all that was compared, so another one is another server.
func (c *composed) print() string {
	b, _ := json.Marshal([]any{c.hash, fmt.Sprintf("%+v", c.shape()), c.Volumes, c.Networks})
	return hashOf(b)
}

// fits is nil if Compose would make this container again, but for its image. The hash of
// Compose is of all that is in the service, such as a mount, a user or a command. What it
// leaves out is looked at here and in composed. It knows a volume and a network only by
// the name in compose.yaml, and not what those are.
func (d *dock) fits(c *container, want *composed) error {
	dir := d.dir()
	if latest(c.Config.Image) != d.Image {
		return fmt.Errorf("the image of the server in Docker has another name than %s", d.Image)
	}
	has, will := c.shape(), want.shape()
	for _, y := range []struct {
		what string
		same bool
	}{
		{"name on the network", has.name == will.name},
		{"volume for its data", has.volume == will.volume && has.volume != ""},
		{"network of Docker", slices.Equal(has.networks, will.networks)},
		{"limits", has.limits == will.limits},
		{"volumes", want.sameVolumes(c)},
	} {
		if !y.same {
			return fmt.Errorf("the server in Docker does not have the %s that compose.yaml in %s gives it now", y.what, dir)
		}
	}
	for _, n := range want.Networks {
		if n.External != nil && n.External != false || !slices.Contains(will.networks, n.Name) {
			continue // Compose does not make that one
		}
		text, err := d.says("network", "inspect", n.Name)
		var all []struct {
			Driver   string
			Internal bool
			Options  map[string]string
		}
		if err == nil {
			err = json.Unmarshal([]byte(text), &all)
		}
		if err != nil || len(all) != 1 {
			return fmt.Errorf("Docker does not say how the network %s of the server was made", n.Name)
		}
		same := all[0].Internal == n.Internal && (all[0].Driver == n.Driver || n.Driver == "" && all[0].Driver == "bridge")
		for name, value := range n.Options { // Docker can have more, that it filled in
			same = same && all[0].Options[name] == fmt.Sprint(value)
		}
		if !same {
			return fmt.Errorf("the network %s of the server is another one than compose.yaml in %s makes now", n.Name, dir)
		}
	}
	if c.Config.Labels[labels+"config-hash"] != want.hash {
		return fmt.Errorf("the server in Docker is not the one that Docker Compose would make now, because compose.yaml or another file in %s changed since, or Docker Compose did; look at what changed there, and if that is right, make the server again once by hand with docker compose up -d", dir)
	}
	return nil
}

// sameVolumes looks at each volume that has a name, by where it is in the container.
func (c *composed) sameVolumes(has *container) bool {
	for _, v := range c.Services[service].Volumes {
		if v.Type != "volume" || v.Source == "" {
			continue
		}
		same := false
		for _, m := range has.Mounts {
			same = same || m.Destination == v.Target && m.Type == "volume" && m.Name == c.Volumes[v.Source].Name
		}
		if !same {
			return false
		}
	}
	return true
}

// only gives the one container that Compose made for the server.
func (d *dock) only() (c container, err error) {
	filter := func(name, value string) string { return "label=" + labels + name + "=" + value }
	list, err := d.says("ps", "--all", "--no-trunc", "--quiet", "--filter", filter("project", Project), "--filter", filter("service", service), "--filter", filter("oneoff", "False"))
	if err != nil {
		return c, fmt.Errorf("Docker does not say which containers there are: %s", clip(err.Error(), 200))
	}
	switch ids := strings.Fields(list); len(ids) {
	case 0:
		return c, fmt.Errorf("no container on this computer is the server that Docker Compose makes from compose.yaml, with the project %s and the service %s", Project, service)
	case 1:
		text, err := d.says("container", "inspect", ids[0])
		var all []container
		if err == nil {
			err = json.Unmarshal([]byte(text), &all)
		}
		if err != nil || len(all) != 1 || all[0].Image == "" {
			return c, errors.New("Docker does not say how the container of the server was made")
		}
		return all[0], nil
	}
	return c, errors.New("there is more than one container with the server of Workmate in Docker, so nobody knows which one to replace")
}

// knows gives what the server calls the computer with this key. The server has only the
// hash of it, and its file is read without changing anything.
func (d *dock) knows(key string) (id string, err error) {
	no := errors.New("the server in Docker does not know this computer by its key, so it is another server than the app uses")
	if key == "" {
		return "", no
	}
	text, err := d.says("cp", d.container+":"+data+"/devices.json", "-")
	if err != nil {
		return "", no
	}
	in := tar.NewReader(strings.NewReader(text))
	if h, err := in.Next(); err != nil || h.Typeflag != tar.TypeReg {
		return "", no
	}
	var all []struct {
		ID, Key  string
		Computer bool
	}
	if json.NewDecoder(io.LimitReader(in, mostSmall)).Decode(&all) != nil {
		return "", no
	}
	sum := sha256.Sum256([]byte(key))
	for _, x := range all {
		if x.Computer && x.ID != "" && x.Key == hex.EncodeToString(sum[:]) {
			return x.ID, nil
		}
	}
	return "", no
}

// device is nothing if the server is not replaced here.
func (d *dock) device() string {
	if d == nil {
		return ""
	}
	return d.computer
}

// asks gives workmate-server in the container a word of an update.
func (d *dock) asks(ctx context.Context, out io.Writer, args ...string) int {
	said := &counted{w: out}
	code, err := d.docker.Docker(ctx, nil, said, append([]string{"exec", d.Name, "workmate-server", "update"}, args...)...)
	switch {
	case err == nil:
		return 0
	case code == server.UpdateOffNow && said.n == 0, code < 0, code > server.UpdateNoServer:
		return server.UpdateNoServer // it was Docker that said this
	}
	return code
}

type counted struct {
	w io.Writer
	n int
}

func (c *counted) Write(b []byte) (int, error) {
	c.n += len(b)
	return c.w.Write(b)
}

// ---- Which image it is ----

// means gives the IDs that Docker can have for the image in a file of docker save. An ID is
// a hash of all that is in an image, so it says more than a name. Which one Docker uses
// depends on how it keeps images: that of the settings of the image, or that of the list
// with its layers. The file has to hold this one image under this one name.
func means(file []byte, name string) ([]string, error) {
	no := errors.New("the image of the server in the release is not one that Docker made of " + name)
	small := map[string][]byte{}
	for in := tar.NewReader(bytes.NewReader(file)); ; {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, no
		}
		if h.Typeflag != tar.TypeReg || h.Size > mostSmall {
			continue
		}
		if small[h.Name] != nil { // Docker could take the other one
			return nil, no
		}
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, no
		}
		small[h.Name] = append([]byte{}, b...)
	}
	var list []struct {
		Config   string
		RepoTags []string
	}
	if json.Unmarshal(small["manifest.json"], &list) != nil || len(list) != 1 || !slices.Equal(list[0].RepoTags, []string{name}) {
		return nil, no
	}
	settings, ok := small[list[0].Config]
	if !ok {
		return nil, no
	}
	config := "sha256:" + hashOf(settings)
	ids := []string{config}
	type entry struct {
		Digest   string
		Platform struct{ OS, Architecture string }
	}
	type listing struct {
		Manifests []entry
		Config    entry
	}
	index, ok := small["index.json"]
	if !ok { // of an older Docker, which knows only the first kind of ID
		return ids, nil
	}
	var top listing
	if json.Unmarshal(index, &top) != nil || len(top.Manifests) != 1 {
		return nil, no
	}
	found := false
	var follow func(digest string, deep int) bool
	follow = func(digest string, deep int) bool {
		sum, _ := strings.CutPrefix(digest, "sha256:")
		b, ok := small["blobs/sha256/"+sum]
		var x listing
		if !ok || hashOf(b) != sum || json.Unmarshal(b, &x) != nil || deep > 2 {
			return false
		}
		if len(x.Manifests) == 0 {
			if x.Config.Digest != config {
				return false
			}
			found = true
		}
		ids = append(ids, digest)
		for _, m := range x.Manifests {
			if m.Platform.OS == "unknown" { // how it was built, which never runs
				continue
			}
			if !follow(m.Digest, deep+1) {
				return false
			}
		}
		return true
	}
	if !follow(top.Manifests[0].Digest, 0) || !found {
		return nil, no
	}
	return ids, nil
}

// loads gives Docker the image of the release, just after it was proved once more. A disk
// that is full shows here, when nothing was touched yet.
func (r *runner) loads() error {
	d, l := r.st.Docker, r.o.offer.List
	f, err := l.Packed(ready.ForServer, d.system)
	if err != nil {
		return err
	}
	file, err := unpacked(filepath.Join(filepath.Dir(r.o.offer.Release.Path), imageName), f)
	if err != nil {
		return err
	}
	name := d.Image + ":" + l.Version
	ids, err := means(file, name)
	if err != nil {
		return err
	}
	if slices.Contains(ids, d.Old) { // it stayed there when only the app went back
		d.New, d.Release = ids, l.Version
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.t.Command)
	defer cancel()
	if _, err := d.docker.Docker(ctx, bytes.NewReader(file), io.Discard, "load"); err != nil {
		if strings.Contains(err.Error(), "no space left") {
			return errors.New("the disk of Docker is full, so the new server could not be loaded")
		}
		return fmt.Errorf("Docker could not load the new server: %s", clip(err.Error(), 300))
	}
	id, err := d.says("image", "inspect", "--format", "{{.Id}}", name)
	at := slices.Index(ids, id)
	if err != nil || at < 0 {
		return errors.New("what Docker loaded is not the image of the release")
	}
	ids[0], ids[at] = ids[at], ids[0]
	d.New, d.Release = ids, l.Version
	passed("loaded")
	return nil
}

// renews reports whether there is another image to put there.
func (d *dock) renews() bool { return d != nil && len(d.New) > 0 && !slices.Contains(d.New, d.Old) }

// sameDocker looks once more, now that no session is at work here: one could have changed
// compose.yaml or the container since the look at the start. It is the last thing before
// the server is touched, and what Compose would make is the last thing in it.
func (r *runner) sameDocker() error {
	d := r.st.Docker
	if d.renews() {
		if _, err := d.says("image", "inspect", "--format", "{{.Id}}", d.New[0]); err != nil {
			return errors.New("the image of the new server is not in Docker any more")
		}
	}
	now, err := r.o.inDocker()
	if err != nil {
		return err
	}
	if now.container != d.container || now.Old != d.Old || !slices.Equal(now.Compose, d.Compose) {
		return errors.New("the server in Docker was replaced meanwhile")
	}
	d.Made = now.Made
	return nil
}

// stillMakes looks before the old server comes back, which can be days after a cut: a file
// that changed since would give it what nobody saw. What Compose makes has to be as it was
// then, or as the container that is there now, which a person can have made by hand.
func (d *dock) stillMakes() error {
	want, err := d.composed()
	if err != nil || want.print() == d.Made {
		return err
	}
	c, err := d.only()
	if err != nil {
		return err
	}
	return d.fits(&c, want)
}

// ---- Putting it there ----

// puts gives the name of the service to the new image, or to the old one again, and lets
// Compose make the container of it. An ID leads to the image that was looked at, whatever
// got its name since. It can be done again at each point where it was cut off.
func (d *dock) puts(ctx context.Context, fresh bool) error {
	does := func(point string, args ...string) error {
		if _, err := d.docker.Docker(ctx, nil, io.Discard, args...); ctx.Err() != nil {
			return errors.New("Docker did not end")
		} else if err != nil {
			return fmt.Errorf("Docker failed: %s", clip(err.Error(), 300))
		}
		passed(point)
		return nil
	}
	ids := []string{d.Old}
	if !fresh {
		if err := d.stillMakes(); err != nil {
			return err
		}
	} else {
		ids = d.New
		if err := does("kept the server", "tag", d.Old, d.Image+":"+keptTag); err != nil {
			return err
		}
	}
	if err := does("named the server", "tag", ids[0], d.Image); err != nil {
		return err
	}
	// Only this service: another one in compose.yaml is not compared, so it is not started.
	if err := does("ran a command", append(slices.Clone(d.Compose), "up", "-d", "--no-build", "--no-deps", service)...); err != nil {
		return err
	}
	c, err := d.only()
	if err != nil {
		return err
	}
	if !slices.Contains(ids, c.Image) {
		return errors.New("Docker Compose made the server of another image")
	}
	d.Name = strings.TrimPrefix(c.Name, "/")
	return nil
}

// tidy takes away the images of earlier releases, by their names. The one from before this
// update keeps its other name, and what a person built or named is never touched. What a
// container still uses stays.
func (d *dock) tidy() {
	now, err := release.Number(d.Release)
	if err != nil {
		return
	}
	list, err := d.says("image", "ls", "--filter", "reference="+d.Image, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return
	}
	for _, name := range strings.Fields(list) {
		tag, ok := strings.CutPrefix(name, d.Image+":")
		if n, err := release.Number(tag); ok && err == nil && n < now {
			d.says("image", "rm", name)
		}
	}
}
