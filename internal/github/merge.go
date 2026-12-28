package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Pull is what a person has to know of a pull request before it is merged.
type Pull struct {
	Title  string `json:"title"`
	State  string `json:"state"` // open or closed
	Merged bool   `json:"merged"`
	Draft  bool   `json:"draft"`
	Head   End    `json:"head"`
	Base   End    `json:"base"` // also after the merge: where it went into
}

// End is one side of a pull request.
type End struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

// Pull looks at one pull request. Of the side that it goes into, the commit is
// left out, because that moves by itself.
func (c *Client) Pull(ctx context.Context, repo string, number int) (p Pull, err error) {
	err = c.rest(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), nil, &p)
	p.Base.SHA = ""
	return p, err
}

// Merge merges a pull request, if its last commit still is the given one.
// GitHub holds it to the rules of the repository.
func (c *Client) Merge(ctx context.Context, repo string, number int, sha, method string) error {
	var done struct{ Merged bool }
	err := c.rest(ctx, http.MethodPut, fmt.Sprintf("/repos/%s/pulls/%d/merge", repo, number), map[string]string{"sha": sha, "merge_method": method}, &done)
	if err == nil && !done.Merged {
		err = errors.New("GitHub did not merge it")
	}
	return err
}

func (c *Client) rest(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := c.URL
	if url == "" {
		url = "https://api.github.com"
	}
	r, err := http.NewRequestWithContext(ctx, method, url+path, body)
	if err != nil {
		return err
	}
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "workmate")
	resp, err := c.do(http.DefaultClient, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		var why struct {
			Message string
			Errors  []struct{ Message string }
		}
		json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&why)
		for _, e := range why.Errors {
			why.Message = strings.TrimSpace(why.Message + " " + e.Message)
		}
		return &Refused{resp.StatusCode, resp.Status, why.Message, whyRefused(resp.StatusCode, why.Message, resp.Header, time.Now())}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
