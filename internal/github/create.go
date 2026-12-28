package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrUnreachable says that there is no way to GitHub now.
	ErrUnreachable = errors.New("GitHub cannot be reached now")
	// ErrExists says that there is a repository with this name.
	ErrExists = errors.New("this name exists already")
	// ErrNotAllowed says that this sign-in may not make one for this owner.
	ErrNotAllowed = errors.New("GitHub refuses: you may not make a repository there")
)

// Refused is a request that GitHub answered with a no.
type Refused struct {
	Code         int
	Status, Text string
	Why          error // *Limited or *SignOn, if GitHub says that it is one of those
}

func (r *Refused) Error() string { return fmt.Sprintf("GitHub: %s %s", r.Status, r.Text) }

// Limited says that GitHub takes no more requests for a while.
type Limited struct{ Until time.Time } // zero if GitHub does not say it

func (*Limited) Error() string { return "GitHub got too many requests and asks to wait" }

// SignOn says that an organisation first wants a single sign-on.
type SignOn struct{ Org string } // empty if GitHub does not say which one

func (s *SignOn) Error() string {
	who := s.Org
	if who == "" {
		who = "an organisation"
	}
	return "GitHub refuses: " + who + " first wants a single sign-on for the sign-in of this computer"
}

var signOnFor = regexp.MustCompile(`/(?:orgs|enterprises)/([\w.-]+)/sso`)

// whyRefused reads what GitHub says beside a no. The address for a single sign-on
// is good for signing in, so only the name of the organisation is kept.
func whyRefused(code int, text string, h http.Header, now time.Time) error {
	if sso := h.Get("X-GitHub-SSO"); strings.HasPrefix(strings.TrimSpace(sso), "required") {
		s := &SignOn{}
		if m := signOnFor.FindStringSubmatch(sso); m != nil {
			s.Org = m[1]
		}
		return s
	}
	after, left := h.Get("Retry-After"), h.Get("X-RateLimit-Remaining")
	if code != http.StatusTooManyRequests && (code != http.StatusForbidden || after == "" && left != "0" && !strings.Contains(strings.ToLower(text), "rate limit")) {
		return nil
	}
	l := &Limited{}
	if n, err := strconv.ParseInt(after, 10, 32); err == nil && n >= 0 {
		l.Until = now.Add(time.Duration(n) * time.Second)
	} else if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && n > 0 && left == "0" {
		l.Until = time.Unix(n, 0)
	}
	return l
}

// Owner is an account or organisation that can have repositories.
type Owner struct {
	Name string `json:"name"`
	Org  bool   `json:"org,omitempty"`
}

func plainly(err error) error {
	if u := (*url.Error)(nil); errors.As(err, &u) {
		return ErrUnreachable
	}
	if x := (*Refused)(nil); errors.As(err, &x) && x.Why != nil {
		return x.Why
	}
	return err
}

func (c *Client) me(ctx context.Context) (string, error) {
	var who struct{ Login string }
	if err := c.rest(ctx, http.MethodGet, "/user", nil, &who); err != nil {
		return "", plainly(err)
	}
	if who.Login == "" {
		return "", errors.New("GitHub does not say whose sign-in this is")
	}
	return who.Login, nil
}

// Owners lists for whom a new repository can be made: the person first. Not each
// sign-in may see the organisations. Then those count that have a repository
// which it can reach.
func (c *Client) Owners(ctx context.Context) ([]Owner, error) {
	me, err := c.me(ctx)
	if err != nil {
		return nil, err
	}
	out := []Owner{{Name: me}}
	add := func(name string) {
		if name != "" && !slices.ContainsFunc(out, func(o Owner) bool { return strings.EqualFold(o.Name, name) }) {
			out = append(out, Owner{name, true})
		}
	}
	var orgs []struct{ Login string }
	if err := c.rest(ctx, http.MethodGet, "/user/orgs?per_page=100", nil, &orgs); errors.Is(plainly(err), ErrUnreachable) {
		return nil, ErrUnreachable
	}
	for _, o := range orgs {
		add(o.Login)
	}
	if len(orgs) == 0 {
		var repos []struct {
			Owner struct{ Login, Type string }
		}
		c.rest(ctx, http.MethodGet, "/user/repos?sort=pushed&per_page=100", nil, &repos) // else only the person
		for _, r := range repos {
			if r.Owner.Type == "Organization" {
				add(r.Owner.Login)
			}
		}
	}
	return out, nil
}

