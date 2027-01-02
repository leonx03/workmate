package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
)

// The app looks by itself for a release, fetches it and proves it. Then the program
// workmate-update of that release puts it ready, and the button is there as for each
// version. Nothing is unpacked, started, shown or written to the disk before the list is
// proved, and of each file nothing before its size and hash are right.

// releaseTimes are fields, so that a test can make them short.
type releaseTimes struct {
	First time.Duration // from the start to the first look, at least
	More  time.Duration // and up to this longer, by chance, so that not all apps ask at once
	Every time.Duration
	Again time.Duration // after a look that failed
	Least time.Duration // between two looks, whatever a person presses
	Tick  time.Duration // how often to see by the clock whether it is time; a timer can stand still while the computer sleeps
	Still time.Duration // how long a connection may bring nothing
	Put   time.Duration // for the program that puts it ready
}

var usualReleases = releaseTimes{First: 2 * time.Minute, More: 8 * time.Minute, Every: 6 * time.Hour, Again: time.Hour, Least: time.Minute,
	Tick: 30 * time.Second, Still: time.Minute, Put: 10 * time.Minute}

// What Config.Updates can be, besides nothing: then the app looks.
const (
	updatesOff = "off"
	updatesEnd = "ends" // switched off, and what was ready from there still has to go
)

// What a look found, as the window hears it.
const (
	foundNewest  = "newest"  // it runs already
	foundOwn     = "own"     // an own build runs that is newer
	foundNoTime  = "notime"  // an own build runs that nothing can be compared with
	foundFetch   = "fetch"   // it is being fetched
	foundReady   = "ready"   // there is a button for it
	foundStays   = "stays"   // a person put something newer ready
	foundRefused = "refused" // it is not proved, or older
	foundUnfit   = "unfit"   // it is proved, and cannot be put ready here
	foundAway    = "away"    // GitHub could not be reached
	foundDisk    = "disk"    // it could not be written
	foundBusy    = "busy"    // an update is not over yet
)

// ReleaseState is what Settings shows of it. Version is only there once the list that
// says it is proved.
type ReleaseState struct {
	On      bool   `json:"on"`
	Busy    bool   `json:"busy"`            // it looks now
	Found   string `json:"found,omitempty"` // nothing if it did not look yet since the start
	Version string `json:"version,omitempty"`
	Why     string `json:"why,omitempty"`
	At      int64  `json:"at,omitempty"`  // when GitHub answered last
	Own     int64  `json:"own,omitempty"` // from when the own build is
	Got     int64  `json:"got,omitempty"` // bytes of All
	All     int64  `json:"all,omitempty"`
	Cut     string `json:"cut,omitempty"` // why an update that was cut off is not ended
}

type releases struct {
	on     bool // this build looks at all
	times  releaseTimes
	client *http.Client

	// Only tests put others here: no setting and nothing in the environment can.
	address func() (string, error)
	build   func() release.Build
	now     func() time.Time // by the clock of the computer, so that sleep counts
	write   func(path string, b []byte) error
	run     func(ctx context.Context, program ready.File, args ...string) (string, error)

	wake chan struct{}

	mu    sync.Mutex
	state ReleaseState
	asked bool      // a person wants a look
	last  time.Time // when GitHub was asked last
	next  time.Time
	stop  context.CancelFunc // of the look that goes on
}

func (r *releases) open(looks bool) {
	_, noKey := ready.Keys()
	_, noAddress := release.Address()
	r.on = looks && release.Looks && noKey == nil && noAddress == nil
	r.times, r.address, r.build, r.write = usualReleases, release.Address, server.Build, store.WriteFile
	r.now = func() time.Time { return time.Now().Round(0) }
	r.run = func(ctx context.Context, program ready.File, args ...string) (string, error) {
		return program.Run(ctx, args...)
	}
	r.wake = make(chan struct{}, 1)
	way := http.DefaultTransport.(*http.Transport).Clone()
	way.DisableCompression, way.ResponseHeaderTimeout = true, 30*time.Second
	r.client = &http.Client{Transport: way, CheckRedirect: r.follows} // without a jar, so without cookies
}

// mayLook reports whether GitHub may be asked something now.
func (a *App) mayLook() bool {
	cfg := a.Config()
	return a.releases.on && cfg.Updates == "" && cfg.Home != HomeAsk
}

