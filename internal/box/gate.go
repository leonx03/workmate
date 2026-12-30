package box

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// OwnHost is the name by which the agent in a sandbox reaches the server with
// your own models. The gate knows where that really is.
const OwnHost = "own-models.workmate"

// Gate decides about every connection out of one sandbox. What comes in is a
// request to a web proxy.
type Gate struct {
	// Secret is only known to the agent itself, not to the commands it runs.
	// With it the agent reaches its provider and nothing else.
	Secret string
	Hosts  []string          // of the provider
	Own    *url.URL          // the server with own models, if the agent uses one
	OwnKey string            // for that server; it does not go into the sandbox
	OwnWay http.RoundTripper // how to get there, such as a Way; without it as the system does

	// Private marks the gate of a private thread. Then the agent gets answers of that one
	// model, over an OwnWay that is a Way and ends with the yes of a person, and without
	// such a way nothing. All else is refused, whatever the other fields say.
	Private *Answers
	once    sync.Once
	now     chan struct{} // a place for each question of a private thread that is under way

	// Allow says whether a command may reach a host on the internet. It may
	// take as long as a person needs to answer. If it may not, why is what the
	// command hears, or empty.
	Allow func(ctx context.Context, host string) (ok bool, why string)

	// Route says which way out a connection takes: that of the agent itself,
	// or that of a command. An error means none. Without it all go plain.
	Route func(agent bool) (*Route, error)

	// GitHub answers what a command asks of GitHub through the app, which has
	// the sign-in.
	GitHub http.Handler
}

func (g *Gate) route(agent bool) (*Route, error) {
	if g.Route == nil {
		return Plain, nil
	}
	return g.Route(agent)
}

// gitHub is the name that GitHub's own program asks for. It comes over a
// socket in the sandbox and not as a request to a proxy.
const gitHub = "api.github.com"

// public accepts addresses on the internet. The computer itself, the network
// at home and a private network such as Tailscale are not for a sandbox.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range inside {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var inside = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	// These hide an IPv4 address, which could be one of the above.
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

var errInside = errors.New("this address is not on the internet")

// outside connects to the internet only. It looks at the address that is
// really used, so a name that points inward does not help.
var outside = &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
	if a, err := netip.ParseAddrPort(address); err != nil || !public(a.Addr()) {
		return errInside
	}
	return nil
}}

func (g *Gate) agent(r *http.Request) bool {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("agent:"+g.Secret))
	return g.Secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(want)) == 1
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	agent := g.agent(r)
	r.Header.Del("Proxy-Authorization")
	r.Header.Del("Proxy-Connection")
	target := r.URL.Host
	if r.Method == http.MethodConnect {
		target = r.Host
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		host, port = target, "80"
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if g.Private != nil {
		g.private(w, r, agent && host == OwnHost)
		return
	}
	allowed := func() bool {
		ok, why := false, ""
		if g.Allow != nil {
			ok, why = g.Allow(r.Context(), host)
		}
		if !ok {
			http.Error(w, "Workmate: "+cmp.Or(why, host+" is not allowed in this folder"), http.StatusForbidden)
		}
		return ok
	}
	switch {
	case host == "" && !agent && r.Host == gitHub && g.GitHub != nil:
		g.GitHub.ServeHTTP(w, r)
	case host == "":
		http.Error(w, "this is a proxy", http.StatusBadRequest)
	case agent && host == OwnHost && g.Own != nil:
		if r.Method == http.MethodConnect {
			g.within(w, &http.Server{Handler: g.own()})
			return
		}
		g.own().ServeHTTP(w, r)
	case agent:
		for _, h := range g.Hosts {
			if h == host && port == "443" && r.Method == http.MethodConnect {
				g.tunnel(w, r, true, net.JoinHostPort(host, port))
				return
			}
		}
		http.Error(w, "the agent itself only reaches its provider", http.StatusForbidden)
	case !allowed():
	case r.Method == http.MethodConnect:
		g.tunnel(w, r, false, net.JoinHostPort(host, port))
	case r.URL.Scheme != "http":
		http.Error(w, "this is a proxy for http and https", http.StatusBadRequest)
	default:
		way, err := g.route(false)
		if err != nil {
			unreachable(w, r, err)
			return
		}
		(&httputil.ReverseProxy{Transport: way.http, FlushInterval: -1, Rewrite: func(p *httputil.ProxyRequest) {}, ErrorHandler: unreachable}).ServeHTTP(w, r)
	}
}

