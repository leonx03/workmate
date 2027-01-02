package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/web"
)

// Desktop is what only the window can do.
type Desktop struct {
	PickFolder func(title string) (string, error)       // empty if the person changed their mind
	PickFile   func(title string) (string, error)       // the same
	SaveFile   func(title, name string) (string, error) // the same, for a new file
	LoginURL   func() string                            // of the network, while it needs one
	OpenLogin  func()
	Shield     func(on bool)    // leaves the window out of pictures of the screen, as far as the system does that
	Open       func(url string) // in the browser
	Installs   *Installs        // nothing where this program cannot be installed
}

// installs are the pages that tell how to install the program of an agent.
var installs = map[string]string{
	"claude": "https://code.claude.com/docs/en/setup",
	"codex":  "https://developers.openai.com/codex/cli",
}

var goodRepo = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

var answerPath = regexp.MustCompile(`^/api/sessions/([a-z0-9]+)/answer$`)

var messagePath = regexp.MustCompile(`^/api/sessions/[^/]+/messages$`)

// wordPath is where a person says what a session may do with the desktop.
var wordPath = regexp.MustCompile(`^/api/sessions/([^/]+)/desk$`)

// haltPath is where a person stops the turn of a session.
var haltPath = regexp.MustCompile(`^/api/sessions/([^/]+)/stop$`)

const maxMessage = 1 << 20 // more than the server takes