// releaseState is nothing in a build that does not look for releases.
func (a *App) releaseState() *ReleaseState {
	r := &a.releases
	if !r.on {
		return nil
	}
	cut := a.update.cutSays()
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.state
	if x.On = a.Config().Updates == ""; !x.On {
		return &ReleaseState{Cut: cut}
	}
	x.Cut = cut
	return &x
}

func (r *releases) wakes() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// SetUpdates switches the looking on or off. Off ends what goes on, and takes away what
// was ready from there.
func (a *App) SetUpdates(on bool) error {
	r := &a.releases
	if !r.on {
		return errors.New("this build of Workmate does not look for new versions")
	}
	if on == (a.Config().Updates == "") {
		return nil
	}
	if err := a.keep(func(c *Config) {
		if c.Updates = updatesEnd; on {
			c.Updates = ""
		}
	}); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.next = r.last.Add(r.times.Least) // soon, but also this is no way to ask more often
	} else if r.stop != nil {
		r.stop()
	}
	r.state = ReleaseState{At: r.state.At}
	r.wakes()
	return nil
}

// LookNow is for a person who does not want to wait.
func (a *App) LookNow() error {
	r := &a.releases
	if !a.mayLook() {
		return errors.New("Workmate does not look for new versions now")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Busy {
		return nil
	}
	// A clock that was set back does not make a person wait.
	if since := r.now().Sub(r.last); since >= 0 && since < r.times.Least {
		return errors.New("Workmate looked less than a minute ago; try it again in a moment")
	}
	r.asked, r.state.Busy = true, true
	r.wakes()
	return nil
}

// watchReleases looks until ctx ends.
func (a *App) watchReleases(ctx context.Context) {
	r := &a.releases
	if !r.on {
		return
	}
	r.mu.Lock()
	r.next = r.now().Add(r.times.First + rand.N(r.times.More+1))
	r.mu.Unlock()
	for ctx.Err() == nil {
		if a.Config().Updates == updatesEnd {
			a.endReleases()
		} else if a.mayLook() && r.due() {
			a.lookOnce(ctx)
		}
		select {
		case <-time.After(r.times.Tick):
		case <-r.wake:
		case <-ctx.Done():
		}
	}
}

func (r *releases) due() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.next.Sub(now) > max(r.times.Every, r.times.First+r.times.More) {
		r.next = now // the clock was set back
	}
	return r.asked || !now.Before(r.next)
}

// lookOnce looks once, and keeps what it found.
func (a *App) lookOnce(ctx context.Context) {
	r := &a.releases
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.asked, r.state.Busy, r.stop = false, true, cancel
	r.mu.Unlock()
	if !a.mayLook() { // it was switched off just before there was a stop
		cancel()
	}
	x := a.finds(ctx)
	r.client.CloseIdleConnections()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop = nil
	if ctx.Err() != nil {
		r.state = ReleaseState{At: r.state.At}
		return
	}
	x.At = r.state.At
	if x.Found != r.state.Found || x.Version != r.state.Version {
		log.Printf("a look for a release: %s %s %s", x.Found, x.Version, x.Why)
	}
	r.state = x
	r.next = r.now().Add(r.times.Every)
	if slices.Contains([]string{foundAway, foundDisk, foundUnfit, foundBusy}, x.Found) {
		r.next = r.now().Add(r.times.Again)
	}
}

// refusal is a release that may not be used, with why. That says nothing of what is in it.
type refusal string

func (e refusal) Error() string { return string(e) }

const (
	notProved = refusal("it is not proved to come from Workmate")
	offGitHub = refusal("GitHub led to an address that is not of GitHub")
	olderOne  = refusal("it is older than a version that was here before")
)

// unwritten is what the disk did not take, and noFit what does not fit this computer.
type (
	unwritten struct{ error }
	noFit     struct{ error }
)