func unreachable(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, "Workmate: "+err.Error(), http.StatusBadGateway)
}

// own passes a request on to the server with own models.
func (g *Gate) own() http.Handler {
	return &httputil.ReverseProxy{Transport: g.OwnWay, FlushInterval: -1, ErrorHandler: unreachable, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = g.Own.Scheme, g.Own.Host, g.Own.Host
		p.Out.Header.Del("X-Api-Key")
		p.Out.Header.Del("Authorization")
		if g.OwnKey != "" {
			p.Out.Header.Set("Authorization", "Bearer "+g.OwnKey)
		}
	}}
}

// Way carries requests to one server with local models, for work that may reach no other
// computer than the one that a person chose. That is this computer, or another one that they
// called their own. It looks at each connection anew and at the address that is really used,
// asks no proxy, and follows the server to no other address. What it cannot find out is no.
type Way struct {
	To   *url.URL
	Mine bool         // a person called the other computer that To names their own; else it is this one
	Near Near         // the network of Workmate itself, if there is one
	May  func() error // asked again at each request, and at a connection over Near, if there is one

	// Over is closed once the yes to this way is gone. That cuts off what is under way, and
	// the way never works again, also not after a new yes.
	Over <-chan struct{}

	// Network and Device are the device on Near that the person saw, as Near.Device gave it. A
	// name and an address can go to another one, and with http nothing else tells them apart.
	Network, Device string

	Look func(ctx context.Context, host string) ([]netip.Addr, error) // for tests: instead of the system

	roots *x509.CertPool // for tests; nil is those of the system
}

// Near is a network of its own, on which another computer can have such a server.
type Near interface {
	// Device finds another device there by its name or address, and gives the ID that it
	// keeps there. It also says which network that is, even if the device is not there. What
	// is not known is empty.
	Device(ctx context.Context, host string) (network, id string, err error)
	// Dial connects to host over that network, never in another way and only if it still is
	// that device of that network.
	Dial(ctx context.Context, host, network, id string, port uint16) (net.Conn, error)
}

var (
	ErrNotHere  = errors.New("this address is not on this computer, or not only")
	ErrPlain    = errors.New("another computer is only reached with https, or over the network of Workmate itself")
	ErrOther    = errors.New("this address leads to another computer now, or Workmate uses another network")
	ErrAway     = errors.New("Workmate does not see that computer on its own network now")
	errAnother  = errors.New("this is not the server that was chosen")
	errLeads    = errors.New("the server points to another address")
	errNoServer = errors.New("this is not the address of a server")
	errOver     = errors.New("this model may not be used any more")
)

// here reports whether an address belongs to this computer. One that only counts on a part
// of the network can be there twice, so it does not.
func here(a netip.Addr) bool {
	a = a.Unmap()
	if a.Zone() != "" || !a.IsLoopback() && !a.IsGlobalUnicast() {
		return false
	}
	if a.IsLoopback() {
		return true
	}
	list, err := net.InterfaceAddrs()
	return err == nil && slices.ContainsFunc(list, func(x net.Addr) bool {
		n, ok := x.(*net.IPNet)
		if !ok {
			return false
		}
		b, ok := netip.AddrFromSlice(n.IP)
		return ok && b.Unmap() == a
	})
}

// home gives the addresses behind a name, if every one of them belongs to this computer.
func (w *Way) home(ctx context.Context, host string) ([]netip.Addr, error) {
	look := w.Look
	if look == nil {
		look = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	var list []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		list = []netip.Addr{a}
	} else if list, err = look(ctx, host); err != nil {
		return nil, err
	}
	if len(list) == 0 || slices.ContainsFunc(list, func(a netip.Addr) bool { return !here(a) }) {
		return nil, ErrNotHere
	}
	return list, nil
}

