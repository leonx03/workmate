// Package toolbox keeps the services that a person added to Workmate, and is the only place
// that uses them. It has their rules, their sign-ins and the client, and knows no server and no
// app: internal/server gives the routes, and internal/app asks the person.
//
// A tool is one such service. An action is one thing that it can do.
package toolbox

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/leonx03/workmate/internal/outward"
)

const (
	maxAnswer    = 4 << 20 // bytes, for one answer of a service
	maxActions   = 500     // of one service
	connectTakes = 15 * time.Second
	callTakes    = 60 * time.Second
)

// What goes wrong at a service, in the words for a person or an agent. The errors of the library
// are never passed on: one of them can hold the raw answer of a sign-in server.
var (
	ErrAddress  = errors.New("Workmate only connects to an address that begins with https://, without a name, a password or a question mark in it")
	ErrInward   = errors.New("this address is not on the internet, so Workmate does not connect to it")
	ErrAway     = errors.New("the service cannot be reached now")
	ErrSlow     = errors.New("the service took too long")
	ErrTooMuch  = errors.New("the service sent more than 4 MB, so Workmate stopped reading")
	ErrElse     = errors.New("the service sends Workmate on to another site, and it does not go there")
	ErrSignIn   = errors.New("the service wants you to sign in again")
	ErrNoTools  = errors.New("there is no MCP server at this address")
	ErrMany     = errors.New("this service has more than 500 actions, and Workmate does not take that many")
	ErrRefused  = errors.New("the service refused this")
	ErrQuestion = errors.New("the service asked something in between, and Workmate cannot pass that on yet")
	errTwice    = errors.New("an action is sent once")
)

// Way is another way to connect. Only tests give one, and builds with the tag check: any other
// client reaches nothing but the internet. TestNoOtherWay looks at that.
type Way struct {
	Dial  func(ctx context.Context, network, address string) (net.Conn, error)
	Roots *x509.CertPool
}

// newClient is what every request goes through, to a service and to where a person signs in for
// it. It has no proxy, because then nobody here sees where it goes.
func newClient(way *Way) *http.Client {
	t := &http.Transport{
		DialContext:            (&net.Dialer{Timeout: 10 * time.Second, Control: outward.Only}).DialContext,
		ForceAttemptHTTP2:      true,
		DisableCompression:     true,
		TLSHandshakeTimeout:    10 * time.Second,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 256 << 10,
	}
	if way != nil {
		t.DialContext, t.TLSClientConfig = way.Dial, &tls.Config{RootCAs: way.Roots}
	}
	return &http.Client{Transport: guarded{t}, CheckRedirect: stays}
}

// stays lets a service send Workmate on only within the same site, with the same request.
func stays(r *http.Request, via []*http.Request) error {
	if first := via[0]; len(via) > 5 || site(r.URL) != site(first.URL) || r.Method != first.Method || r.URL.User != nil {
		if t := tripOf(r.Context()); t != nil {
			t.mark(func(t *trip) { t.elsewhere = true })
		}
		return ErrElse
	}
	return nil
}

// site is the scheme, host and port of an address.
func site(u *url.URL) string {
	port := u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	}
	return strings.ToLower(u.Scheme+"://"+u.Hostname()) + ":" + port
}

// trip is what happened with the requests of one step, because the library does not say it.
type trip struct {
	mu        sync.Mutex
	called    bool // an action went into a request
	moved     bool // and the service said where to send it to instead
	went      bool // that request got a connection, so the service can have it
	status    int  // of the last answer
	tooMuch   bool
	inward    bool
	elsewhere bool
}

type tripKey struct{}

func tripOf(ctx context.Context) *trip {
	t, _ := ctx.Value(tripKey{}).(*trip)
	return t
}

func (t *trip) mark(f func(*trip)) {
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		f(t)
	}
}

// guarded holds every request to the rules, whatever the library makes of it.
type guarded struct{ next http.RoundTripper }

func (g guarded) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return nil, ErrAddress
	}
	t := tripOf(r.Context())
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", "Workmate")
	call := isCall(r)
	if call {
		// The library sends an action again in some cases, such as after a question in
		// between. Nobody can know here whether that carries it out twice.
		again := t == nil
		t.mark(func(t *trip) { again, t.called, t.moved = t.called && !t.moved, true, false })
		if again {
			return nil, errTwice
		}
		r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
			GotConn: func(httptrace.GotConnInfo) { t.mark(func(t *trip) { t.went = true }) },
		}))
	}
	resp, err := g.next.RoundTrip(r)
	if err != nil {
		if errors.Is(err, outward.ErrInward) {
			t.mark(func(t *trip) { t.inward = true })
		}
		return nil, err
	}
	t.mark(func(t *trip) {
		if t.status = resp.StatusCode; call && (resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect) {
			t.moved = true
		}
	})
	resp.Body = &limited{resp.Body, maxAnswer, t}
	return resp, nil
}

func isCall(r *http.Request) bool {
	if r.Method != http.MethodPost || r.GetBody == nil {
		return false
	}
	body, err := r.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	var q struct {
		Method string `json:"method"`
	}
	return json.NewDecoder(body).Decode(&q) == nil && q.Method == "tools/call"
}

// limited ends an answer that has no end.
type limited struct {
	io.ReadCloser
	left int
	trip *trip
}

