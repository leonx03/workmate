package keeper

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/1password/onepassword-sdk-go"

	"github.com/leonx03/workmate/internal/keeper/talk"
)

// 1Password, through its own library and a service account. The library is a closed part of
// 13 MB that runs in a machine of its own inside the keeper. That part has no network: it asks
// for each request, which then goes through the client that the keeper lent. So it reaches only
// the site in the sign-in, and TestOnePasswordConnects looks at that.

var onePasswordHost = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+1password\.(com|ca|eu)$`)

// onePasswordSite reads the site in the token of a service account. The library uses that
// one, and gets no other.
func onePasswordSite(token talk.Secret) (string, error) {
	text, ok := strings.CutPrefix(token.Reveal(), "ops_")
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
	var t struct {
		Site string `json:"signInAddress"`
	}
	if !ok || err != nil || json.Unmarshal(b, &t) != nil {
		return "", errSite // and not the error itself, which could have a part of the token
	}
	host := strings.TrimSuffix(strings.TrimPrefix(t.Site, "https://"), "/")
	if !onePasswordHost.MatchString(host) {
		return "", errSite
	}
	return "https://" + host, nil
}

// items and vaults are the parts of the library that the keeper uses. A test has its own.
type onePasswordItems interface {
	Create(context.Context, onepassword.ItemCreateParams) (onepassword.Item, error)
	Get(ctx context.Context, vault, item string) (onepassword.Item, error)
	Delete(ctx context.Context, vault, item string) error
	Archive(ctx context.Context, vault, item string) error
	List(ctx context.Context, vault string, filters ...onepassword.ItemListFilter) ([]onepassword.ItemOverview, error)
}

type onePasswordVaults interface {
	List(context.Context, ...onepassword.VaultListParams) ([]onepassword.VaultOverview, error)
}

func openOnePassword(ctx context.Context, client *http.Client, v talk.Vault) (Vault, error) {
	through := &calm{next: client.Transport}
	client.Transport = through
	lend(client)
	var c *onepassword.Client
	err := through.ask(func() (err error) {
		c, err = onepassword.NewClient(ctx, onepassword.WithServiceAccountToken(v.Token.Reveal()), onepassword.WithIntegrationInfo("Workmate", "1"))
		return err
	})
	if err != nil {
		return nil, err
	}
	return newOnePassword(ctx, through, c.Items(), c.Vaults(), v)
}

type onePassword struct {
	through       *calm
	items         onePasswordItems
	writes, reads string // vaults, by their number
}

func newOnePassword(ctx context.Context, through *calm, items onePasswordItems, vaults onePasswordVaults, v talk.Vault) (*onePassword, error) {
	var list []onepassword.VaultOverview
	if err := through.ask(func() (err error) { list, err = vaults.List(ctx); return err }); err != nil {
		return nil, err
	}
	var all []named
	for _, x := range list {
		all = append(all, named{x.ID, x.Title})
	}
	p := &onePassword{through: through, items: items}
	var err error
	p.writes, p.reads, err = pick(all, v)
	return p, err
}

// field is the one with the key in an item of the category that Store makes.
const field = "credential"

func (p *onePassword) Store(ctx context.Context, name string, value talk.Secret) (string, error) {
	var made onepassword.Item
	err := p.through.ask(func() (err error) {
		made, err = p.items.Create(ctx, onepassword.ItemCreateParams{
			Category: onepassword.ItemCategoryAPICredentials, VaultID: p.writes, Title: name, Tags: []string{"Workmate"},
			Fields: []onepassword.ItemField{{ID: field, Title: field, FieldType: onepassword.ItemFieldTypeConcealed, Value: value.Reveal()}},
		})
		return err
	})
	if err != nil || made.ID == "" {
		return "", errors.Join(err, errShape)
	}
	return p.writes + "/" + made.ID, nil
}

func (p *onePassword) Find(ctx context.Context, name string) (found []string, err error) {
	var all []onepassword.ItemOverview
	if err := p.through.ask(func() (err error) { all, err = p.items.List(ctx, p.writes); return err }); err != nil {
		return nil, err
	}
	for _, x := range all {
		if x.Title == name && x.State != onepassword.ItemStateArchived {
			found = append(found, p.writes+"/"+x.ID)
		}
	}
	return found, nil
}

// in gives the parts of an item, if its vault is one of these.
func in(item string, vaults ...string) (vault, id string, err error) {
	vault, id, ok := strings.Cut(item, "/")
	for _, v := range vaults {
		if ok && v != "" && v == vault && id != "" && !strings.Contains(id, "/") {
			return vault, id, nil
		}
	}
	return "", "", fmt.Errorf("an item of another vault: %w", ErrRefuses)
}

func (p *onePassword) Read(ctx context.Context, item string) (talk.Secret, error) {
	vault, id, err := in(item, p.writes, p.reads)
	if err != nil {
		return talk.Secret{}, err
	}
	var x onepassword.Item
	if err := p.through.ask(func() (err error) { x, err = p.items.Get(ctx, vault, id); return err }); err != nil {
		return talk.Secret{}, err
	}
	// An item that a person made can be of another category, such as a password.
	for _, name := range []string{field, "password"} {
		for _, f := range x.Fields {
			if f.ID == name && f.Value != "" {
				return talk.NewSecret(f.Value), nil
			}
		}
	}
	return talk.Secret{}, errShape
}

func (p *onePassword) Archive(ctx context.Context, item string) error {
	return p.change(item, func(vault, id string) error { return p.items.Archive(ctx, vault, id) })
}

func (p *onePassword) Remove(ctx context.Context, item string) error {
	return p.change(item, func(vault, id string) error { return p.items.Delete(ctx, vault, id) })
}

func (p *onePassword) change(item string, do func(vault, id string) error) error {
	vault, id, err := in(item, p.writes)
	if err != nil {
		return err
	}
	return p.through.ask(func() error { return do(vault, id) })
}

// calm gives the library an answer to each request, also if none came. An error would break
// off the closed part halfway, and what it says of one has no kind that the keeper can go by.
// So this one remembers whether the site was away.
type calm struct {
	next http.RoundTripper

	mu   sync.Mutex
	away bool
}

func (c *calm) RoundTrip(r *http.Request) (*http.Response, error) {
	answer, err := c.next.RoundTrip(r)
	var body []byte
	if err == nil {
		body, err = io.ReadAll(answer.Body)
		answer.Body.Close()
	}
	// A redirect is not followed, so to the library that site is out of order too.
	if err != nil || answer.StatusCode/100 == 3 {
		answer = &http.Response{StatusCode: http.StatusServiceUnavailable, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Request: r}
		body = nil
	}
	if answer.StatusCode/100 == 5 || answer.StatusCode == http.StatusTooManyRequests {
		c.mu.Lock()
		c.away = true
		c.mu.Unlock()
	}
	answer.Body, answer.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return answer, nil
}

// ask does one thing with the library, and gives an error as one that the keeper knows.
func (c *calm) ask(do func() error) error {
	c.mu.Lock()
	c.away = false
	c.mu.Unlock()
	err := do()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil && c.away {
		return ErrAway
	}
	return err
}