// finds looks, and does all that has to be done with what it finds.
func (a *App) finds(ctx context.Context) (x ReleaseState) {
	build := a.releases.build()
	if build.Number == 0 && build.Time.IsZero() {
		return ReleaseState{Found: foundNoTime} // so there is nothing to ask either
	}
	if build.Number == 0 {
		x.Own = build.Time.UnixMilli()
	}
	err := a.takes(ctx, build, &x)
	var no refusal
	var disk unwritten
	var not noFit
	switch {
	case err == nil || ctx.Err() != nil:
	case errors.As(err, &no):
		x.Found, x.Why = foundRefused, no.Error()
		a.clearReleases("")
	case errors.As(err, &disk):
		x.Found, x.Why = foundDisk, disk.Error()
		if store.Full(disk.error) {
			x.Why = "the disk is full"
		}
	case errors.As(err, &not):
		x.Found, x.Why = foundUnfit, line(not.Error())
	default:
		x.Found = foundAway
		log.Printf("a look for a release: %v", err)
	}
	return x
}

// takes fills in what it finds, or gives why it cannot go on.
func (a *App) takes(ctx context.Context, build release.Build, x *ReleaseState) error {
	r, dir := &a.releases, a.opt.Dir
	if !a.update.isQuiet(dir) {
		x.Found = foundBusy
		return nil
	}
	at, err := r.address()
	if err != nil {
		return err
	}
	keys, err := ready.Keys()
	if err != nil {
		return err
	}
	signed, err := a.download(ctx, at, release.MaxList, nil)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.state.At = r.now().UnixMilli()
	r.mu.Unlock()
	l, err := release.Open(signed, keys)
	if err != nil {
		log.Printf("a release is refused: %v", err)
		return notProved
	}
	x.Version = l.Version
	seen, err := ready.Seen(dir)
	if err != nil {
		return unwritten{err}
	}
	if err := l.Newer(build, seen); l.Number < seen || l.Number < build.Number {
		return olderOne
	} else if err != nil {
		if x.Found = foundOwn; build.Number > 0 {
			x.Found = foundNewest
		}
		return nil
	}
	if now := a.offered(); now != nil && a.goesBefore(now, l, x) {
		return nil
	} else if a.needsItsWords(now) {
		x.Found = foundBusy
		return nil
	}
	a.clearReleases(l.Version) // first, so that there is room
	program, err := a.fetchAll(ctx, at, l, signed, x)
	if err != nil {
		return err
	}
	return a.puts(ctx, program, l, x)
}

// goesBefore reports whether what is ready now stays: this release itself, or an own
// build of a later commit.
func (a *App) goesBefore(now *ready.Offer, l *release.List, x *ReleaseState) bool {
	if now.List != nil {
		x.Found = foundReady
		return now.List.Number == l.Number
	}
	info, err := buildinfo.ReadFile(now.New.Path)
	x.Found = foundStays
	return err == nil && release.Of("", info).Time.After(l.Time)
}

// maxPacked is far more than a file of a release is. It has to fit in the memory.
const maxPacked = 200 << 20

// needs are the files of a release for this computer. The image is always one of Linux.
func (a *App) needs(l *release.List) (list []release.File, err error) {
	for _, use := range []string{ready.ForUpdate, ready.ForApp} {
		f, err := l.Packed(use, ready.System)
		if err != nil {
			return nil, noFit{err}
		}
		list = append(list, f)
	}
	if f, err := l.Packed(ready.ForAdmin, ready.System); err == nil { // only Windows has one
		list = append(list, f)
	}
	if a.Config().Home != HomeHere {
		f, err := l.Packed(ready.ForServer, "linux/amd64")
		if err != nil {
			return nil, noFit{err}
		}
		list = append(list, f)
	}
	return list, nil
}

func isThat(b []byte, c release.Content) bool {
	sum := sha256.Sum256(b)
	return int64(len(b)) == c.Size && hex.EncodeToString(sum[:]) == c.Sum
}

