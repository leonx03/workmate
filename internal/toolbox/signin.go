package toolbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

type httpClient = *http.Client

const (
	tryTakes     = 5 * time.Minute
	renewTakes   = 8 * time.Second
	signOutTakes = 10 * time.Second
	early        = time.Minute // so long before its end a token is renewed
)

var (
	ErrOwnApp  = errors.New("This service wants an app of your own. Workmate cannot do that yet")
	ErrNoWay   = errors.New("Workmate does not understand how to sign in to this service")
	ErrBack    = errors.New("this is no return address of Workmate")
	ErrTry     = errors.New("this sign-in is over, or it is not the one that began here. Begin again")
	ErrNotYou  = errors.New("the service did not sign you in. Begin again")
	ErrName    = errors.New("give the tool a name of at most 60 characters")
	ErrTooMany = errors.New("there are 50 tools already")
)

// try is one sign-in that goes on. The secret of it never leaves the server, and without that
// the code from the browser is worth nothing.
type try struct {
	tool, computer string
	in             signIn
	secret         Secret
	says           bool // the sign-in server says who it is at the end
	until          time.Time
}

// Add takes a service by its address, for the computer where the person sits. It is not there if
// nothing answers. Without a sign-in it still does nothing until the person looked at the list.
func (b *Box) Add(ctx context.Context, by By, at, name string) (View, error) {
	u, err := address(at)
	if err != nil {
		return View{}, err
	}
	name = strings.Join(strings.Fields(clean(name)), " ")
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return View{}, ErrName
	}
	if err := b.Broken(); err != nil {
		return View{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectTakes)
	defer cancel()
	t := &Tool{ID: newID(), Name: name, Address: u.String(), Held: Held, SignedOut: true, Computers: []string{by.ID}, Added: b.opt.Now().UnixMilli()}
	l, err := connect(ctx, b.client, t.Address, nil)
	switch {
	case err == nil: // it wants no sign-in
		defer l.close()
		actions, err := l.actions(ctx, nil)
		if err != nil {
			return View{}, err
		}
		t.Open, t.SignedOut, t.Round = true, false, 1
		t.merge(actions)
	case !errors.Is(err, ErrSignIn):
		return View{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.rules.Tools) >= 50 {
		return View{}, ErrTooMany
	}
	t.Short = b.short(name)
	if err := b.put(t.ID, t, t.Short); err != nil {
		return View{}, err
	}
	b.desks[t.ID] = newDesk()
	b.tell(by, t, "added")
	return b.view(t), nil
}

var backTo = regexp.MustCompile(`^http://127\.0\.0\.1:([1-9][0-9]{3,4})/tools/back$`)

// Begin finds out how a service wants somebody to sign in, and gives the page to open. The
// computer that asks listens at back, and only that one can finish it.
func (b *Box) Begin(ctx context.Context, id string, by By, back string) (page string, err error) {
	m := backTo.FindStringSubmatch(back)
	if m == nil {
		return "", ErrBack
	}
	port, _ := strconv.Atoi(m[1])
	if port > 65535 {
		return "", ErrBack
	}
	t, err := b.find(id)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*connectTakes)
	defer cancel()
	in, about, scopes, err := b.wants(ctx, t.Address)
	if err != nil {
		return "", err
	}
	in.tool, in.back = t.ID, back
	b.mu.Lock()
	old, err := b.unlock(t)
	if b.desks[id] == nil {
		b.mu.Unlock()
		return "", ErrNoTool
	}
	known := err == nil && old.issuer == in.issuer && old.back == back && old.client != ""
	works, anew := !t.SignedOut, b.desks[id].anew
	b.mu.Unlock()
	// As long as the old sign-in works Workmate registers once more: some services end all access of one
	// client at once, and the old one is signed out later.
	use := known && !works && !anew
	if !use {
		err := b.register(ctx, &in, about)
		if use = known && works && errors.Is(err, ErrOwnApp); err != nil && !use {
			return "", err
		}
	}
	if use {
		in.client, in.key, in.how = old.client, old.key, old.how
	}
	state, proof := random(), random()
	sum := sha256.Sum256([]byte(proof))
	to, err := url.Parse(about.AuthorizationEndpoint)
	if err != nil || to.Scheme != "https" || to.Host == "" || to.User != nil {
		return "", ErrNoWay
	}
	q := to.Query()
	for k, v := range map[string]string{"response_type": "code", "client_id": in.client, "redirect_uri": back, "state": state, "code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256", "resource": in.resource, "scope": strings.Join(scopes, " ")} {
		if v != "" {
			q.Set(k, v)
		}
	}
	to.RawQuery, to.Fragment = q.Encode(), ""
	b.mu.Lock()
	defer b.mu.Unlock()
	d := b.desks[id]
	if d == nil {
		return "", ErrNoTool
	}
	for k, x := range b.tries { // one at a time for each tool
		if x.tool == id || b.opt.Now().After(x.until) {
			delete(b.tries, k)
		}
	}
	d.anew = true // until it went well: the service can have forgotten who Workmate is
	b.tries[state] = &try{t.ID, by.ID, in, secret(proof), about.AuthorizationResponseIssParameterSupported, b.opt.Now().Add(tryTakes)}
	return to.String(), nil
}

