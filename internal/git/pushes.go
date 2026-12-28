package git

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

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
	now, err := BranchOf(ctx, dir)
	if err != nil {
		return Pushes{}, err
	}
	list, err := run(ctx, dir, "config", "--null", "--get-regexp", `^(push\.default|remote\..*|checkout\.defaultremote|branch\.autosetupmerge|branch\..*\.(remote|pushremote|merge))$`)
	if err != nil && !no(ctx, err) {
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

func off(value string) bool {
	return slices.Contains([]string{"false", "no", "off", "0"}, strings.ToLower(value))
}

// To gives where a push goes to a remote or an address, or with nothing to the one
// that the settings say.
func (p Pushes) To(remote string) (w Way) {
	how, mine := p.last("push.default"), "branch."+p.Now+"."
	upstream := how == "upstream" || how == "tracking"
	if w.Remotes = []string{remote}; remote == "" {
		w.Remotes = p.uses()
		if r := p.last(mine + "remote"); upstream && r != "" && !slices.Contains(w.Remotes, r) {
			w.Remotes = append(w.Remotes, r)
		}
	}
	at := "remote." + w.Remotes[0] + "."
	if p.Now == "" || p.set[at+"mirror"] != nil && !off(p.last(at+"mirror")) {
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

// uses gives the remote that git takes for a push that names none.
func (p Pushes) uses() []string {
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

// AtRemote reports whether a branch of a remote is known here. With an error that is
// not known.
func AtRemote(ctx context.Context, dir, remote, name string) (bool, error) {
	if !aRemote(remote) {
		return false, nil
	}
	return there(ctx, dir, "refs/remotes/"+remote+"/"+name)
}