func (l *limited) Read(b []byte) (int, error) {
	if l.left <= 0 {
		l.trip.mark(func(t *trip) { t.tooMuch = true })
		return 0, ErrTooMuch
	}
	n, err := l.ReadCloser.Read(b[:min(len(b), l.left)])
	l.left -= n
	return n, err
}

// signed gives the sign-in along, and only to the site of the service itself.
type signed struct {
	next http.RoundTripper
	site string
	give func(context.Context) (Secret, error)
}

func (s signed) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.give == nil || site(r.URL) != s.site {
		return s.next.RoundTrip(r)
	}
	v, err := s.give(r.Context())
	if err != nil {
		return nil, err
	}
	if v.Set() {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+v.show())
	}
	return s.next.RoundTrip(r)
}

// line is one connection to a service.
type line struct {
	session *mcp.ClientSession
	changed atomic.Bool // the service said that its list is another one

	// These go with the lock of the box.
	users int
	gone  bool // nobody gets it any more, so the last one closes it
}

// address takes what a person typed.
func address(text string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(text))
	if err != nil || len(text) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(text, "?#") {
		return nil, ErrAddress // that of the library has the address in it
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

// connect says hello to a service. What it says of itself is not asked for or used, and it gets
// no way to ask for anything: no model, no folders, no fields for a person.
func connect(ctx context.Context, c *http.Client, at string, give func(context.Context) (Secret, error)) (*line, error) {
	u, err := address(at)
	if err != nil {
		return nil, err
	}
	l, t := &line{}, &trip{}
	own := *c
	own.Transport = signed{c.Transport, site(u), give}
	client := mcp.NewClient(&mcp.Implementation{Name: "Workmate", Version: "1"}, &mcp.ClientOptions{
		Capabilities:           &mcp.ClientCapabilities{},
		MultiRoundTrip:         &mcp.MultiRoundTripOptions{Disabled: true},
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { l.changed.Store(true) },
	})
	// Without the stream that stays open: the list is read again so often that it adds nothing,
	// and a service that ends it would take a call down with it.
	way := &mcp.StreamableClientTransport{Endpoint: u.String(), HTTPClient: &own, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxAnswer}
	l.session, err = client.Connect(context.WithValue(ctx, tripKey{}, t), way, nil)
	if err != nil {
		return nil, t.why(ctx, err, ErrNoTools)
	}
	return l, nil
}

// close ends the connection. It does not wait for the service.
func (l *line) close() { go l.session.Close() }

// why puts what went wrong in our own words.
func (t *trip) why(ctx context.Context, err, other error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.inward:
		return ErrInward
	case t.tooMuch:
		return ErrTooMuch
	case t.elsewhere:
		return ErrElse
	case errors.Is(err, ErrSignIn) || t.status == http.StatusUnauthorized:
		return ErrSignIn
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ErrSlow
	case t.status == 0 || t.status == http.StatusTooManyRequests || t.status >= 500:
		return ErrAway
	}
	return other
}

// actions reads the list of what the service can do. The values of the sign-in are not in it: the
// list is kept, and goes to agents.
func (l *line) actions(ctx context.Context, values []Secret) ([]Action, error) {
	l.changed.Store(false) // what is said from here on is news again
	t, out, seen := &trip{}, []Action{}, map[string]bool{}
	for x, err := range l.session.Tools(context.WithValue(ctx, tripKey{}, t), nil) {
		if err != nil {
			return nil, t.why(ctx, err, ErrNoTools)
		}
		if len(out) == maxActions {
			return nil, ErrMany
		}
		if a, ok := actionOf(x); ok && !seen[a.Name] && hide(a.Name, values) == a.Name {
			a.Title, a.Text, a.Input = hide(a.Title, values), hide(a.Text, values), []byte(hide(string(a.Input), values))
			seen[a.Name] = true
			out = append(out, a)
		}
	}
	return out, nil
}

// outcome is what is known of a call after it.
type outcome int

const (
	unsent  outcome = iota // the service surely did not get it
	refused                // it got it, and surely did not do it
	unknown                // nobody knows
	over                   // it answered
)

// call sends one action, once. The error is one of ours, but for a *said.
func (l *line) call(ctx context.Context, name string, input map[string]any) (*mcp.CallToolResult, outcome, error) {
	t := &trip{}
	res, err := l.session.CallTool(context.WithValue(ctx, tripKey{}, t), &mcp.CallToolParams{Name: name, Arguments: input})
	t.mu.Lock()
	went, status := t.went, t.status
	t.mu.Unlock()
	var wrong *jsonrpc.Error
	switch {
	case err == nil && res.NeedsInput():
		return nil, refused, ErrQuestion
	case err == nil:
		return res, over, nil
	case !went:
		return nil, unsent, t.why(ctx, err, ErrAway)
	case status == http.StatusUnauthorized:
		return nil, refused, ErrSignIn
	case status >= 400 && status < 500:
		return nil, refused, ErrRefused
	case status >= 200 && status < 300 && !errors.Is(err, mcp.ErrConnectionClosed) && errors.As(err, &wrong):
		return nil, over, &said{wrong.Message}
	}
	return nil, unknown, t.why(ctx, err, ErrAway)
}

// said is an error in the words of the service. They come from outside, as an answer does.
type said struct{ text string }

func (s *said) Error() string { return "the service says that it went wrong" }

// fields reads the input of an action. Numbers stay as they are written.
func fields(input []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(input))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil || d.More() {
		return nil, errors.New("the input of an action is an object with its fields")
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}