// fetchAll brings the files of a list that was proved to its folder, and gives the program
// that puts them ready. A file stays in memory until it is proved, packed and unpacked, so
// what was cut off leaves nothing behind. One that is there already is not fetched again.
func (a *App) fetchAll(ctx context.Context, at string, l *release.List, signed []byte, x *ReleaseState) (program ready.File, err error) {
	r := &a.releases
	list, err := a.needs(l)
	if err != nil {
		return program, err
	}
	to := filepath.Join(ready.Releases(a.opt.Dir), l.Version)
	if err := os.MkdirAll(to, 0o700); err != nil {
		return program, unwritten{err}
	}
	defer debug.FreeOSMemory() // all of it went through the memory, and the app is there all day
	x.Found = foundFetch
	for _, f := range list {
		x.All += f.Size
	}
	shows := func(n int64) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if ctx.Err() == nil { // else it was switched off, and that shows
			x.Got += n
			was := r.state.At
			r.state = *x
			r.state.Busy, r.state.At = true, was
		}
	}
	shows(0)
	// The files of this release, and not of one that came after its list was read.
	from := strings.Replace(strings.TrimSuffix(at, release.Signed), "/latest/download/", "/download/"+l.Version+"/", 1)
	var updater []byte
	for i, f := range list {
		if f.Size > maxPacked || f.Unpacked.Size > maxPacked {
			return program, refusal("its files are too large")
		}
		path := filepath.Join(to, f.Name)
		b, err := ready.ReadMost(path, f.Size)
		have := err == nil && isThat(b, f.Content)
		if have {
			shows(f.Size)
		} else if b, err = a.download(ctx, from+f.Name, f.Size, shows); err != nil {
			return program, err
		} else if !isThat(b, f.Content) {
			log.Printf("a release is refused: %s is not the file of the list", f.Name)
			return program, notProved
		}
		open, err := packed.OpenTo(b, f.Unpacked.Size)
		if err != nil || !isThat(open, *f.Unpacked) {
			log.Printf("a release is refused: what is in %s is not what the list says", f.Name)
			return program, notProved
		}
		if i == 0 {
			updater = open
		}
		if ctx.Err() != nil {
			return program, ctx.Err()
		}
		if !have {
			if err := r.write(path, b); err != nil {
				return program, unwritten{err}
			}
		}
	}
	program = ready.File{Path: filepath.Join(to, "workmate-update"), Sum: list[0].Unpacked.Sum}
	if runtime.GOOS == "windows" {
		program.Path += ".exe"
	}
	if err := r.write(filepath.Join(to, release.Signed), signed); err != nil {
		return program, unwritten{err}
	}
	if ready.Same(program) != nil { // one that is there can be in use
		if err := r.write(program.Path, updater); err != nil {
			return program, unwritten{err}
		}
	}
	if err := os.Chmod(program.Path, 0o700); err != nil {
		return program, unwritten{err}
	}
	return program, nil
}