// Fits says whether a connection may be made as things are now, without making one. The
// certificate of another computer only shows at the connection.
func (w *Way) Fits(ctx context.Context) error {
	if w.To == nil || w.To.Hostname() == "" || w.To.Scheme != "http" && w.To.Scheme != "https" {
		return errNoServer
	}
	if !w.Mine {
		_, err := w.home(ctx, w.To.Hostname())
		return err
	}
	if w.To.Scheme == "https" {
		return nil // the certificate says who it is
	}
	return w.same(ctx, w.To.Hostname())
}

// same says whether host is still the device that the person saw. Only ErrOther means that it
// is another one.
func (w *Way) same(ctx context.Context, host string) error {
	if w.Near == nil || w.Network == "" || w.Device == "" {
		return ErrPlain
	}
	network, id, err := w.Near.Device(ctx, host)
	switch {
	case network != "" && network != w.Network, err == nil && id != "" && id != w.Device:
		return ErrOther
	case err != nil || network == "" || id == "":
		return ErrAway
	}
	return nil
}

// far connects to a computer that a person called their own.
func (w *Way) far(ctx context.Context, network, address, host, port string) (net.Conn, error) {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	on, id := w.Network, w.Device
	if w.To.Scheme == "https" {
		err = ErrPlain
		if w.Near != nil {
			on, id, err = w.Near.Device(ctx, host)
		}
		if err != nil {
			return (&net.Dialer{Timeout: 20 * time.Second}).DialContext(ctx, network, address)
		}
	} else if err := w.same(ctx, host); err != nil {
		return nil, err
	}
	c, err := w.Near.Dial(ctx, host, on, id, uint16(n))
	if w.May != nil { // if it became another one just now, who keeps the yes hears it here
		if no := w.May(); no != nil {
			if err == nil {
				c.Close()
			}
			return nil, no
		}
	}
	return c, err
}

