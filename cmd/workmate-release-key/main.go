// Command workmate-release-key makes the key with which the workflow release signs, once:
//
//	go run ./cmd/workmate-release-key
//
// It sees to it that the environment release at GitHub lets only main in, makes a key in
// memory, hands that to GitHub as a secret of that environment, and prints the public half
// for internal/release/keys.go. The private half goes nowhere else: not to a file, the
// screen, an argument or a log. GitHub never shows it again either, so nobody has a copy.
//
// It needs gh, signed in as the owner. With -replace it makes a new key in the place of one
// that is there. Apps that know only the old one then refuse each new release.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/leonx03/workmate/internal/release"
)

// The names that .github/workflows/release.yml has too.
const (
	environment = "release"
	secret      = "RELEASE_SIGNING_KEY"
	branch      = "main"
)

func main() {
	replace := flag.Bool("replace", false, "make a new key in the place of the one that is there; apps that know only that one refuse what the new one signs")
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	m := maker{environment: environment, branch: branch, out: os.Stdout, gh: release.GitHubReads, keys: release.Trusted}
	if err := m.run(ctx, *replace); err != nil {
		fmt.Fprintln(os.Stderr, "No public key for keys.go:", err)
		os.Exit(1)
	}
}

// maker is that program, with all that it needs of the outside.
type maker struct {
	environment, branch string
	out                 io.Writer
	gh                  func(ctx context.Context, in io.Reader, out io.Writer, args ...string) error
	keys                func() (release.Keys, error)
}

func (m *maker) run(ctx context.Context, replace bool) error {
	// All that can stop it comes before there is a key.
	known, err := m.keys()
	if err != nil && !errors.Is(err, release.ErrNoKey) {
		return err
	}
	if known[release.Workflow] != nil && !replace {
		return fmt.Errorf("there is a key %q in internal/release/keys.go already; -replace makes a new one", release.Workflow)
	}
	if err := m.close(ctx); err != nil {
		return err
	}
	there, err := m.has(ctx)
	if err != nil {
		return err
	}
	if there && !replace {
		return fmt.Errorf("the environment %s has the secret %s already; -replace makes a new one", m.environment, secret)
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return errors.New("the key could not be written down")
	}
	text := base64.StdEncoding.EncodeToString(der) // on one line, so that GitHub hides it as a whole
	err = m.gh(ctx, strings.NewReader(text), io.Discard, "secret", "set", secret, "--env", m.environment, "--repo", "github.com/"+release.Repo)
	if err != nil {
		if strings.Contains(err.Error(), text) { // gh does not do so, and this has to be sure
			err = errors.New("gh failed")
		}
		return fmt.Errorf("GitHub did not take the key, and it is gone now: %w", err)
	}
	if there, err := m.has(ctx); err != nil || !there {
		return errors.Join(fmt.Errorf("it is not sure that GitHub has the key, and it is gone here; start again, with -replace if it says that there is one"), err)
	}
	fmt.Fprintf(m.out, "GitHub has the key, in the environment %s, which lets only the branch %s in.\nThis is its public half. Put it in internal/release/keys.go:\n\nvar keys = \"%s:%s\"\n",
		m.environment, m.branch, release.Workflow, base64.StdEncoding.EncodeToString(public))
	return nil
}

func (m *maker) path(rest string) string {
	return "repos/" + release.Repo + "/environments/" + m.environment + rest
}

// api asks GitHub something, or has it change something, and reads the answer into to. It is
// not there if GitHub says so, and that is no error.
func (m *maker) api(ctx context.Context, method, path string, give, to any) (there bool, err error) {
	args := []string{"api", "--hostname", "github.com", "--method", method, path}
	var in io.Reader
	if give != nil {
		b, err := json.Marshal(give)
		if err != nil {
			return false, err
		}
		in, args = bytes.NewReader(b), append(args, "--input", "-")
	}
	var out bytes.Buffer
	if err := m.gh(ctx, in, &out, args...); err != nil {
		if method == "GET" && strings.Contains(err.Error(), "HTTP 404") {
			return false, nil
		}
		return false, err
	}
	if to == nil {
		return true, nil
	}
	return true, json.Unmarshal(out.Bytes(), to)
}

func (m *maker) has(ctx context.Context) (bool, error) {
	return m.api(ctx, "GET", m.path("/secrets/"+secret), nil, nil)
}

// gate is who an environment lets in.
type gate struct {
	Rules    []json.RawMessage `json:"protection_rules"`
	Branches *struct {
		Protected bool `json:"protected_branches"`
		Custom    bool `json:"custom_branch_policies"`
	} `json:"deployment_branch_policy"`
}

type names struct {
	Total int `json:"total_count"`
	List  []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"branch_policies"`
}

// close sees to it that the environment is there and lets only that branch in. What somebody
// set otherwise it does not change: then it stops.
func (m *maker) close(ctx context.Context) error {
	var g gate
	there, err := m.api(ctx, "GET", m.path(""), nil, &g)
	if err != nil {
		return err
	}
	// Without any rule it is open to all. A run that names it makes one like that.
	if !there || g.Branches == nil && len(g.Rules) == 0 {
		rule := map[string]any{"deployment_branch_policy": map[string]bool{"protected_branches": false, "custom_branch_policies": true}}
		if _, err := m.api(ctx, "PUT", m.path(""), rule, nil); err != nil {
			return err
		}
	}
	const policies = "/deployment-branch-policies"
	var n names
	if there, err := m.api(ctx, "GET", m.path(policies), nil, &n); err != nil {
		return err
	} else if !there || n.Total == 0 {
		if _, err := m.api(ctx, "POST", m.path(policies), map[string]string{"name": m.branch, "type": "branch"}, nil); err != nil {
			return err
		}
	}

	g, n = gate{}, names{}
	if there, err = m.api(ctx, "GET", m.path(""), nil, &g); err != nil {
		return err
	}
	if !there || g.Branches == nil || g.Branches.Protected || !g.Branches.Custom {
		return m.open()
	}
	if there, err = m.api(ctx, "GET", m.path(policies), nil, &n); err != nil {
		return err
	}
	if !there || n.Total != 1 || len(n.List) != 1 || n.List[0].Name != m.branch || n.List[0].Type != "branch" {
		return m.open()
	}
	return nil
}

func (m *maker) open() error {
	return fmt.Errorf("the environment %s lets in something else than only the branch %s; set that right at GitHub under Settings, Environments", m.environment, m.branch)
}
