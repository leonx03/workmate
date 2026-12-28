package github

import (
	"context"
	"fmt"
	"net/http"
)

// Repo is a repository that this sign-in can reach.
type Repo struct {
	Name    string `json:"name"` // owner/name
	About   string `json:"about,omitempty"`
	Private bool   `json:"private,omitempty"`
	Old     bool   `json:"old,omitempty"` // archived on GitHub
	Fork    bool   `json:"fork,omitempty"`
	Pushed  int64  `json:"pushed,omitempty"` // the last push, in Unix milliseconds
	Size    int64  `json:"size,omitempty"`   // in kilobytes, as GitHub counts
	Push    bool   `json:"push,omitempty"`   // this sign-in may push to it
}

const (
	perPage  = 100
	maxPages = 10
)

// Repos lists the repositories to choose from, the last used ones first. It
// stops at a thousand, and more says that there are others.
func (c *Client) Repos(ctx context.Context) (list []Repo, more bool, err error) {
	ask := func(per, page int) (got []repository, err error) {
		err = c.rest(ctx, http.MethodGet, fmt.Sprintf("/user/repos?sort=pushed&per_page=%d&page=%d", per, page), nil, &got)
		return got, plainly(err)
	}
	list = []Repo{}
	for page := 1; page <= maxPages; page++ {
		got, err := ask(perPage, page)
		if err != nil {
			return nil, false, err
		}
		for _, r := range got {
			list = append(list, r.repo())
		}
		if len(got) < perPage {
			return list, false, nil
		}
	}
	next, err := ask(1, perPage*maxPages+1)
	if err != nil {
		return nil, false, err
	}
	return list, len(next) > 0, nil
}

// SignIn returns the sign-in, or nothing.
func (c *Client) SignIn(ctx context.Context) string {
	token, _ := c.signIn(ctx)
	return token
}

// Access returns where to get a repository, and the sign-in for it. Without a
// sign-in a public repository still works.
func (c *Client) Access(ctx context.Context, repo string) (url, token string) {
	web := c.Web
	if web == "" {
		web = "https://github.com"
	}
	return web + "/" + repo + ".git", c.SignIn(ctx)
}
