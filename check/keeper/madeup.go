//go:build madeupkeeper

// Package keeper is what TestKeyChange in the folder check adds to the real keeper, so that it
// reaches a made-up service and a made-up vault on this computer. It is not a part of any
// program: go sees it as a file of internal/keeper only through the overlay that the test
// makes, and only with the tag above. Without that it does not build, and
// TestTheMadeUpPartIsInNoKeeper looks that nothing that we hand on does so.
//
// The test adds a second file with madeUpAt, the address, and madeUpRoot, the certificate.
package keeper

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"

	"github.com/leonx03/workmate/internal/keeper/talk"
)

func init() {
	cert, err := x509.ParseCertificate(madeUpRoot)
	if err != nil {
		panic("no certificate")
	}
	roots = x509.NewCertPool()
	roots.AddCert(cert)
	mayReach = netip.Addr.IsLoopback
	dial = func(d *net.Dialer, ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, madeUpAt)
	}
	kinds = map[string]Kind{"1password": {
		Site: func(talk.Secret) (string, error) { return madeUpVault, nil },
		Open: func(ctx context.Context, client *http.Client, v talk.Vault) (Vault, error) {
			m := madeUp{client, v.Token}
			return m, m.do(ctx, "open", madeUpWords{Name: v.Name, Item: v.Reads}, nil)
		},
	}}
}

const madeUpVault = "https://vault.example"

type madeUpWords struct {
	Name  string   `json:"name,omitempty"`
	Item  string   `json:"item,omitempty"`
	Items []string `json:"items,omitempty"`
	Value string   `json:"value,omitempty"`
}

type madeUp struct {
	client *http.Client
	token  talk.Secret
}

func (m madeUp) do(ctx context.Context, what string, say madeUpWords, hear *madeUpWords) error {
	b, err := json.Marshal(say)
	if err != nil {
		return err
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, madeUpVault+"/"+what, bytes.NewReader(b))
	if err != nil {
		return err
	}
	q.Header.Set("Authorization", "Bearer "+m.token.Reveal())
	resp, err := m.client.Do(q)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err = io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return ErrRefuses
	case err != nil || resp.StatusCode != http.StatusOK:
		return ErrAway
	case hear != nil:
		return json.Unmarshal(b, hear)
	}
	return nil
}

func (m madeUp) Store(ctx context.Context, name string, value talk.Secret) (string, error) {
	var got madeUpWords
	err := m.do(ctx, "store", madeUpWords{Name: name, Value: value.Reveal()}, &got)
	return got.Item, err
}

func (m madeUp) Find(ctx context.Context, name string) ([]string, error) {
	var got madeUpWords
	err := m.do(ctx, "find", madeUpWords{Name: name}, &got)
	return got.Items, err
}

func (m madeUp) Read(ctx context.Context, item string) (talk.Secret, error) {
	var got madeUpWords
	err := m.do(ctx, "read", madeUpWords{Item: item}, &got)
	return talk.NewSecret(got.Value), err
}

func (m madeUp) Archive(ctx context.Context, item string) error {
	return m.do(ctx, "archive", madeUpWords{Item: item}, nil)
}

func (m madeUp) Remove(ctx context.Context, item string) error {
	return m.do(ctx, "remove", madeUpWords{Item: item}, nil)
}
