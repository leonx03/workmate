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
}

const (
	perPage  = 100
	maxPages = 10
)

// Repos lists the repositories to choose from, the last used ones first.
func (c *Client) Repos(ctx context.Context) ([]Repo, error) {
	out := []Repo{}
	for page := 1; page <= maxPages; page++ {
		var got []struct {
			FullName    string `json:"full_name"`
			Description string
			Private     bool
			Archived    bool
		}
		if err := c.rest(ctx, http.MethodGet, fmt.Sprintf("/user/repos?sort=pushed&per_page=%d&page=%d", perPage, page), nil, &got); err != nil {
			return nil, plainly(err)
		}
		for _, r := range got {
			out = append(out, Repo{r.FullName, r.Description, r.Private, r.Archived})
		}
		if len(got) < perPage {
			break
		}
	}
	return out, nil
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