// puts lets the program of the release write the offer. That one proves all once more, and
// knows whether the server in Docker can be replaced.
func (a *App) puts(ctx context.Context, program ready.File, l *release.List, x *ReleaseState) error {
	r, dir := &a.releases, a.opt.Dir
	self, err := os.Executable()
	if err != nil {
		return noFit{err}
	}
	args := []string{"-ready", "-release", filepath.Join(filepath.Dir(program.Path), release.Signed), "-app", self, "-settings", dir}
	if server.Release != "" {
		args = append(args, "-running", server.Release)
	}
	var said string
	if a.needsItsWords(a.offered()) || !a.update.atRest(dir, func() {
		// All of it is proved now. Not sooner: an update to the release of before that began
		// meanwhile would find that this one is the highest, and stop.
		if err = ready.Saw(dir, l.Number); err != nil {
			err = unwritten{err}
			return
		}
		ctx, cancel := context.WithTimeout(ctx, r.times.Put)
		defer cancel()
		said, err = r.run(ctx, program, args...)
	}) {
		x.Found = foundBusy
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.As(err, new(unwritten)) {
		return err
	} else if err != nil {
		// Its first line is for a person. Without one it did not even begin.
		first, _, _ := strings.Cut(said, "\n")
		return noFit{errors.New(cmp.Or(strings.TrimSpace(first), "the program that updates did not work: "+err.Error()))}
	}
	now, err := ready.Read(dir)
	if err != nil {
		return noFit{err}
	}
	switch {
	case now == nil:
		x.Found = foundNewest // it said that this is there already
	case now.List == nil:
		x.Found = foundStays
	default:
		x.Found = foundReady
	}
	a.clearReleases("")
	return nil
}

// isQuiet is quiet for who does not hold the lock.
func (u *updating) isQuiet(dir string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.quiet(dir)
}

// endReleases takes away what was ready from a release, once it was switched off. While an
// update is busy, or has to be ended with what is ready, nothing changes. It comes back later.
func (a *App) endReleases() {
	if last := ready.Last(a.opt.Dir); halfway(last) && last.Offer != "" {
		return
	}
	gone := false
	a.update.atRest(a.opt.Dir, func() {
		if err := ready.Drop(a.opt.Dir, func(x ready.Offer) bool { return x.Release != nil }); err != nil {
			log.Printf("a release that was ready could not be taken away: %v", err)
			return
		}
		gone = a.clearReleases("")
	})
	if !gone {
		return
	}
	if err := a.keep(func(c *Config) {
		if c.Updates == updatesEnd { // else it is on again
			c.Updates = updatesOff
		}
	}); err != nil {
		log.Printf("the settings could not be saved: %v", err)
	}
}

// clearReleases takes away the releases in the settings, but for the one that is kept and
// each file that the offer has. It removes only what Workmate puts there, never while an
// update is busy, and reports whether all of that went. One that was cut off goes back with
// what is beside the app, and with the offer, which stays.
func (a *App) clearReleases(keep string) bool {
	dir := a.opt.Dir
	if !a.update.isQuiet(dir) {
		return false
	}
	var used []string
	if err := ready.Drop(dir, func(x ready.Offer) bool { // only to read it, also one that is refused
		for _, f := range x.All() {
			used = append(used, filepath.Clean(f.Path))
		}
		if x.Release != nil {
			used = append(used, filepath.Clean(x.Release.Path))
		}
		return false
	}); err != nil {
		return false
	}
	all, err := os.ReadDir(ready.Releases(dir))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	went := true
	for _, d := range all {
		if _, err := release.Number(d.Name()); err != nil || !d.IsDir() || d.Name() == keep {
			continue
		}
		in := filepath.Join(ready.Releases(dir), d.Name())
		files, _ := os.ReadDir(in)
		for _, f := range files {
			name := strings.TrimSuffix(f.Name(), ".exe")
			ours := strings.HasPrefix(name, ".new-") || strings.HasSuffix(name, ".zst") ||
				slices.Contains([]string{release.Signed, "workmate", "workmate-update", "workmate-admin"}, name)
			if path := filepath.Join(in, f.Name()); ours && !slices.Contains(used, path) {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					went = false
				}
			}
		}
		os.Remove(in) // only if nothing is in it any more
	}
	return went
}

// ---- The network ----

// follows lets a request go on only to GitHub, and with https. For a test, whose address is
// on this computer, only that same server counts.
func (r *releases) follows(q *http.Request, via []*http.Request) error {
	q.Header.Del("Referer") // Go tells there where it came from
	if len(via) > 5 {
		return errors.New("it goes on to another address each time")
	}
	if !maySend(via[0].URL, q.URL) {
		return offGitHub
	}
	return nil
}

func maySend(first, to *url.URL) bool {
	if first.Hostname() == "127.0.0.1" {
		return to.Scheme == first.Scheme && to.Host == first.Host && to.User == nil
	}
	host := strings.ToLower(to.Hostname())
	return to.Scheme == "https" && to.User == nil && (to.Port() == "" || to.Port() == "443") &&
		(host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com"))
}

// download gets one file of at most this size. It says nothing of itself but workmate.
func (a *App) download(ctx context.Context, at string, most int64, got func(int64)) ([]byte, error) {
	r := &a.releases
	if !a.mayLook() {
		return nil, context.Canceled
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", "workmate")
	r.mu.Lock()
	r.last = r.now()
	r.mu.Unlock()
	resp, err := r.client.Do(q)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answers %s", resp.Status)
	}
	if resp.ContentLength > most {
		return nil, refusal("it is larger than it may be")
	}
	still := time.AfterFunc(r.times.Still, cancel)
	defer still.Stop()
	var b bytes.Buffer
	b.Grow(int(max(resp.ContentLength, 0)) + bytes.MinRead)
	_, err = io.Copy(&b, io.LimitReader(readFunc(func(p []byte) (int, error) {
		n, err := resp.Body.Read(p)
		if still.Reset(r.times.Still); n > 0 && got != nil {
			got(int64(n))
		}
		return n, err
	}), most+1))
	if err != nil {
		return nil, err // cut off; one that is whole and too small is for who knows its size
	}
	if int64(b.Len()) > most {
		return nil, refusal("it is larger than it may be")
	}
	return b.Bytes(), nil
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }
