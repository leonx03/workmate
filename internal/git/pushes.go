package git

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/kinds"
)

// Pushes is what decides where a push goes that names nothing: the branch that a
// folder is on, and the settings of git.
type Pushes struct {
	Now string // the branch, or nothing if the folder is on none

	dir     string
	set     map[string][]string // the values of each setting, the last one counts most
	remotes []string
	from    []string // where the branch can come from, if that is more than one remote
}

// A Way is where a push goes that names no branch.
type Way struct {
	// Remotes are names or addresses. The first is the one that git uses. With more
	// it cannot be told which one it is.
	Remotes []string
	// Branch is as a push can name it. It is empty if it cannot be told, or if the
	// settings send more than one.
	Branch string
}

// PushesOf reads that. With an error it is not known.
func PushesOf(ctx context.Context, dir string) (Pushes, error) {
	var now string
	var failed error
	var both sync.WaitGroup
	both.Go(func() { now, failed = BranchOf(ctx, dir) })
	list, err := run(ctx, dir, "config", "--null", "--get-regexp", `^(push\.(default|followtags)|tag\.gpgsign|remote\..*|checkout\.defaultremote|branch\.autosetupmerge|branch\..*\.(remote|pushremote|merge))$`)
	if both.Wait(); failed != nil {
		return Pushes{}, failed
	} else if err != nil && !no(ctx, err) {
		return Pushes{}, err
	}
	p := Pushes{Now: now, dir: dir, set: map[string][]string{}}
	for x := range strings.SplitSeq(strings.TrimSuffix(list, "\x00"), "\x00") {
		key, value, ok := strings.Cut(x, "\n")
		if !ok { // without a value it is a yes
			value = "true"
		}
		p.set[key] = append(p.set[key], value)
		rest, ok := strings.CutPrefix(key, "remote.")
		if i := strings.LastIndex(rest, "."); ok && i > 0 && !slices.Contains(p.remotes, rest[:i]) {
			p.remotes = append(p.remotes, rest[:i])
		}
	}
	return p, nil
}

func (p Pushes) last(key string) string {
	if list := p.set[key]; len(list) > 0 {
		return list[len(list)-1]
	}
	return ""
}

func (p Pushes) on(key string) bool { return p.last(key) != "" && !off(p.last(key)) }

func off(value string) bool {
	return slices.Contains([]string{"false", "no", "off", "0"}, strings.ToLower(value))
}

// To gives where a push goes to a remote or an address, or with nothing to the one
// that the settings say.
func (p Pushes) To(remote string) (w Way) {
	how, mine := p.last("push.default"), "branch."+p.Now+"."
	upstream := p.upstream()
	if w.Remotes = []string{remote}; remote == "" {
		w.Remotes = p.uses()
		if r := p.last(mine + "remote"); upstream && r != "" && !slices.Contains(w.Remotes, r) {
			w.Remotes = append(w.Remotes, r)
		}
	}
	at := "remote." + w.Remotes[0] + "."
	if p.Now == "" || p.on(at+"mirror") {
		return w
	}
	if refs := p.set[at+"push"]; len(refs) > 0 {
		if len(refs) == 1 {
			w.Branch = p.single(refs[0])
		}
		return w
	}
	merge := p.set[mine+"merge"]
	switch {
	case slices.Contains([]string{"", "simple", "current", "nothing"}, how), upstream && len(merge) == 0:
		// With simple git refuses to push to a branch of another name.
		w.Branch = "refs/heads/" + p.Now
	case upstream && len(merge) == 1 && strings.HasPrefix(merge[0], "refs/heads/"):
		w.Branch = merge[0]
	}
	return w
}

func (p Pushes) upstream() bool {
	how := p.last("push.default")
	return how == "upstream" || how == "tracking"
}

// Named gives where a branch goes that a push names without a colon, in full. It is
// nothing if that is not surely one place. With fresh it is not told what the branch
// follows.
func (p Pushes) Named(remote, name string, fresh bool) string {
	refs, full := p.set["remote."+remote+".push"], "refs/heads/"+name
	unknown := strings.Contains(name, "$")
	if len(refs) > 0 && (unknown || slices.ContainsFunc(refs, func(r string) bool { return strings.HasPrefix(r, "^") })) {
		return ""
	}
	for _, ref := range refs { // the first one that fits counts
		from, to, two := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
		if !two {
			to = from
		}
		begin, end, more := strings.Cut(from, "*")
		if from != full && !(more && len(full) >= len(begin)+len(end) && strings.HasPrefix(full, begin) && strings.HasSuffix(full, end)) {
			continue
		}
		if more {
			to = strings.Replace(to, "*", full[len(begin):len(full)-len(end)], 1)
		}
		if strings.HasPrefix(to, "refs/heads/") || strings.HasPrefix(to, "refs/tags/") {
			return to
		}
		return ""
	}
	if !p.upstream() {
		return full
	} else if unknown || fresh {
		return ""
	}
	// Without a remote it follows nothing.
	merge, from := p.set["branch."+name+".merge"], p.last("branch."+name+".remote")
	if len(merge) != 1 || from == "" && merge[0] != "HEAD" {
		return full
	} else if strings.HasPrefix(merge[0], "refs/heads/") {
		return merge[0]
	}
	return ""
}

// Place gives under which name the branches of a remote are kept here. With an error
// that is not known.
func (p Pushes) Place(remote string) (string, error) {
	place := ""
	for _, ref := range p.set["remote."+remote+".fetch"] {
		from, to, _ := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
		name, ok := strings.CutPrefix(from, "refs/heads/")
		at, here := strings.CutPrefix(to, "refs/remotes/")
		if !ok || !here {
			continue
		}
		is, ok := strings.CutSuffix(at, "/"+name)
		if !ok || place != "" && place != is {
			return "", fmt.Errorf("it is not known where the branches of %s are kept", remote)
		}
		place = is
	}
	return cmp.Or(place, remote), nil
}

// MainOf is MainOf for remotes that are kept here under their own name or another.
func (p Pushes) MainOf(ctx context.Context, remotes ...string) ([]string, error) {
	from := []string{}
	for _, r := range append([]string{"origin"}, remotes...) {
		place, err := p.Place(r)
		if err != nil {
			return nil, err
		}
		from = append(from, r, place)
	}
	return MainOf(ctx, p.dir, from...)
}

// Has reports whether a branch of a remote is known here. With an error that is not
// known.
func (p Pushes) Has(ctx context.Context, remote, name string) (bool, error) {
	place, err := p.Place(remote)
	if err != nil || !aRemote(place) {
		return false, err
	}
	return there(ctx, p.dir, "refs/remotes/"+place+"/"+name)
}

// Tags reports whether the settings let tags go along that have a text, and whether
// each new one has that.
func (p Pushes) Tags() (along, all bool) { return p.on("push.followtags"), p.on("tag.gpgsign") }

var atTime = regexp.MustCompile(`@\{(\d+)\}$`)

