package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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
		if err := c.get(ctx, fmt.Sprintf("/user/repos?sort=pushed&per_page=%d&page=%d", perPage, page), &got); err != nil {
			return nil, err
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

func (c *Client) get(ctx context.Context, path string, out any) error {
	token, err := c.signIn(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := strings.TrimSuffix(c.URL, "/graphql")
	if url == "" {
		url = "https://api.github.com"
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url+path, nil)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "workmate")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		c.refused(token)
		return ErrNoSignIn
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New("GitHub: " + resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
