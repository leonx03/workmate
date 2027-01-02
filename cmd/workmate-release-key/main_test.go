package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/release"
)

// github is a made-up GitHub with at most one environment, and the gh that asks it.
type github struct {
	there    bool
	rules    int               // such as somebody who has to approve
	branches *map[string]bool  // the policy, or none
	lets     map[string]string // the names that it lets in, and what each is
	secret   string

	deaf  bool // it takes a change and does not make it
	fails string
	calls []string // what was asked, without what was handed over
}

const at = "repos/leonx03/workmate/environments/release"

func (g *github) gh(_ context.Context, in io.Reader, out io.Writer, args ...string) error {
	call := strings.TrimPrefix(strings.Join(args, " "), "api --hostname github.com --method ")
	g.calls = append(g.calls, call)
	var given []byte
	if in != nil {
		given, _ = io.ReadAll(in)
	}
	if g.fails != "" && strings.HasPrefix(call, g.fails) {
		return fmt.Errorf("gh: Bad Gateway (HTTP 502) %s", given) // the worst that it can say
	}
	say := func(v any) error { return json.NewEncoder(out).Encode(v) }
	lost := errors.New("gh: Not Found (HTTP 404)")
	switch call {
	case "GET " + at:
		if !g.there {
			return lost
		}
		return say(map[string]any{"protection_rules": make([]struct{}, g.rules), "deployment_branch_policy": g.branches})
	case "PUT " + at + " --input -":
		var v struct {
			Policy map[string]bool `json:"deployment_branch_policy"`
		}
		if err := json.Unmarshal(given, &v); err != nil {
			return err
		}
		if g.there = true; !g.deaf {
			g.branches, g.rules = &v.Policy, 1
		}
		return say(map[string]any{})
	case "GET " + at + "/deployment-branch-policies":
		if !g.there {
			return lost
		}
		list := []map[string]string{}
		for name, kind := range g.lets {
			list = append(list, map[string]string{"name": name, "type": kind})
		}
		return say(map[string]any{"total_count": len(list), "branch_policies": list})
	case "POST " + at + "/deployment-branch-policies --input -":
		var v struct{ Name, Type string }
		if err := json.Unmarshal(given, &v); err != nil {
			return err
		}
		g.lets = map[string]string{v.Name: v.Type}
		return say(map[string]any{})
	case "GET " + at + "/secrets/RELEASE_SIGNING_KEY":
		if g.secret == "" {
			return lost
		}
		return say(map[string]any{"name": "RELEASE_SIGNING_KEY"})
	case "secret set RELEASE_SIGNING_KEY --env release --repo github.com/leonx03/workmate":
		g.secret = string(given)
		return nil
	}
	return fmt.Errorf("nobody knows %q", call)
}

func policy(custom bool) *map[string]bool {
	return &map[string]bool{"protected_branches": !custom, "custom_branch_policies": custom}
}

func TestTheKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	known := release.Keys{release.Workflow: pub}
	main := map[string]string{"main": "branch"}
	for what, x := range map[string]struct {
		hub     github
		keys    release.Keys
		replace bool
		no      string // why there is no key, or nothing if there is one
	}{
		"nothing is there":                {hub: github{}},
		"closed as it should be":          {hub: github{there: true, rules: 1, branches: policy(true), lets: main}},
		"made by a run, and open to all":  {hub: github{there: true}},
		"closed to all":                   {hub: github{there: true, rules: 1, branches: policy(true)}},
		"another key in keys.go":          {hub: github{}, keys: release.Keys{"main": pub}},
		"another branch":                  {hub: github{there: true, rules: 1, branches: policy(true), lets: map[string]string{"dev": "branch"}}, no: "lets in something else"},
		"one branch more":                 {hub: github{there: true, rules: 1, branches: policy(true), lets: map[string]string{"main": "branch", "dev": "branch"}}, no: "lets in something else"},
		"a tag with that name":            {hub: github{there: true, rules: 1, branches: policy(true), lets: map[string]string{"main": "tag"}}, no: "lets in something else"},
		"each protected branch":           {hub: github{there: true, rules: 1, branches: policy(false), lets: main}, no: "lets in something else"},
		"another rule, and open to all":   {hub: github{there: true, rules: 1, lets: main}, no: "lets in something else"},
		"GitHub does not do what it says": {hub: github{deaf: true}, no: "lets in something else"},
		"a key at GitHub":                 {hub: github{there: true, rules: 1, branches: policy(true), lets: main, secret: "old"}, no: "has the secret RELEASE_SIGNING_KEY already"},
		"a key in keys.go":                {hub: github{}, keys: known, no: "in internal/release/keys.go already"},
		"replaced":                        {hub: github{there: true, rules: 1, branches: policy(true), lets: main, secret: "old"}, keys: known, replace: true},
		"replaced, and open":              {hub: github{there: true, rules: 1, branches: policy(false), secret: "old"}, keys: known, replace: true, no: "lets in something else"},
		"no answer about the environment": {hub: github{fails: "GET " + at}, no: "502"},
		"it cannot be made":               {hub: github{fails: "PUT"}, no: "502"},
		"it cannot be closed":             {hub: github{fails: "POST"}, no: "502"},
		"no answer about the branches":    {hub: github{there: true, rules: 1, branches: policy(true), lets: main, fails: "GET " + at + "/deployment"}, no: "502"},
		"no answer about the key":         {hub: github{fails: "GET " + at + "/secrets"}, no: "502"},
		"GitHub does not take the key":    {hub: github{fails: "secret set"}, no: "GitHub did not take the key"},
	} {
		t.Run(what, func(t *testing.T) {
			g, before := x.hub, x.hub.secret
			var out bytes.Buffer
			keys := func() (release.Keys, error) {
				if x.keys == nil {
					return nil, release.ErrNoKey
				}
				return x.keys, nil
			}
			m := maker{environment: environment, branch: branch, out: &out, gh: g.gh, keys: keys}
			err := m.run(t.Context(), x.replace)
			if x.no != "" {
				if err == nil || !strings.Contains(err.Error(), x.no) || out.Len() > 0 || g.secret != before {
					t.Errorf("%v, and it says %q", err, &out)
				}
				if sets := slices.ContainsFunc(g.calls, func(s string) bool { return strings.HasPrefix(s, "secret ") }); sets != (x.hub.fails == "secret set") {
					t.Error("there was a key before all was looked at")
				}
				if err != nil && strings.Contains(err.Error(), "MC4CAQ") {
					t.Error("the error shows the key")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if g.branches == nil || !(*g.branches)["custom_branch_policies"] || (*g.branches)["protected_branches"] || len(g.lets) != 1 || g.lets["main"] != "branch" {
				t.Errorf("the environment lets in %v %v", g.branches, g.lets)
			}
			// The secret is the private half of what it prints, in the form that the workflow reads.
			der, err := base64.StdEncoding.DecodeString(g.secret)
			if err != nil {
				t.Fatal(err)
			}
			key, err := x509.ParsePKCS8PrivateKey(der)
			if err != nil {
				t.Fatal(err)
			}
			private := key.(ed25519.PrivateKey)
			line := `var keys = "github:` + base64.StdEncoding.EncodeToString(private.Public().(ed25519.PublicKey)) + `"`
			if !strings.HasSuffix(out.String(), "\n"+line+"\n") {
				t.Errorf("it says %q", &out)
			}
			for _, secret := range []string{g.secret[22:], hex.EncodeToString(private.Seed()), base64.StdEncoding.EncodeToString(private.Seed())} {
				if strings.Contains(out.String()+strings.Join(g.calls, "\n"), secret) {
					t.Error("the key shows")
				}
			}
		})
	}
}

// The workflow has to ask for what this makes.
func TestTheNamesOfTheWorkflow(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "\r", "")
	for _, want := range []string{"\n    environment: " + environment + "\n", "${{ secrets." + secret + " }}", "github.ref == 'refs/heads/" + branch + "'", "workmate release 1 " + release.Workflow + " %s"} {
		if !strings.Contains(text, want) {
			t.Errorf("the workflow has no %q", want)
		}
	}
}