// Along gives a tag that would go along with what is sent to a remote, or nothing.
// Git sends each one with a text that leads to what the remote then has. One counts if
// it is of something that the remote does not have yet, or if it is newer than what was
// last heard of that remote. With all each branch here is sent.
func (p Pushes) Along(ctx context.Context, remote string, all bool, sent ...string) (string, error) {
	for _, s := range sent {
		if strings.HasPrefix(s, "-") {
			return "", fmt.Errorf("%q is not a name", s)
		}
	}
	list, err := run(ctx, p.dir, "for-each-ref", "--format=%(objecttype)|%(*objecttype)|%(*objectname)|%(taggerdate:unix)|%(refname:strip=2)", "refs/tags")
	if err != nil {
		return "", err
	}
	type tag struct {
		name, of string
		made     int64
	}
	tags := []tag{}
	for l := range strings.Lines(list) {
		if f := strings.SplitN(strings.TrimSpace(l), "|", 5); len(f) == 5 && f[0] == "tag" && (f[1] == "commit" || f[1] == "tag") {
			at, err := strconv.ParseInt(f[3], 10, 64)
			if err != nil || f[1] == "tag" { // of an older git, that says only the next one
				return f[4], nil
			}
			tags = append(tags, tag{f[4], f[2], at})
		}
	}
	if len(tags) == 0 {
		return "", nil
	}
	if !aRemote(remote) { // it can be one that has a name here
		for _, r := range p.remotes {
			if slices.Contains(slices.Concat(p.set["remote."+r+".url"], p.set["remote."+r+".pushurl"]), remote) {
				remote = r
				break
			}
		}
	}
	there := []string{}
	if aRemote(remote) {
		place, err := p.Place(remote)
		if err != nil {
			return "", err
		}
		there = append(there, "--remotes="+place)
	}
	sent = slices.DeleteFunc(slices.Clone(sent), func(s string) bool { return strings.HasPrefix(s, "^") })
	begin := []string{"rev-list", "--ignore-missing"}
	sent = append(append([]string{"--end-of-options"}, sent...), "--")
	if all {
		sent = append([]string{"--branches"}, sent...)
	}
	fresh, err := run(ctx, p.dir, slices.Concat(begin, []string{"--not"}, there, []string{"--not"}, sent)...)
	if err != nil {
		return "", err
	}
	send := map[string]bool{}
	for l := range strings.Lines(fresh) {
		send[strings.TrimSpace(l)] = true
	}
	for _, t := range tags {
		if send[t.of] {
			return t.name, nil
		}
	}
	if len(there) == 0 {
		return "", nil
	}
	heard, err := run(ctx, p.dir, "log", "-g", "-1", "--date=unix", "--format=%gd", there[0])
	if err != nil {
		return "", err
	}
	m := atTime.FindStringSubmatch(heard)
	if m == nil { // nothing is kept of that
		return "", nil
	}
	last, _ := strconv.ParseInt(m[1], 10, 64)
	tags = slices.DeleteFunc(tags, func(t tag) bool { return t.made < last })
	if len(tags) == 0 {
		return "", nil
	}
	ask := slices.Clone(begin)
	for _, t := range tags {
		ask = append(ask, t.of)
	}
	apart, err := run(ctx, p.dir, slices.Concat(ask, []string{"--not"}, there, sent)...)
	if err != nil {
		return "", err
	}
	for _, t := range tags {
		if !strings.Contains(apart, t.of) {
			return t.name, nil
		}
	}
	return "", nil
}

