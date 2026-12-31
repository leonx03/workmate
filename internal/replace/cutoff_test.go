package replace

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/ready"
)

// The app and its server in Docker, all of it cut off while both are being replaced. The app,
// the server and the program are the real ones; only Docker is made up. The app that starts
// then ends it, without a person.
func TestRealCutOffWithTheServerInDocker(t *testing.T) {
	for at, x := range map[string]struct{ step, app, server, outcome string }{
		"wrote server":     {stepServer, "old", "old", outcomeBack}, // before Docker did anything
		"named the server": {stepServer, "old", "old", outcomeBack},
		"ran a command":    {stepServer, "old", "old", outcomeBack}, // the new server runs
		"swapped":          {stepApp, "new", "newer", outcomeNew},
	} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, "old", "new")
			o.soon("the computer is known", func() bool { b, _ := os.ReadFile(filepath.Join(o.far, "computer")); return len(b) > 0 })
			o.docker.dir = filepath.Join(o.dir, "docker")
			if err := os.MkdirAll(o.docker.dir, 0o700); err != nil {
				t.Fatal(err)
			} else if err := os.WriteFile(filepath.Join(o.docker.dir, "docker.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			o.docker.change(func(x *made) {
				*x = made{Real: true, Server: o.far, System: "linux/amd64", Host: "unix:///var/run/docker.sock", Containers: 1, Image: ownImage, Key: "a-made-up-key",
					Images: map[string]string{"workmate-server": ownImage}, Does: map[string]string{ownImage: "old"}, Net: itsNet}
				x.Hash = x.hashes()
			})
			o.works()

			d := newDraft(t, filepath.Join(o.dir, "a release"), "2026.12.28", dayOf, programOf(t, "real-new"), programOf(t, "updater"))
			d.adds(ready.ForServer, imageOf("workmate-server:2026.12.28", "newer"))
			d.file(ready.ForServer).System = "linux/amd64"
			updater := filepath.Join(o.dir, "updater.exe")
			stand(t, updater, "updater")
			if out, err := o.env(exec.Command(updater, "-ready", "-release", d.signs(), "-app", o.app, "-settings", o.set, "-running", releaseOf["old"])).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			offer, err := ready.Read(o.set)
			if err != nil || offer == nil || !offer.Docker || offer.Reach+offer.Replace+offer.Back != "" {
				t.Fatalf("%+v %v", offer, err)
			}
			o.told(offer.ID)

			// The power goes: the program, the app and the server are all ended.
			off := filepath.Join(o.far, "power off")
			os.WriteFile(off, nil, 0o600)
			o.update(99, cutAt+"="+at, []string{"update", "-go", offer.ID, "-settings", o.set, "-running", releaseOf["old"]})
			for list, _ := runsFrom(o.app); len(list) > 0; list, _ = runsFrom(o.app) {
				end(list[0])
				time.Sleep(20 * time.Millisecond)
			}
			b, _ := os.ReadFile(filepath.Join(o.far, "pid"))
			if pid, err := strconv.Atoi(string(b)); err == nil {
				end(pid)
			}
			os.Remove(off)
			if s := ready.Last(o.set); s.Step != x.step {
				t.Fatalf("it was cut off at %+v", s)
			}

			// It comes back: Docker starts the server that it had, and a person signs in.
			now := o.docker.read()
			o.server(now.Does[now.Image])
			o.start()
			for began := time.Now(); ; time.Sleep(200 * time.Millisecond) {
				free, err := lock(filepath.Join(o.set, "replace.lock"))
				if err == nil {
					free()
				}
				if err == nil && ready.Last(o.set).Step == ready.Over {
					break
				} else if time.Since(began) > 3*time.Minute {
					t.Fatalf("nothing ends it: %+v", ready.Last(o.set))
				}
			}
			o.is(x.app, x.outcome)
			if got := o.status().Server; got != x.server {
				t.Errorf("the server is %q, want %q", got, x.server)
			}
			if now = o.docker.read(); now.Does[now.Image] != x.server || len(now.Unknown) > 0 {
				b, _ := json.Marshal(now)
				t.Errorf("Docker has %s", b)
			}
			o.once("slow a", "quick b", "quick c")
			if is(o.set, "offer.json") != (x.outcome == outcomeBack) {
				t.Error("it is ready still, or not any more")
			}
		})
	}
}