func random() string {
	r := make([]byte, 32)
	rand.Read(r)
	return base64.RawURLEncoding.EncodeToString(r)
}

// wants asks a service where a person signs in for it.
func (b *Box) wants(ctx context.Context, at string) (in signIn, about *oauthex.AuthServerMeta, scopes []string, err error) {
	t := &trip{}
	ctx = context.WithValue(ctx, tripKey{}, t)
	hello := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"Workmate","version":"1"}}}`
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, at, strings.NewReader(hello))
	if err != nil {
		return in, nil, nil, ErrAddress
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := b.client.Do(r)
	if err != nil {
		return in, nil, nil, t.why(ctx, err, ErrAway)
	}
	resp.Body.Close()
	in.address, in.resource, in.issuer = at, at, strings.TrimSuffix(site(r.URL), ":443")
	places := []string{}
	if all, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate")); err == nil {
		for _, c := range all {
			if c.Scheme == "bearer" {
				if p := c.Params["resource_metadata"]; p != "" {
					places = append(places, p)
				}
				scopes = strings.Fields(c.Params["scope"])
			}
		}
	}
	root := in.issuer
	for _, p := range [][2]string{{"", at}, {root + "/.well-known/oauth-protected-resource" + r.URL.Path, at}, {root + "/.well-known/oauth-protected-resource", root}} {
		if p[0] == "" {
			if len(places) == 0 {
				continue
			}
			p[0] = places[0]
		}
		its, err := oauthex.GetProtectedResourceMetadata(ctx, p[0], p[1], b.client)
		if err != nil || its == nil || len(its.AuthorizationServers) == 0 {
			continue
		}
		in.issuer, in.resource = its.AuthorizationServers[0], its.Resource
		if len(scopes) == 0 {
			scopes = its.ScopesSupported
		}
		break
	}
	about, err = auth.GetAuthServerMetadata(ctx, in.issuer, b.client)
	if err != nil {
		return in, nil, nil, t.why(ctx, err, ErrNoWay)
	}
	if about == nil { // as services did before there was a page that says it
		about = &oauthex.AuthServerMeta{Issuer: in.issuer, AuthorizationEndpoint: in.issuer + "/authorize", TokenEndpoint: in.issuer + "/token", RegistrationEndpoint: in.issuer + "/register", CodeChallengeMethodsSupported: []string{"S256"}}
	}
	if !slices.Contains(about.CodeChallengeMethodsSupported, "S256") || about.TokenEndpoint == "" {
		return in, nil, nil, ErrNoWay
	}
	if slices.Contains(about.ScopesSupported, "offline_access") && !slices.Contains(scopes, "offline_access") {
		scopes = append(slices.Clone(scopes), "offline_access") // else it cannot be renewed
	}
	in.token, in.revoke = about.TokenEndpoint, about.RevocationEndpoint
	return in, about, scopes, nil
}

// register tells a sign-in server that Workmate is there. It hears that name, and nothing of the
// computer or the person.
func (b *Box) register(ctx context.Context, in *signIn, about *oauthex.AuthServerMeta) error {
	if about.RegistrationEndpoint == "" {
		return ErrOwnApp
	}
	how := ""
	for _, x := range []string{"none", "client_secret_post", "client_secret_basic"} {
		if how == "" && slices.Contains(about.TokenEndpointAuthMethodsSupported, x) {
			how = x
		}
	}
	t := &trip{}
	ctx = context.WithValue(ctx, tripKey{}, t)
	its, err := oauthex.RegisterClient(ctx, about.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
		ClientName: "Workmate", RedirectURIs: []string{in.back}, ApplicationType: "native", TokenEndpointAuthMethod: how,
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
	}, b.client)
	if err != nil {
		return t.why(ctx, err, ErrOwnApp)
	}
	in.client, in.key, in.how = its.ClientID, secret(its.ClientSecret), its.TokenEndpointAuthMethod
	if in.how == "" {
		in.how = how
	}
	if in.how == "" && in.key.Set() {
		in.how = "client_secret_basic" // what it is if nobody says it
	}
	return nil
}

// Answer is what the browser brought back.
type Answer struct {
	State string `json:"state"`
	Code  Code   `json:"code"`
	Iss   string `json:"iss,omitempty"`
}

// Code is a code on its way to the server: readable in JSON, and [hidden] in all else.
type Code struct{ Secret }

func (c *Code) UnmarshalJSON(b []byte) error {
	var v string
	if json.Unmarshal(b, &v) != nil {
		return ErrTry
	}
	c.Secret = secret(v)
	return nil
}

// Finish takes that answer, once, and fetches the sign-in. After that the tool waits for a
// person: the first time to look at the actions, and later to say whether it is the same account.
func (b *Box) Finish(ctx context.Context, by By, a Answer) (View, error) {
	b.mu.Lock()
	x := b.tries[a.State]
	if x == nil || a.State == "" || x.computer != by.ID {
		b.mu.Unlock()
		return View{}, ErrTry
	}
	delete(b.tries, a.State)
	d := b.desks[x.tool]
	b.mu.Unlock()
	switch {
	case d == nil:
		return View{}, ErrNoTool
	case b.opt.Now().After(x.until):
		return View{}, ErrTry
	case a.Iss != "" && a.Iss != x.in.issuer, x.says && a.Iss == "": // it is of another sign-in server
		return View{}, ErrTry
	case !a.Code.Set():
		return View{}, ErrNotYou
	}
	ctx, cancel := context.WithTimeout(ctx, connectTakes)
	defer cancel()
	in, err := b.fetch(ctx, x.in, url.Values{"grant_type": {"authorization_code"}, "code": {a.Code.show()}, "redirect_uri": {x.in.back}, "code_verifier": {x.secret.show()}})
	if errors.Is(err, ErrSignIn) {
		err = ErrNotYou
	}
	if err != nil {
		return View{}, err
	}
	// With this sign-in, that nobody has yet, the list is read. Only then it takes the place of
	// the one before.
	l, err := connect(ctx, b.client, x.in.address, func(context.Context) (Secret, error) { return in.access, nil })
	if err != nil {
		return View{}, err
	}
	defer l.close()
	actions, err := l.actions(ctx, in.values())
	if err != nil {
		return View{}, err
	}
	if err := d.hold(ctx); err != nil { // no renewal of the old one in between
		return View{}, err
	}
	defer d.let()
	if !b.work() { // from here on it goes to its end, also if the window closes
		return View{}, ErrAway
	}
	defer b.works.Done()
	old, err := b.replace(x.tool, d, in, actions, by)
	if err == nil && old.left {
		err = b.signOutOld(ctx, x.tool, old, in)
	}
	if err != nil {
		return View{}, err
	}
	return b.View(x.tool)
}

// before is the sign-in that a new one took the place of. It is only in memory.
type before struct {
	in     signIn
	left   bool // the service can still take it
	marked bool // the tool had the mark of an earlier one already
	doubt  bool // see Tool
}

// replace puts a new sign-in, that was proven, in the place of the one before. What is locked decides which
// of the two it is: a stop before that leaves the old one at work, and after it the next start goes on with
// the new one. In between no call goes with a sign-in that the rules are not of.
func (b *Box) replace(id string, d *desk, in signIn, actions []Action, by By) (old before, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if t == nil || d.over {
		return old, ErrNoTool
	}
	// One that the service refused is over there already. One that cannot be opened here may not be.
	old.left, old.marked, old.doubt = !t.Open && !t.SignedOut, t.Old, t.Doubt && d.unsaved == nil
	if old.in, err = b.unlock(t); d.unsaved != nil {
		old.in = *d.unsaved
	}
	was := t
	if old.left && !t.Old {
		t = t.clone()
		t.Old = true
		if err := b.put(id, t); err != nil {
			return old, err
		}
	}
	if err := b.after("marked"); err != nil {
		return old, err
	}
	in.signed = t.Signed + 1
	if err := b.lock(in); err != nil {
		if t != was { // nothing changed, so there is nothing to warn of
			b.put(id, was)
		}
		return old, err
	}
	if err := b.after("locked"); err != nil {
		return old, err
	}
	t = t.clone()
	t.takes(in)
	t.merge(actions)
	if err := b.put(id, t); err != nil {
		return old, err
	}
	d.anew, d.stale, d.unsaved, d.fails, d.rounds, d.away = false, false, nil, 0, 0, time.Time{}
	d.cutAll()
	d.drop()
	b.tell(by, t, "signed in")
	return old, b.after("taken")
}

func (b *Box) after(step string) error {
	if b.step == nil {
		return nil
	}
	return b.step(step)
}

// takes is what the rules of a tool are with a new sign-in. A person first says which account it is.
func (t *Tool) takes(in signIn) {
	port := 0
	if m := backTo.FindStringSubmatch(in.back); m != nil {
		port, _ = strconv.Atoi(m[1])
	}
	t.Issuer, t.Port, t.Open, t.SignedOut, t.Ended, t.Doubt, t.Signed = in.issuer, port, false, false, false, false, in.signed
	t.Round++
	t.Again = t.Looked
}

// takesOver goes on with a new sign-in that was locked just before the server stopped.
func (b *Box) takesOver(t *Tool) {
	in, err := b.locks(t)
	if err != nil || in.signed != t.Signed+1 {
		return
	}
	t = t.clone()
	if t.takes(in); b.put(t.ID, t) != nil {
		log.Printf("tools: a new sign-in cannot be taken over yet")
	}
}

// signOutOld signs the sign-in of before out at the service, now that the new one works. Until the service
// says that it is out, the tool keeps the mark that replace gave it. Only the end of this can be a stop: what
// does not go well at the service is what the mark is for.
func (b *Box) signOutOld(ctx context.Context, id string, old before, in signIn) error {
	if old.in.revoke == "" {
		return nil
	}
	out, cancel := context.WithTimeout(context.WithoutCancel(ctx), signOutTakes)
	defer cancel()
	gone := b.revoked(out, old.in) && !old.doubt
	if err := b.after("out"); err != nil {
		return err
	}
	if gone && !old.marked {
		if err := b.change(id, -1, func(t *Tool) error { t.Old = false; return nil }); err != nil {
			log.Printf("tools: the old sign-in is out, and that cannot be written down")
		}
	}
	if err := b.after("told"); err != nil {
		return err
	}
	// A service can have ended all access of Workmate by that.
	again, stop := context.WithTimeout(b.life, connectTakes)
	defer stop()
	l, err := connect(again, b.client, in.address, func(context.Context) (Secret, error) { return in.access, nil })
	if err == nil {
		defer l.close()
		_, err = l.actions(again, in.values())
	}
	if errors.Is(err, ErrSignIn) {
		b.change(id, -1, func(t *Tool) error { t.SignedOut, t.Ended = true, true; return nil })
	}
	return nil
}

// OldEnded is what a person says who ended the old access at the service. Round is that of the sign-in that
// they saw: after another one it can be about another access.
func (b *Box) OldEnded(id string, by By, round int) (View, error) {
	return b.changedBy(id, by, -1, func(t *Tool) (string, error) {
		if t.Round != round {
			return "", ErrOld
		}
		if !t.Old {
			return "", nil
		}
		t.Old = false
		return "ended the old access at the service", nil
	})
}

// fetch asks a sign-in server for tokens. Its answer is in no error.
func (b *Box) fetch(ctx context.Context, in signIn, q url.Values) (signIn, error) {
	q.Set("resource", in.resource)
	resp, t, err := b.post(ctx, in, in.token, q)
	if err != nil {
		return in, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return in, t.why(ctx, err, ErrAway)
	}
	defer clear(body)
	var its struct {
		Access  string      `json:"access_token"`
		Type    string      `json:"token_type"`
		Renewal string      `json:"refresh_token"`
		Takes   json.Number `json:"expires_in"`
		Error   string      `json:"error"`
	}
	bad := json.Unmarshal(body, &its) != nil
	switch {
	case resp.StatusCode == http.StatusUnauthorized,
		resp.StatusCode < 500 && !bad && slices.Contains([]string{"invalid_grant", "invalid_client", "unauthorized_client", "access_denied"}, its.Error):
		return in, ErrSignIn
	case resp.StatusCode != http.StatusOK || bad || its.Access == "" || its.Type != "" && !strings.EqualFold(its.Type, "bearer"):
		return in, ErrAway
	}
	in.access, in.until = secret(its.Access), 0
	if its.Renewal != "" {
		in.renewal = secret(its.Renewal)
	}
	if n, err := its.Takes.Int64(); err == nil && n > 0 {
		in.until = b.opt.Now().Add(time.Duration(min(n, 1<<31)) * time.Second).UnixMilli()
	}
	return in, nil
}

// post sends a form to a sign-in server, with who Workmate is there.
func (b *Box) post(ctx context.Context, in signIn, to string, q url.Values) (*http.Response, *trip, error) {
	t := &trip{}
	basic := in.how == "client_secret_basic" && in.key.Set()
	if !basic {
		q.Set("client_id", in.client)
		if in.key.Set() {
			q.Set("client_secret", in.key.show())
		}
	}
	ctx = context.WithValue(ctx, tripKey{}, t)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(q.Encode()))
	if err != nil {
		return nil, t, ErrNoWay
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	if basic {
		r.SetBasicAuth(url.QueryEscape(in.client), url.QueryEscape(in.key.show()))
	}
	resp, err := b.client.Do(r)
	if err != nil {
		return nil, t, t.why(ctx, err, ErrAway)
	}
	return resp, t, nil
}

// token gives what a request to a service needs, and renews it first if it is old. That happens
// once at a time for each tool, and the new one is on disk before anybody uses it: many services
// refuse the old one from then on.
func (b *Box) token(ctx context.Context, id string) (Secret, error) {
	b.mu.Lock()
	d := b.desks[id]
	b.mu.Unlock()
	if d == nil {
		return Secret{}, ErrNoTool
	}
	if err := d.hold(ctx); err != nil {
		return Secret{}, ErrSlow
	}
	in, good, err := b.current(id, d)
	if err != nil || good {
		d.let()
		return in.access, err
	}
	// From here on it goes on by itself, also when who asked is gone or the server closes: the
	// service can have taken the old one already.
	if !b.work() {
		d.let()
		return Secret{}, ErrAway
	}
	type end struct {
		v   Secret
		err error
	}
	done := make(chan end, 1)
	go func() {
		defer b.works.Done()
		defer d.let()
		v, err := b.renew(id, d, in)
		done <- end{v, err}
	}()
	select {
	case e := <-done:
		return e.v, e.err
	case <-ctx.Done():
		return Secret{}, ErrSlow
	}
}

// current gives the sign-in as it is, and whether it can be used.
func (b *Box) current(id string, d *desk) (in signIn, good bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if t == nil {
		return in, false, ErrNoTool
	}
	if t.Open {
		return in, true, nil
	}
	if d.unsaved != nil { // it was renewed, and could not be written then
		if err := b.lock(*d.unsaved); err != nil {
			return in, false, ErrAway
		}
		d.unsaved = nil
		t = b.sure(t)
	}
	if t.SignedOut {
		return in, false, ErrSignIn
	}
	if in, err = b.unlock(t); err != nil {
		return in, false, err
	}
	good = !d.stale && (in.until == 0 || b.opt.Now().Add(early).UnixMilli() < in.until)
	return in, good, nil
}

func (b *Box) renew(id string, d *desk, in signIn) (Secret, error) {
	if !in.renewal.Set() {
		b.signedOut(id)
		return Secret{}, ErrSignIn
	}
	// Written down before the service hears of it: a stop, a lost answer or a start later never takes this
	// away in silence. Without that it does not ask.
	if err := b.change(id, -1, func(t *Tool) error { t.Doubt = true; return nil }); errors.Is(err, ErrNoTool) {
		return Secret{}, err
	} else if err != nil {
		log.Printf("tools: a sign-in is not renewed, because the rules cannot be written")
		return Secret{}, ErrAway
	}
	ctx, cancel := context.WithTimeout(context.Background(), renewTakes)
	defer cancel()
	next, err := b.fetch(ctx, in, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {in.renewal.show()}})
	if errors.Is(err, ErrSignIn) {
		b.signedOut(id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil { // without an answer it stays signed in, and the doubt stays too
		return Secret{}, err
	}
	t := b.tool(id)
	if t == nil {
		return Secret{}, ErrNoTool
	}
	d.stale = false
	if err := b.lock(next); err != nil {
		d.unsaved = &next
		return Secret{}, ErrAway
	}
	b.sure(t)
	return next.access, nil
}

// sure takes the doubt of a renewal away, now that what it gave is on disk. If that cannot be written the
// doubt stays, and then there is a warning too many.
func (b *Box) sure(t *Tool) *Tool { // with b.mu
	if !t.Doubt {
		return t
	}
	next := t.clone()
	if next.Doubt = false; b.put(t.ID, next) != nil {
		log.Printf("tools: a sign-in was renewed, and that cannot be written down")
		return t
	}
	return next
}

// signedOut notes that a service does not take the sign-in any more. That is so for all computers.
func (b *Box) signedOut(id string) {
	b.change(id, -1, func(t *Tool) error { t.SignedOut = true; return nil })
}

// SameAccount is what a person says after signing in again. With another account every choice of
// an action goes back to how a new tool begins.
func (b *Box) SameAccount(id string, by By, seen int, same bool) (View, error) {
	return b.changedBy(id, by, seen, func(t *Tool) (string, error) {
		if !t.Again {
			return "", ErrOld
		}
		if t.Again = false; same {
			return "the same account", nil
		}
		// What a computer said yes to was for the account before, also if it said that just now, while
		// nobody knew yet that this is another one.
		t.Round++
		t.Looked, t.Since = false, t.Round
		for i := range t.Actions {
			x := &t.Actions[i]
			x.Use, x.Fresh, x.Was = Off, true, nil
		}
		return "another account", nil
	})
}

// Gone says how it went at the service when a tool was taken away.
type Gone string

const (
	GoneThere Gone = "signed-out" // the service signed out too
	GoneHere  Gone = "here-only"  // it has no way for that, or it did not work
	GoneOpen  Gone = "open"       // there was no sign-in
)

// Remove takes a tool away for all computers. First no call begins any more and those that run
// are cut off, then the service hears it, and then all goes from here, also if that failed.
func (b *Box) Remove(ctx context.Context, id string, by By) (Gone, error) {
	b.mu.Lock()
	if b.broken != nil {
		b.mu.Unlock()
		return "", b.broken
	}
	t, d := b.tool(id), b.desks[id]
	if t == nil || d == nil {
		b.mu.Unlock()
		return "", ErrNoTool
	}
	d.over = true
	d.cutAll()
	b.mu.Unlock()
	out := GoneOpen
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signOutTakes)
	defer cancel()
	if err := d.hold(ctx); err == nil { // a renewal that goes on would leave a new sign-in there
		defer d.let()
	}
	b.mu.Lock()
	if now := b.tool(id); now != nil { // that renewal can have changed it
		t = now
	}
	in, err := b.unlock(t)
	doubt := t.Doubt
	if d.unsaved != nil {
		in, doubt, err = *d.unsaved, false, nil
	}
	b.mu.Unlock()
	if !t.Open {
		out = GoneHere
	}
	if err == nil && in.revoke != "" && b.revoked(ctx, in) && !t.Old && !doubt {
		out = GoneThere
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.locked.Locked[id] != nil {
		if err := b.putLocked(id, nil); err != nil {
			d.over = false
			return "", err
		}
	}
	if err := b.put(id, nil); err != nil {
		d.over = false
		return "", err
	}
	d.drop()
	delete(b.desks, id)
	for k, x := range b.tries {
		if x.tool == id {
			delete(b.tries, k)
		}
	}
	b.tell(by, t, "removed")
	return out, nil
}

func (b *Box) revoked(ctx context.Context, in signIn) bool {
	well := false
	for _, x := range []struct {
		kind  string
		value Secret
	}{{"refresh_token", in.renewal}, {"access_token", in.access}} {
		if !x.value.Set() {
			continue
		}
		resp, _, err := b.post(ctx, in, in.revoke, url.Values{"token": {x.value.show()}, "token_type_hint": {x.kind}})
		if err != nil {
			return false
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
			return false
		}
		well = true
	}
	return well
}
