// Package inside is a Workmate server in the app itself, for a computer that works
// alone. It has no address: the app and its window reach it over connections in the
// memory of this program, so no other program can knock. Only whoever replaces the app
// gets in, over a socket in its folder that knows nothing but updates.
package inside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/net/memnet"
)

// Host is the one name that the server goes by.
const Host = "here"

// Home is that server, open on its folder.
type Home struct {
	dir         string
	srv         *server.Server
	http        *http.Server
	app, person *end
	updates     *http.Server
	socket      net.Listener // of updates
}

// end is one of the two ways in. Which one a request came through is all that says who
// asks, so nothing in the request itself can.
type end struct {
	*http.Transport
	ln *memnet.Listener
}

func newEnd(name string) *end {
	ln := memnet.Listen(name)
	return &end{ln: ln, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return ln.Dial(ctx, "tcp", name)
		},
		DisableCompression:  true, // it goes nowhere
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     time.Minute,
	}}
}

// isPerson is where a connection keeps that it is that of the window.
type isPerson struct{}

// Open makes the server on dir and links the app with this key, which goes by name. It
// gives store.ErrTaken if another server has the folder.
func Open(dir, key, name string) (*Home, error) {
	srv, err := server.New(server.Options{Dir: dir, Own: Host, HostOK: func(host string) bool { return host == Host },
		Identify: func(r *http.Request) (wire.Peer, error) {
			person, known := r.Context().Value(isPerson{}).(bool)
			if !known {
				return wire.Peer{}, errors.New("this did not come from the app")
			}
			return wire.Peer{ID: Host, Name: name, Person: person}, nil
		}})
	if err != nil {
		return nil, err
	}
	h := &Home{dir: dir, srv: srv, app: newEnd("app"), person: newEnd("person")}
	h.http = &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(ln net.Listener) context.Context {
			return context.WithValue(context.Background(), isPerson{}, ln == net.Listener(h.person.ln))
		}}
	for _, e := range []*end{h.app, h.person} {
		go func() {
			if err := h.http.Serve(e.ln); !errors.Is(err, http.ErrServerClosed) {
				log.Print("the server in the app stopped: ", err)
			}
		}()
	}
	if err := h.link(key, name); err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

// ServeUpdates lets the program that replaces this app bring the sessions to rest, over
// a socket in the folder until Close. All else works without it.
func (h *Home) ServeUpdates() error {
	ln, err := server.ListenAdmin(h.dir)
	if err != nil {
		return err
	}
	h.socket = ln
	h.updates = &http.Server{Handler: h.srv.UpdateHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	go h.updates.Serve(ln)
	return nil
}

// link lets the app in. It is the only one that can be there, and still shows its key.
func (h *Home) link(key, name string) error {
	r, err := http.NewRequest(http.MethodGet, "http://"+Host+"/api/me", nil)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Workmate-Name", name)
	resp, err := h.app.RoundTrip(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return fmt.Errorf("the server in the app: %s: %s", resp.Status, why)
	}
	var me struct{ ID string }
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		return err
	}
	return h.srv.Approve(me.ID)
}

// App is the way in for the app, and so for all that an agent can reach.
func (h *Home) App() http.RoundTripper { return h.app }

// Person is the way in for who sits at the window. It must never be given to anything
// that an agent can use.
func (h *Home) Person() http.RoundTripper { return h.person }

// Empty reports whether nothing would be lost without this folder.
func (h *Home) Empty() bool { return h.srv.Empty() }

// Close ends all connections and lets go of the folder.
func (h *Home) Close() {
	h.http.Close()
	if h.updates != nil {
		h.updates.Close()
		h.socket.Close() // also if it did not serve yet: its file goes before another server can have the folder
	}
	for _, e := range []*end{h.app, h.person} {
		e.ln.Close()
		e.CloseIdleConnections()
	}
	h.srv.Close()
}