// Window serves the page to the app's own window. It must never be put on a
// port: whoever reaches it can approve what the agents here ask.
func (a *App) Window(d Desktop) http.Handler {
	a.desks.mu.Lock()
	a.desks.shield = d.Shield
	a.desks.mu.Unlock()
	mux := http.NewServeMux()
	page := web.Handler(true)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("If-None-Match") // WebView2 hangs on "not modified"
		page.ServeHTTP(w, r)
	})

	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			cfg := a.Config()
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", cfg.host(), cfg.host()
			p.Out.Header.Del("Accept-Encoding")
			a.sign(p.Out, cfg)
		},
		Transport: trips(a.fromWindow),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, a.says("the server cannot be reached", noData), http.StatusBadGateway)
		},
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if privatePath(r.URL.Path) {
			http.Error(w, "only for the app", http.StatusForbidden)
			return
		}
		// An agent of this computer waits here, so the answer goes straight to
		// it. The server refuses answers that come from a computer.
		if m := answerPath.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
			var q struct {
				ID   string
				OK   bool
				Keep string

				Minutes int
			}
			if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
				http.Error(w, "unreadable request", http.StatusBadRequest)
				return
			}
			if q.OK && a.guarded() {
				http.Error(w, a.guardedText("approve it on another device"), http.StatusForbidden)
				return
			}
			if q.OK && a.isCard(m[1], q.ID) {
				http.Error(w, errCardHow.Error(), http.StatusBadRequest)
				return
			}
			if q.Keep == "" && a.farWindow(r.Context(), m[1], q.ID, q.OK) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// What a yes also approves for later and the yes itself are one step, or a
			// refusal could come between them.
			a.answering.Lock()
			defer a.answering.Unlock()
			if a.wasLate(q.ID) {
				http.Error(w, wire.LateText, http.StatusConflict)
				return
			}
			if q.OK && q.Keep != "" {
				if err := a.allow(m[1], q.ID, q.Keep); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
			}
			if !a.answeredFor(m[1], q.ID, q.OK, true, q.Minutes, q.Keep) {
				http.Error(w, a.says("this question is not open on this computer; answer it on a phone, or in the window of the computer it is about", "this question is not open any more"), http.StatusConflict)
			} else {
				a.record(m[1], wire.Event{Kind: wire.Answer, ID: q.ID, OK: q.OK, Keep: q.Keep, Minutes: q.Minutes, By: a.Config().Name, At: time.Now().UnixMilli()})
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		// That a session on a local model may go to an outside model is a yes too, and what a
		// coordinator left for a person, or that a session may go on, is not for the agent that has the mouse.
		if messagePath.MatchString(r.URL.Path) && r.Method == http.MethodPost && a.guarded() {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessage))
			var q struct {
				Share         bool
				Answers, GoOn string
			}
			if err != nil || json.NewDecoder(bytes.NewReader(b)).Decode(&q) != nil {
				http.Error(w, "unreadable request", http.StatusBadRequest)
				return
			}
			if q.Share {
				http.Error(w, a.guardedText("confirm it on another device"), http.StatusForbidden)
				return
			}
			if q.Answers != "" {
				http.Error(w, a.guardedText("answer it on another device"), http.StatusForbidden)
				return
			}
			if q.GoOn != "" {
				http.Error(w, a.guardedText("do it on another device"), http.StatusForbidden)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		// With the desktop in use a Stop goes on here, and a yes does not. Both go straight to a
		// session of this computer: the server takes no yes from a computer, and a Stop also
		// counts while there is no server. That hears it from the app.
		if m := wordPath.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<10))
			var q struct {
				Do   string
				Wait int64
			}
			if err != nil || json.Unmarshal(b, &q) != nil {
				http.Error(w, "unreadable request", http.StatusBadRequest)
				return
			}
			if (q.Do == wire.DeskAll || q.Do == wire.DeskApprove) && a.guarded() {
				http.Error(w, a.guardedText("approve it on another device"), http.StatusForbidden)
				return
			}
			if here := a.works.get(m[1]).Account != ""; here && q.Do == wire.DeskStop {
				a.deskWord(m[1], q.Do, 0)
				w.WriteHeader(http.StatusNoContent)
				return
			} else if here && q.Do == wire.DeskAll {
				if err := a.letAll(m[1]); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// While a step waits for a yes the mouse and keyboard are free, so that comes from a person.
			if here := a.works.get(m[1]).Account != ""; here && (q.Do == wire.DeskApprove || q.Do == wire.DeskSkip) {
				if err := a.answersStep(m[1], q.Do, q.Wait, true); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		// A Stop of the turn goes on to the server. What the session may do on the desktop ends
		// here already, because the server can be away, or can think that the turn is over.
		if m := haltPath.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
			a.deskWord(m[1], wire.DeskStop, 0)
		}
		proxy.ServeHTTP(w, r)
	})

	fail := func(w http.ResponseWriter, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	mux.HandleFunc("GET /app/status", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Config()
		out := map[string]any{"page": web.Page, "server": cfg.Server, "name": cfg.Name, "far": cfg.Far, "apart": cfg.apart(), "apartHow": a.apartHow(), "through": a.throughState(), "vaults": a.vaultState(), "desk": a.deskState(), "admin": a.AdminState(), "mode": known(cfg.Mode), "chosen": cfg.Chosen, "direct": opens(cfg.Mode, cfg.Direct), "opening": a.opening(), "folders": a.moves.here(cfg.Folders), "sandbox": a.sandboxState(), "vpn": a.vpnState(), "repos": a.repoState(), "sends": a.sendState(), "git": a.withGit(),
			"link": a.LinkState(), "working": a.working(), "problem": a.LinkProblem(), "login": cfg.Home == HomeServer && d.LoginURL() != "", "accounts": a.accounts(), "starts": a.starts(), "renamed": a.canGoBack(), "moving": a.moves.underway(), "changed": a.files.waiting.Load(), "github": a.opt.GitHub.SignedIn(r.Context())}
		out["install"] = d.Installs.state()
		out["ticks"] = a.privateState()
		if wire.PrivatesOpen(wire.PrivateReading) {
			out["privates"], out["privatesLeft"] = a.orders.knows.Load(), len(a.leftHere())
		}
		if a.LinkState() != Linked { // else the page has them from the server, with what a person closed
			out["drives"] = a.Drives()
		}
		a.homeState(out)
		if x := a.releaseState(); x != nil {
			out["releases"] = x
		}
		json.NewEncoder(w).Encode(out)
	})
	if a.opt.Ask { // else nobody can choose, and all is as before there was a choice
		mux.HandleFunc("POST /app/home", func(w http.ResponseWriter, r *http.Request) {
			var q struct{ Home, Name string }
			if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
				http.Error(w, "unreadable request", http.StatusBadRequest)
				return
			}
			fail(w, a.SetHome(q.Home, q.Name))
		})
		mux.HandleFunc("POST /app/install", func(w http.ResponseWriter, r *http.Request) {
			var q struct{ Program string }
			json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q)
			page := installs[q.Program]
			if page == "" {
				http.Error(w, "unknown program", http.StatusBadRequest)
				return
			}
			d.Open(page)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("POST /app/place", placed(d.Installs))
	mux.HandleFunc("POST /app/accounts", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			agent.Account
			Pick bool // an existing folder of Claude Code, or the file that starts an own server
		}
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		q.Dir = ""
		if q.Pick && q.Kind == wire.Own {
			path, err := d.PickFile("Choose the script or program that starts this server")
			if err == nil && path != "" {
				err = a.AddServer(r.Context(), q.Account, path)
			}
			fail(w, err)
			return
		}
		if q.Pick {
			var err error
			if q.Dir, err = d.PickFolder("Choose the folder of this Claude account"); err != nil || q.Dir == "" {
				fail(w, err)
				return
			}
		}
		id, err := a.AddAccount(r.Context(), q.Account)
		if err == nil && !q.Pick && q.Kind != wire.Own {
			err = a.SignIn(r.Context(), id)
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/accounts/{id}/login", func(w http.ResponseWriter, r *http.Request) { fail(w, a.SignIn(r.Context(), r.PathValue("id"))) })
	mux.HandleFunc("DELETE /app/accounts/{id}", func(w http.ResponseWriter, r *http.Request) { fail(w, a.RemoveAccount(r.PathValue("id"))) })
	mux.HandleFunc("POST /app/accounts/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Pick bool
			Args string
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		path := ""
		if q.Pick {
			var err error
			if path, err = d.PickFile("Choose the script or program that starts this server"); err != nil || path == "" {
				fail(w, err)
				return
			}
		}
		fail(w, a.SetStart(r.PathValue("id"), path, q.Args))
	})
	mux.HandleFunc("DELETE /app/accounts/{id}/start", func(w http.ResponseWriter, r *http.Request) { fail(w, a.ForgetStart(r.PathValue("id"))) })
	mux.HandleFunc("POST /app/accounts/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ On bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.RunServer(r.PathValue("id"), q.On))
	})
	mux.HandleFunc("GET /app/update", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(a.updateHere()) })
	// The server takes no word about an update from a computer that runs agents. From
	// the window it goes through the app, which signs it. To begin one, or not to wait
	// for it any more, is only for who sits here: no server is asked, and none can.
	mux.HandleFunc("POST /app/update", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 4<<10))
		var q struct{ ID, Do, Offer string }
		if err == nil {
			err = json.Unmarshal(b, &q)
		}
		if err != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if q.Do == wire.UpdateStart || q.Do == wire.UpdateNow {
			if err := a.beginUpdate(q.Do == wire.UpdateNow, q.ID, q.Offer); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		resp, code, err := a.fetch(r.Context(), http.MethodPost, "/api/app/update", bytes.NewReader(b))
		if err != nil {
			http.Error(w, err.Error(), cmp.Or(code, http.StatusBadGateway))
			return
		}
		resp.Body.Close()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/releases", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ On bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetUpdates(q.On))
	})
	mux.HandleFunc("POST /app/releases/look", func(w http.ResponseWriter, r *http.Request) { fail(w, a.LookNow()) })
	mux.HandleFunc("POST /app/login", func(w http.ResponseWriter, r *http.Request) { d.OpenLogin(); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /app/pr", func(w http.ResponseWriter, r *http.Request) {
		var q wire.PR
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		if !goodRepo.MatchString(q.Repo) || q.Number < 1 {
			http.Error(w, "this is not a pull request", http.StatusBadRequest)
			return
		}
		d.Open(fmt.Sprintf("https://github.com/%s/pull/%d", q.Repo, q.Number))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /app/notes", func(w http.ResponseWriter, r *http.Request) {
		list, err := a.Drafts(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("POST /app/notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Keep bool }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		fail(w, a.Decide(r.Context(), r.PathValue("id"), q.Keep))
	})
	mux.HandleFunc("POST /app/server", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name string }
		json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q)
		fail(w, a.SetServer(q.Name))
	})
	mux.HandleFunc("POST /app/mode", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Mode   string
			Direct *Opening // Ask first gives direct work too, and what the person saw of that
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetMode(q.Mode, q.Direct))
	})
	mux.HandleFunc("POST /app/far", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ On bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetFar(q.On))
	})
	mux.HandleFunc("POST /app/through", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ On bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetThrough(q.On))
	})
	mux.HandleFunc("POST /app/apart", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Accounts []string }
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetApart(q.Accounts))
	})
	mux.HandleFunc("POST /app/desk", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ On bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if q.On && a.guarded() {
			http.Error(w, "a session uses this computer now", http.StatusForbidden)
			return
		}
		fail(w, a.SetDesk(q.On))
	})
	mux.HandleFunc("POST /app/admin", func(w http.ResponseWriter, r *http.Request) {
		var q wire.AdminWord
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if q.Do == wire.AdminTurnOn && a.guarded() { // this route also stays open for switching off
			http.Error(w, a.guardedText("stop it first, or do this on another device"), http.StatusForbidden)
			return
		}
		fail(w, a.SetAdmin(q, a.Config().Name, true))
	})
	mux.HandleFunc("POST /app/admin/remove", func(w http.ResponseWriter, r *http.Request) { fail(w, a.RemoveAdmin(a.Config().Name)) })
	mux.HandleFunc("GET /app/admin/log", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.AdminPast()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /app/accounts/{id}/sees", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Model string
			On    bool
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.SetSees(r.PathValue("id"), q.Model, q.On))
	})
	mux.HandleFunc("POST /app/accounts/{id}/aim", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Model string }
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if x, err := a.accountOf(r.PathValue("id")); err != nil || !slices.Contains(x.Sees, q.Model) {
			fail(w, errNoAim)
			return
		}
		go a.aim(r.PathValue("id"), q.Model) // the window sees at the desktop how it goes
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /app/desk/clicks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(a.clicks.sums(time.Now()))
	})
	mux.HandleFunc("DELETE /app/desk/clicks", func(w http.ResponseWriter, r *http.Request) { fail(w, a.clicks.clear()) })
	mux.HandleFunc("GET /app/desk/halts", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(a.halts.sums(time.Now()))
	})
	mux.HandleFunc("DELETE /app/desk/halts", func(w http.ResponseWriter, r *http.Request) { fail(w, a.halts.clear()) })
	mux.HandleFunc("POST /app/file", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Session, ID, Name string }
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		path, err := a.saveFile(r.Context(), q.Session, q.ID, q.Name)
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"path": path})
	})
	mux.HandleFunc("POST /app/folder/pick", func(w http.ResponseWriter, r *http.Request) {
		path, err := d.PickFolder("Choose a folder to link")
		if err == nil && path != "" {
			err = a.LinkFolder(path)
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/folder/root", func(w http.ResponseWriter, r *http.Request) {
		path, err := d.PickFolder("Choose your work folder")
		if err == nil && path != "" {
			err = a.SetRoot(path)
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/folder/make", func(w http.ResponseWriter, r *http.Request) {
		home, err := os.UserHomeDir()
		if err == nil {
			path := filepath.Join(home, "workmate-test")
			if err = os.MkdirAll(path, 0o700); err == nil {
				if ready, _ := git.Ready(r.Context(), path); !ready {
					err = git.Init(r.Context(), path)
				}
			}
			if err == nil {
				err = a.LinkFolder(path)
			}
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/folder/change", func(w http.ResponseWriter, r *http.Request) {
		var q wire.Change
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.ChangeHere(q))
	})
	// Who goes to GitHub without a question once this change, or putting back a setup, links a folder again.
	again := func(w http.ResponseWriter, list []relinked, err error) {
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(list)
	}
	mux.HandleFunc("GET /app/folder/change", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		list, err := a.LinksAgain(wire.Change{Folder: q.Get("folder"), What: q.Get("what"), To: q.Get("to"), Repo: q.Get("repo")})
		again(w, list, err)
	})
	mux.HandleFunc("GET /app/setup/restore", func(w http.ResponseWriter, r *http.Request) {
		at, _ := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
		list, err := a.RestoreLinksAgain(at)
		again(w, list, err)
	})
	mux.HandleFunc("POST /app/folder/models", func(w http.ResponseWriter, r *http.Request) {
		var q ModelChoice
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.ChooseModels(q))
	})
	mux.HandleFunc("GET /app/folder", func(w http.ResponseWriter, r *http.Request) {
		short, cancel := context.WithTimeout(r.Context(), aboutTime) // as for a phone: a person waits for this
		defer cancel()
		x, err := a.About(short, r.URL.Query().Get("path"), r.URL.Query().Has(wire.AskUnsent))
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(x)
	})
	mux.HandleFunc("GET /app/folder/move", func(w http.ResponseWriter, r *http.Request) {
		// It changes nothing, and still it is only for who sits here: see below.
		if a.guarded() {
			http.Error(w, a.guardedText("stop it first"), http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if q.Has("back") {
			x, err := a.LookAtBack(r.Context(), q.Get("back"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			json.NewEncoder(w).Encode(x)
			return
		}
		json.NewEncoder(w).Encode(a.LookAtMove(r.Context(), q.Get("path"), q.Get("in"), q.Get("name"), q.Has("keep")))
	})
	// It only looks too, and it can be asked about many places at once.
	mux.HandleFunc("POST /app/folder/move/places", func(w http.ResponseWriter, r *http.Request) {
		if a.guarded() {
			http.Error(w, a.guardedText("stop it first"), http.StatusForbidden)
			return
		}
		var q struct {
			Path string
			In   []string
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil || q.Path == "" || len(q.In) > maxFolders {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"why": a.noPlaces(r.Context(), q.Path, q.In)})
	})
	mux.HandleFunc("POST /app/folder/move", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Path, In, Name string
			Keep           bool   // in another folder: with the rules that count now
			Back           string // alone it puts an earlier one back
			Saw            ToMove // the look that the page showed
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || (q.Path == "" || q.Name == "") == (q.Back == "") || q.Back != "" && (q.Path+q.In+q.Name != "" || q.Keep) {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		var x Moved
		var err error
		if q.Back != "" {
			x, err = a.PutNameBack(r.Context(), q.Back, q.Saw)
		} else {
			x, err = a.MoveFolder(r.Context(), q.Path, q.In, q.Name, q.Keep, q.Saw)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if w.Header().Set("Content-Type", "application/json"); x.ID == "" || len(x.InWay) > 0 { // nothing changed
			w.WriteHeader(http.StatusConflict)
		}
		json.NewEncoder(w).Encode(x)
	})
	mux.HandleFunc("POST /app/folder/move/leave", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID string }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil || q.ID == "" {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.LeaveName(q.ID))
	})
	mux.HandleFunc("GET /app/folder/contents", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(a.Contents(r.Context(), r.URL.Query().Get("path")))
	})
	mux.HandleFunc("POST /app/folder/delete", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Path     string
			Sessions []string
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.DeleteFolder(context.WithoutCancel(r.Context()), q.Path, q.Sessions))
	})
	mux.HandleFunc("POST /app/folder/git", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path string }
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		fail(w, a.BeginGit(r.Context(), q.Path))
	})
	mux.HandleFunc("POST /app/folder/link", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path, Repo string }
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		fit, err := a.LinkGit(context.WithoutCancel(r.Context()), q.Path, q.Repo)
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"fit": fit})
	})
	mux.HandleFunc("GET /app/folder/publish", func(w http.ResponseWriter, r *http.Request) {
		x, err := a.WouldGo(r.Context(), r.URL.Query().Get("path"), r.URL.Query().Get("into"))
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(x)
	})
	mux.HandleFunc("POST /app/folder/publish", func(w http.ResponseWriter, r *http.Request) {
		var q Publish
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		err := a.Publish(r.Context(), q)
		if errors.Is(err, git.ErrChanged) { // the page shows it anew
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/folder/leave", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path string }
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		fail(w, a.LeaveUnsent(r.Context(), q.Path))
	})
	mux.HandleFunc("GET /app/get", func(w http.ResponseWriter, r *http.Request) {
		q, err := a.letsOut(r.FormValue("folder"), r.FormValue("repo"))
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(q)
	})
	mux.HandleFunc("POST /app/get", func(w http.ResponseWriter, r *http.Request) {
		var q word
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.yesFor(q))
	})
	mux.HandleFunc("POST /app/github/again", func(w http.ResponseWriter, r *http.Request) {
		a.opt.GitHub.Again()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /app/deleted", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(a.DeletedFolders()) })
	mux.HandleFunc("POST /app/deleted/{id}", func(w http.ResponseWriter, r *http.Request) {
		x, err := a.PutBack(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(x)
	})
	mux.HandleFunc("DELETE /app/deleted/{id}", func(w http.ResponseWriter, r *http.Request) { fail(w, a.RemoveDeleted(r.PathValue("id"))) })
	mux.HandleFunc("GET /app/repos", func(w http.ResponseWriter, r *http.Request) {
		list, _, err := a.opt.GitHub.Repos(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("POST /app/repos", func(w http.ResponseWriter, r *http.Request) {
		a.startRepos()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /app/setup", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(a.History(20)) })
	mux.HandleFunc("POST /app/setup/restore", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ At int64 }
		json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q)
		fail(w, a.Restore(q.At))
	})
	mux.HandleFunc("POST /app/vpn/pick", func(w http.ResponseWriter, r *http.Request) {
		path, err := d.PickFile("Choose the WireGuard file of your VPN")
		if err == nil && path != "" {
			err = a.SetVPN(path)
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/vpn/connect", func(w http.ResponseWriter, r *http.Request) { go a.connectVPN(); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /app/vpn", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ All bool }
		json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q)
		fail(w, a.AllVPN(q.All))
	})
	mux.HandleFunc("DELETE /app/vpn", func(w http.ResponseWriter, r *http.Request) { fail(w, a.RemoveVPN()) })
	mux.HandleFunc("POST /app/vaults", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name, Reads, Token, Password string }
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.AddVault(q.Name, q.Reads, q.Token, q.Password))
	})
	mux.HandleFunc("POST /app/vaults/{id}/try", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Password string }
		if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.TryVault(r.PathValue("id"), q.Password))
	})
	a.keyRoutes(mux, fail)
	a.toolRoutes(mux, d)
	a.privateRoutes(mux, fail)
	a.orderRoutes(mux, d, fail)
	mux.HandleFunc("POST /app/keepers/{id}/end", func(w http.ResponseWriter, r *http.Request) { fail(w, a.EndKeeper(r.PathValue("id"))) })
	mux.HandleFunc("DELETE /app/vaults/{id}", func(w http.ResponseWriter, r *http.Request) { fail(w, a.RemoveVault(r.PathValue("id"))) })
	mux.HandleFunc("POST /app/sandbox", func(w http.ResponseWriter, r *http.Request) {
		go a.haveImage(context.Background())
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/accounts/{id}/sandbox", func(w http.ResponseWriter, r *http.Request) {
		page, err := a.SignInSandbox(r.PathValue("id"))
		if err == nil {
			d.Open(page)
		}
		fail(w, err)
	})
	mux.HandleFunc("POST /app/accounts/{id}/sandbox/code", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Code string }
		json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q)
		fail(w, a.PasteCode(r.PathValue("id"), q.Code))
	})

	// WebView2 hands a response over only when it is complete, so the window
	// asks for the live messages piece by piece.
	mux.HandleFunc("POST /app/live", func(w http.ResponseWriter, r *http.Request) {
		f, err := a.follow(r.URL.RawQuery)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"id": f})
	})
	mux.HandleFunc("GET /app/live/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		f := a.lives[r.PathValue("id")]
		a.mu.Unlock()
		if f == nil {
			http.Error(w, "gone", http.StatusGone)
			return
		}
		b, open := f.next(20 * time.Second)
		if !open {
			http.Error(w, "gone", http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(b)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Whoever has the mouse of this computer could be an agent. Only these
		// go on then; each of them takes something away or changes nothing.
		if a.guarded() && strings.HasPrefix(r.URL.Path, "/app/") && r.Method != http.MethodGet && !slices.Contains([]string{"/app/desk", "/app/live", "/app/admin"}, r.URL.Path) {
			http.Error(w, a.guardedText("stop it first, or do this on another device"), http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// liveFeed is the stream of the server for one view of the window.
type liveFeed struct {
	mu     sync.Mutex
	buf    []byte
	closed bool
	ready  chan struct{}
	asked  time.Time
	cancel context.CancelFunc
}

func (a *App) follow(query string) (string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	r, err := a.request(ctx, http.MethodGet, "/api/live?"+query, nil)
	if err != nil {
		cancel()
		return "", err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		cancel()
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return "", errNotApproved
	}
	f := &liveFeed{ready: make(chan struct{}, 1), asked: time.Now(), cancel: cancel}
	id := store.NewID()
	a.mu.Lock()
	for _, old := range a.lives { // there is one window with one view
		old.cancel()
	}
	a.lives = map[string]*liveFeed{id: f}
	a.mu.Unlock()
	go func() {
		defer resp.Body.Close()
		defer cancel()
		b := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(b)
			f.mu.Lock()
			f.buf = append(f.buf, b[:n]...)
			f.closed = err != nil || time.Since(f.asked) > time.Minute || len(f.buf) > 32<<20
			done := f.closed
			f.mu.Unlock()
			select {
			case f.ready <- struct{}{}:
			default:
			}
			if done {
				return
			}
		}
	}()
	return id, nil
}

func (f *liveFeed) next(wait time.Duration) (b []byte, open bool) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		f.mu.Lock()
		f.asked = time.Now()
		b, f.buf = f.buf, nil
		closed := f.closed
		f.mu.Unlock()
		if len(b) > 0 || closed {
			return b, len(b) > 0 || !closed
		}
		select {
		case <-f.ready:
		case <-timer.C:
			return nil, true
		}
	}
}

// Placing is the window of a program that does not stand in its place yet. All that it can
// do is ask about that. There is no app: no settings, no sessions and no server.
type Placing struct {
	Place   string       // the folder where Install puts it
	Install func() error // what goes wrong is a sentence for a person
	Open    func() error // opens it where it is
}

func (x Placing) Window() http.Handler {
	mux := http.NewServeMux()
	page := web.Handler(true)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("If-None-Match") // WebView2 hangs on "not modified"
		page.ServeHTTP(w, r)
	})
	none := func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Workmate is not open yet", http.StatusBadGateway)
	}
	mux.HandleFunc("/api/", none)
	mux.HandleFunc("/app/", none)
	mux.HandleFunc("GET /app/status", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"page": web.Page, "place": x.Place, "accounts": []any{}})
	})
	var mu sync.Mutex
	done := false
	mux.HandleFunc("POST /app/place", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Install *bool }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil || q.Install == nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		mu.Lock() // a second press waits, and then finds it done
		defer mu.Unlock()
		does := x.Open
		if *q.Install {
			does = x.Install
		}
		if !done {
			if err := does(); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			done = true
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}