var goodName = regexp.MustCompile(`^[\w.-]{1,100}$`)

// GoodName reports whether GitHub takes a name as it is. It changes others, and
// then the repository is not the one that a person read.
func GoodName(owner, name string) bool {
	return goodName.MatchString(owner) && goodName.MatchString(name) && strings.Trim(owner, ".") != "" && strings.Trim(name, ".") != "" && !strings.HasSuffix(strings.ToLower(name), ".git")
}

type repository struct {
	FullName    string `json:"full_name"`
	Description string
	Private     *bool
	Archived    bool
	Fork        bool
	PushedAt    time.Time `json:"pushed_at"`
	Size        int64
	Permissions struct{ Push bool }
}

// repo reads an answer. What does not surely say private counts as open to all.
func (r repository) repo() Repo {
	out := Repo{Name: r.FullName, About: r.Description, Private: r.Private != nil && *r.Private, Old: r.Archived, Fork: r.Fork, Size: r.Size, Push: r.Permissions.Push}
	if !r.PushedAt.IsZero() {
		out.Pushed = r.PushedAt.UnixMilli()
	}
	return out
}

// Find looks for one repository. One that this sign-in may not see is not found.
func (c *Client) Find(ctx context.Context, name string) (r Repo, found bool, err error) {
	var got repository
	err = plainly(c.rest(ctx, http.MethodGet, "/repos/"+name, nil, &got))
	if x := (*Refused)(nil); errors.As(err, &x) && x.Code == http.StatusNotFound {
		return r, false, nil
	} else if err != nil {
		return r, false, err
	}
	// GitHub also answers for the old name of one that moved.
	return got.repo(), strings.EqualFold(got.FullName, name), nil
}

// Create makes an empty repository. It always says who can see it, because
// GitHub makes one public if nobody does.
func (c *Client) Create(ctx context.Context, owner, name string, private bool) (Repo, error) {
	if !GoodName(owner, name) {
		return Repo{}, errors.New("a name on GitHub has 1 to 100 letters, digits, dots, - or _")
	}
	me, err := c.me(ctx)
	if err != nil {
		return Repo{}, err
	}
	path := "/orgs/" + owner + "/repos"
	if strings.EqualFold(owner, me) {
		path = "/user/repos"
	}
	var got repository
	err = plainly(c.rest(ctx, http.MethodPost, path, map[string]any{"name": name, "private": private, "auto_init": false}, &got))
	if x := (*Refused)(nil); errors.As(err, &x) {
		switch {
		case x.Code == http.StatusUnprocessableEntity && strings.Contains(x.Text, "already exists"):
			return Repo{}, ErrExists
		case x.Code == http.StatusForbidden || x.Code == http.StatusNotFound:
			return Repo{}, ErrNotAllowed
		}
	}
	if err != nil {
		return Repo{}, err
	}
	r := got.repo()
	if !strings.EqualFold(r.Name, owner+"/"+name) {
		return r, errors.New("GitHub made " + r.Name + ", which is not what was asked, so nothing is sent")
	}
	if private && !r.Private {
		return r, errors.New("GitHub does not say that " + r.Name + " is private, so nothing is sent")
	}
	return r, nil
}

// Again forgets that there was no sign-in, so that the next question looks for
// one.
func (c *Client) Again() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tried = time.Time{}
}