// uses gives the remote that git takes for a push that names none.
func (p Pushes) uses() []string {
	if strings.Contains(p.Now, "$") { // it can be that of each branch
		out := slices.Clone(p.remotes)
		for key, values := range p.set {
			if strings.HasPrefix(key, "branch.") && (strings.HasSuffix(key, ".remote") || strings.HasSuffix(key, ".pushremote")) || key == "remote.pushdefault" {
				out = append(out, values[len(values)-1])
			}
		}
		if len(out) == 0 {
			return []string{"origin"}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	for _, key := range []string{"branch." + p.Now + ".pushremote", "remote.pushdefault", "branch." + p.Now + ".remote"} {
		if r := p.last(key); r != "" {
			return []string{r}
		}
	}
	if len(p.from) > 0 {
		return slices.Clone(p.from)
	}
	if len(p.remotes) == 1 {
		return slices.Clone(p.remotes)
	}
	return []string{"origin"}
}

// single gives the one place that a setting of a remote sends to, or nothing if it
// is not surely one branch.
func (p Pushes) single(ref string) string {
	from, to, two := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
	head := from == "HEAD" || from == "@"
	if !two && head {
		return "refs/heads/" + p.Now
	} else if !two {
		to = from
	}
	switch {
	case strings.ContainsAny(ref, "*^"), to == "", strings.HasPrefix(to, "refs/tags/"):
		return ""
	case strings.HasPrefix(to, "refs/"), two && (head || strings.HasPrefix(from, "refs/heads/")):
		return to
	}
	return ""
}

// split gives the remote and the branch of a name such as origin/x.
func (p Pushes) split(name string) (remote, branch string) {
	name = strings.TrimPrefix(strings.TrimPrefix(name, "refs/"), "remotes/")
	for _, r := range p.remotes {
		if rest, ok := strings.CutPrefix(name+"/", r+"/"); ok && len(r) > len(remote) {
			remote, branch = r, strings.TrimSuffix(rest, "/")
		}
	}
	return remote, branch
}

// follow makes that a branch follows another one, as git writes it down.
func (p *Pushes) follow(name, remote, branch string) {
	p.set = maps.Clone(p.set)
	p.set["branch."+name+".remote"], p.set["branch."+name+".merge"] = []string{remote}, []string{"refs/heads/" + branch}
	if branch == "" { // the main one there, whatever its name is
		p.set["branch."+name+".merge"] = []string{"HEAD"}
	}
}

// After gives what decides after a step to another branch, and whether that is a
// step at all: a name can also be of a file.
func (p Pushes) After(ctx context.Context, s kinds.Switch) (next Pushes, went bool, err error) {
	next = p
	next.Now, next.from = s.Name, nil
	how := p.last("branch.autosetupmerge")
	remote, branch := p.split(s.Start)
	switch {
	case strings.Contains(s.Name, "$"):
		return next, true, nil
	case s.Track && !s.New: // it gets the name that it has there
		if remote, branch = p.split(s.Name); remote == "" {
			_, branch, _ = strings.Cut(s.Name, "/")
			next.Now = branch
			return next, true, nil
		}
		next.Now = branch
		next.follow(branch, remote, branch)
		return next, true, nil
	case s.New && remote != "":
		if s.Track || !off(how) && (how != "simple" || branch == s.Name) {
			next.follow(s.Name, remote, branch)
		}
		return next, true, nil
	case s.New:
		start := s.Start
		if start == "" {
			start = p.Now
		}
		switch r, m := p.last("branch."+start+".remote"), p.last("branch."+start+".merge"); {
		case strings.Contains(start, "@{") || strings.Contains(start, "$"):
			next.set = maps.Clone(p.set)
			next.set["branch."+s.Name+".merge"] = []string{"HEAD"}
		case how == "inherit" && r != "":
			next.follow(s.Name, r, strings.TrimPrefix(m, "refs/heads/"))
		case (how == "always" || s.Track) && start != "":
			next.follow(s.Name, ".", start)
		}
		return next, true, nil
	case p.last("branch."+s.Name+".remote") != "":
		return next, true, nil
	case s.Made && len(p.remotes) < 2: // it comes from there, or it is here
		return next, true, nil
	}

	names, _ := kinds.Names(s.Name)
	ask := []string{"for-each-ref", "--format=%(refname)"}
	for _, n := range names {
		ask = append(ask, "refs/heads/"+n)
		for _, r := range p.remotes {
			ask = append(ask, "refs/remotes/"+r+"/"+n)
		}
	}
	list, err := run(ctx, p.dir, ask...)
	if err != nil {
		return next, s.Made, err
	}
	there := strings.Fields(list)
	for _, n := range names {
		if slices.Contains(there, "refs/heads/"+n) {
			next.Now = n
			return next, true, nil
		}
	}
	from := []string{}
	for _, r := range p.remotes {
		if slices.Contains(there, "refs/remotes/"+r+"/"+s.Name) {
			from = append(from, r)
		}
	}
	if r := p.last("checkout.defaultremote"); slices.Contains(from, r) {
		from = []string{r}
	}
	switch {
	case off(how): // then it follows nothing
	case len(from) == 1:
		next.follow(s.Name, from[0], s.Name)
	default:
		next.from = from
	}
	return next, s.Made || len(from) > 0, nil
}

// RemotesTo gives the remotes that lead to a repository on GitHub, and those of
// which that cannot be told.
func RemotesTo(ctx context.Context, dir, repo string) (out []string, err error) {
	list, err := run(ctx, dir, "remote", "-v")
	if err != nil {
		return nil, err
	}
	for l := range strings.Lines(list) {
		name, address, _ := strings.Cut(strings.TrimSpace(l), "\t")
		if i := strings.LastIndex(address, " ("); i >= 0 {
			address = address[:i]
		}
		m := onGitHub.FindStringSubmatch(address)
		if leads := m != nil && strings.EqualFold(m[1], repo) || m == nil && unclear(address); leads && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// named is an address with a host that has no dot. That can be a name that only the
// settings of ssh know.
var named = regexp.MustCompile(`^(?:ssh://(?:[^@/]+@)?[\w-]+(?::\d+)?/|(?:[^@/\\:]+@)?[\w-]{2,}:[^/:@\\])`)

// unclear reports whether an address does not say on which host it is.
func unclear(address string) bool { return plain(address) == "" || named.MatchString(address) }