func (w *Way) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if w.Mine {
		return w.far(ctx, network, address, host, port)
	}
	list, err := w.home(ctx, host)
	if err != nil {
		return nil, err
	}
	// The name is not looked up again: it could say something else by then.
	only := &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if a, err := netip.ParseAddrPort(address); err != nil || !here(a.Addr()) {
			return ErrNotHere
		}
		return nil
	}}
	slices.SortStableFunc(list, func(a, b netip.Addr) int { return a.Unmap().BitLen() - b.Unmap().BitLen() }) // most servers listen on IPv4
	for _, a := range list {
		var c net.Conn
		if c, err = only.DialContext(ctx, "tcp", net.JoinHostPort(a.Unmap().String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// RoundTrip gives each request a connection of its own, so that none goes over one that was
// good before.
func (w *Way) RoundTrip(r *http.Request) (*http.Response, error) {
	var err error
	if w.May != nil {
		err = w.May() // this one also knows why it ended
	}
	if err == nil && w.over() {
		err = errOver
	}
	if err == nil {
		err = w.Fits(r.Context())
	}
	if err == nil && (r.URL.Scheme != w.To.Scheme || r.URL.Host != w.To.Host || r.Host != "" && r.Host != w.To.Host) {
		err = errAnother
	}
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	ctx, cancel := context.WithCancel(r.Context())
	if w.Over != nil {
		go func() {
			select {
			case <-w.Over:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	answer, err := (&http.Transport{
		DialContext:         w.dial, // and no Proxy, whatever the environment says
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: w.roots},
		TLSHandshakeTimeout: 20 * time.Second,
		DisableKeepAlives:   true,
	}).RoundTrip(r.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	if answer.StatusCode/100 == 3 || answer.StatusCode == http.StatusSwitchingProtocols {
		answer.Body.Close()
		cancel()
		return nil, errLeads
	}
	answer.Body = &underWay{answer.Body, cancel}
	return answer, nil
}

func (w *Way) over() bool {
	select {
	case <-w.Over:
		return true
	default:
		return false
	}
}

// underWay is an answer that is cut off once its way is over.
type underWay struct {
	io.ReadCloser
	done func()
}

func (u *underWay) Close() error {
	defer u.done()
	return u.ReadCloser.Close()
}

// Answers is all that a private thread may ask outside its sandbox: what one model says.
type Answers struct {
	Path  string // of its server, before /v1/messages
	Model string // as that server calls it
}

const (
	maxAsk  = 64 << 20 // bytes in one question, with the whole conversation
	maxAsks = 4        // questions of one thread at a time; the next one waits
)

func (g *Gate) asks() chan struct{} {
	g.once.Do(func() { g.now = make(chan struct{}, maxAsks) })
	return g.now
}

// silent keeps what goes wrong with a private thread out of the log of the app.
var silent = log.New(io.Discard, "", 0)

// server answers what comes out of a sandbox.
func (g *Gate) server() *http.Server {
	s := &http.Server{Handler: g, ReadHeaderTimeout: time.Minute}
	if g.Private != nil {
		s.ErrorLog = silent
	}
	return s
}

func (g *Gate) private(w http.ResponseWriter, r *http.Request, own bool) {
	way, _ := g.OwnWay.(*Way)
	if !own || way == nil || way.To == nil || way.May == nil || way.Over == nil || g.Private.Model == "" {
		http.Error(w, "Workmate: this thread reaches nothing but its own model", http.StatusForbidden)
		return
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { g.answer(way, w, r) })
	if r.Method == http.MethodConnect {
		g.within(w, &http.Server{Handler: h, ErrorLog: silent})
		return
	}
	h(w, r)
}

// answer passes on one question to the model of a private thread. What goes out is made anew:
// of what came in there is only the body, once it was read, and a few headers.
func (g *Gate) answer(way *Way, w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix((&url.URL{Path: g.Private.Path}).EscapedPath(), "/") + "/v1/messages"
	if r.Method != http.MethodPost || r.URL.EscapedPath() != path || r.URL.RawQuery != "" && r.URL.RawQuery != "beta=true" {
		http.Error(w, "Workmate: this thread can only ask its model for an answer", http.StatusForbidden)
		return
	}
	// Each question is held as a whole until its answer is there, so the others wait.
	select {
	case g.asks() <- struct{}{}:
		defer func() { <-g.asks() }()
	case <-r.Context().Done():
		return
	case <-way.Over:
		http.Error(w, "Workmate: "+errOver.Error(), http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAsk))
	if err != nil {
		http.Error(w, "Workmate: this question is too large, or it is not whole", http.StatusRequestEntityTooLarge)
		return
	}
	gone := func() bool { return way.over() || r.Context().Err() != nil }
	if err := (&asked{model: g.Private.Model, over: gone}).check(body); err != nil {
		http.Error(w, "Workmate: "+err.Error(), http.StatusForbidden)
		return
	}
	(&httputil.ReverseProxy{Transport: way, FlushInterval: -1, ErrorLog: silent, Rewrite: func(p *httputil.ProxyRequest) {
		to, _ := url.Parse(path)
		p.Out.URL = &url.URL{Scheme: way.To.Scheme, Host: way.To.Host, Path: to.Path, RawPath: to.RawPath, RawQuery: r.URL.RawQuery}
		p.Out.Host, p.Out.Trailer, p.Out.TransferEncoding = way.To.Host, nil, nil
		p.Out.Body, p.Out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		h := http.Header{"Content-Type": {"application/json"}, "User-Agent": {""}}
		for _, name := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta"} {
			if x := p.In.Header.Values(name); len(x) > 0 {
				h[name] = x
			}
		}
		if g.OwnKey != "" {
			h.Set("Authorization", "Bearer "+g.OwnKey)
		}
		p.Out.Header = h
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		if way.over() { // trying again does not help
			http.Error(w, "Workmate: "+errOver.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, "Workmate: the model of this thread cannot be reached now", http.StatusBadGateway)
	}}).ServeHTTP(w, r)
}

var (
	errAsk   = errors.New("this is not a question that this thread may ask")
	errModel = errors.New("this thread only gets answers of its own model")
	errDeep  = errors.New("this question has too many levels")
)

const (
	maxLevels = 64 // of a question as a whole: a tool can have a deep form
	maxBlocks = 10 // blocks in blocks; the agent itself sends two
)

// asked reads one question of a private thread: a request for an answer in the form of the
// Messages API. Each name that may be in it stands below, at the place where it may be. What is
// not known is refused, as a server could fetch something for it, or load or change a model.
type asked struct {
	model string
	over  func() bool // nobody waits for the answer any more
	deep  int         // the number of blocks around this one
}

type part func(*asked, json.RawMessage) error

// check says whether a body asks for an answer of this model and for nothing else.
func (q *asked) check(body []byte) error {
	if levels(body) > maxLevels {
		return errDeep
	}
	return object(map[string]part{
		"model": func(q *asked, raw json.RawMessage) error {
			if name, ok := word(raw); !ok || name != q.model {
				return errModel
			}
			return nil
		},
		"messages":   list(object(map[string]part{"role": plain, "content": blocks})),
		"system":     blocks,
		"tools":      list(tool),
		"max_tokens": plain, "stream": plain, "temperature": plain, "top_p": plain, "top_k": plain, "stop_sequences": list(plain),
		"tool_choice":        object(map[string]part{"type": plain, "name": plain, "disable_parallel_tool_use": plain}),
		"thinking":           object(map[string]part{"type": plain, "budget_tokens": plain, "display": plain}),
		"output_config":      object(map[string]part{"effort": plain, "format": object(map[string]part{"type": plain, "schema": form})}),
		"context_management": object(map[string]part{"edits": list(edit)}),
		"metadata":           object(map[string]part{"user_id": plain}),
	}, "model")(q, body)
}

var (
	amount = either(object(map[string]part{"type": plain, "value": plain}))
	edit   = object(map[string]part{"type": plain, "keep": amount, "trigger": amount, "clear_at_least": amount, "exclude_tools": list(plain), "clear_tool_inputs": either(list(plain))})
	cache  = either(object(map[string]part{"type": plain, "ttl": plain, "scope": plain}))

	// A tool with another type runs at the server.
	tool = object(map[string]part{"type": oneOf("custom"), "name": plain, "description": plain, "input_schema": form, "cache_control": cache,
		"strict": plain, "eager_input_streaming": plain, "defer_loading": plain})
)

// blocks looks at what is said in a message. All that is in a block has to come with it, so
// there is no address of a file or a page.
func blocks(q *asked, raw json.RawMessage) error {
	if _, ok := word(raw); ok {
		return nil
	}
	if q.deep++; q.deep > maxBlocks {
		return errDeep
	}
	defer func() { q.deep-- }()
	return list(block)(q, raw)
}

func block(q *asked, raw json.RawMessage) error {
	source := object(map[string]part{"type": oneOf("base64", "text", "content"), "media_type": plain, "data": plain, "content": blocks}, "type")
	kinds := map[string]map[string]part{
		"text":              {"text": plain, "citations": none},
		"image":             {"source": source},
		"document":          {"source": source, "title": plain, "context": plain, "citations": either(object(map[string]part{"enabled": plain}))},
		"tool_use":          {"id": plain, "name": plain, "input": free, "caller": either(object(map[string]part{"type": oneOf("direct")}))},
		"tool_result":       {"tool_use_id": plain, "is_error": plain, "content": blocks},
		"thinking":          {"thinking": plain, "signature": plain},
		"redacted_thinking": {"data": plain},
	}
	var is struct{ Type json.RawMessage }
	if json.Unmarshal(raw, &is) != nil {
		return errAsk
	}
	kind, _ := word(is.Type)
	parts := kinds[kind]
	if parts == nil {
		return errAsk
	}
	parts["type"], parts["cache_control"] = oneOf(kind), cache // so there is no other type beside it
	return object(parts, "type")(q, raw)
}

// form looks at the form of a tool or an answer. Its names are free, but it may not point to an
// address, as a server could fetch that.
func form(_ *asked, raw json.RawMessage) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		}
		name, _ := t.(string)
		if err != nil {
			return errAsk
		}
		points := false
		for _, n := range []string{"$ref", "$dynamicRef", "$recursiveRef", "$id", "$schema"} {
			points = points || strings.EqualFold(n, name)
		}
		if !points {
			continue
		}
		if t, err = d.Token(); err != nil {
			return errAsk
		}
		_, standard, _ := strings.Cut(fmt.Sprint(t), "://")
		if at, ok := t.(string); ok && !strings.HasPrefix(at, "#") && !(strings.EqualFold(name, "$schema") && strings.HasPrefix(standard, "json-schema.org/")) {
			return errAsk
		}
	}
}

func free(*asked, json.RawMessage) error { return nil }

func plain(_ *asked, raw json.RawMessage) error {
	if len(raw) == 0 || raw[0] == '{' || raw[0] == '[' {
		return errAsk
	}
	return nil
}

func none(_ *asked, raw json.RawMessage) error {
	if list, err := items(raw); err != nil || len(list) > 0 {
		return errAsk
	}
	return nil
}

func oneOf(words ...string) part {
	return func(_ *asked, raw json.RawMessage) error {
		if w, ok := word(raw); !ok || !slices.Contains(words, w) {
			return errAsk
		}
		return nil
	}
}

// either is a plain value, or what is inside.
func either(inside part) part {
	return func(q *asked, raw json.RawMessage) error {
		if plain(q, raw) == nil {
			return nil
		}
		return inside(q, raw)
	}
}

func list(each part) part {
	return func(q *asked, raw json.RawMessage) error {
		all, err := items(raw)
		for _, x := range all {
			if err == nil {
				err = each(q, x)
			}
		}
		return err
	}
}

// object is one with these names and no others, each of them once. Servers differ in which of
// two they take, and in whether capitals count, so neither may be in doubt.
func object(parts map[string]part, needed ...string) part {
	return func(q *asked, raw json.RawMessage) error {
		if q.over != nil && q.over() {
			return errOver
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		if t, err := d.Token(); err != nil || t != json.Delim('{') {
			return errAsk
		}
		seen := map[string]bool{}
		for d.More() {
			t, err := d.Token()
			name, _ := t.(string)
			inside := parts[name]
			if err != nil || inside == nil || seen[name] {
				return errAsk
			}
			seen[name] = true
			var value json.RawMessage
			if d.Decode(&value) != nil {
				return errAsk
			}
			if err := inside(q, value); err != nil {
				return err
			}
		}
		if _, err := d.Token(); err != nil {
			return errAsk
		}
		if _, err := d.Token(); err != io.EOF {
			return errAsk
		}
		for _, name := range needed {
			if !seen[name] {
				return errAsk
			}
		}
		return nil
	}
}

// levels counts how deep a text of JSON goes, in one pass.
func levels(b []byte) (most int) {
	now, quoted := 0, false
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{' || c == '[':
			now++
			most = max(most, now)
		case c == '}' || c == ']':
			now--
		}
	}
	return most
}

func word(raw json.RawMessage) (s string, ok bool) {
	return s, len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil
}

func items(raw json.RawMessage) (list []json.RawMessage, err error) {
	if raw != nil && json.Unmarshal(raw, &list) != nil {
		return nil, errAsk
	}
	return list, nil
}

func hijack(w http.ResponseWriter) (net.Conn, io.Reader, error) {
	c, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, nil, err
	}
	c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		c.Close()
		return nil, nil, err
	}
	return c, rw.Reader, nil
}

// within answers requests inside a tunnel to the server with own models. Some
// clients make a tunnel also without encryption.
func (g *Gate) within(w http.ResponseWriter, s *http.Server) {
	c, r, err := hijack(w)
	if err != nil {
		return
	}
	l := &one{c: &buffered{c, r}, done: make(chan struct{})}
	s.ReadHeaderTimeout = time.Minute
	s.Serve(l)
}

func (g *Gate) tunnel(w http.ResponseWriter, r *http.Request, agent bool, target string) {
	way, err := g.route(agent)
	if err != nil {
		unreachable(w, r, err)
		return
	}
	out, err := way.dial(r.Context(), "tcp", target)
	if err != nil {
		unreachable(w, r, err)
		return
	}
	defer out.Close()
	in, from, err := hijack(w)
	if err != nil {
		return
	}
	defer in.Close()
	go func() {
		io.Copy(out, from)
		out.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(in, out)
}

// buffered is a connection of which a part was read already.
type buffered struct {
	net.Conn
	r io.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }

// one is a listener with a single connection.
type one struct {
	c    net.Conn
	done chan struct{}
}

func (o *one) Accept() (net.Conn, error) {
	if c := o.c; c != nil {
		o.c = nil
		return &last{c, o.done}, nil
	}
	<-o.done
	return nil, net.ErrClosed
}
func (o *one) Close() error   { return nil }
func (o *one) Addr() net.Addr { return addr{} }

type last struct {
	net.Conn
	done chan struct{}
}

func (l *last) Close() error {
	err := l.Conn.Close()
	if err == nil {
		close(l.done)
	}
	return err
}
