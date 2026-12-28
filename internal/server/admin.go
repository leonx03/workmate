package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	network "net" // the tests have a net of their own
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Whoever can open the data folder can lead an update, over a socket in it. The
// commands of workmate-server do so, and the program that replaces a version.

// AdminSocket is the place of that socket.
func AdminSocket(dir string) string { return filepath.Join(dir, "admin.sock") }

// ListenAdmin opens it, only for who has the rights of this program. The server on this
// folder has to hold its lock, so what a crash left there belongs to nobody.
func ListenAdmin(dir string) (network.Listener, error) {
	os.Remove(AdminSocket(dir))
	ln, err := network.Listen("unix", AdminSocket(dir))
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(AdminSocket(dir), 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// UpdateHandler takes what UpdateCommand asks. It belongs on that socket only. An app
// with the server inside has only this there, and nothing about devices.
func (s *Server) UpdateHandler() http.Handler {
	mux := http.NewServeMux()
	step := func(f func(*http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := f(r); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
			}
		}
	}
	mux.HandleFunc("GET /update", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(s.UpdateState(r.FormValue("on") != ""))
	})
	mux.HandleFunc("POST /update", step(func(r *http.Request) error { return s.Prepare(r.FormValue("name")) }))
	mux.HandleFunc("POST /update/stop", step(func(r *http.Request) error { return s.StopStep(r.FormValue("id")) }))
	mux.HandleFunc("POST /update/quit", step(func(*http.Request) error { return s.QuitApp() }))
	mux.HandleFunc("POST /update/back", step(func(r *http.Request) error { return s.WentBack(r.FormValue("why")) }))
	mux.HandleFunc("POST /update/unfinished", step(func(r *http.Request) error { return s.NotBack(r.FormValue("why"), r.FormValue("left")) }))
	mux.HandleFunc("DELETE /update", step(func(*http.Request) error { return s.CallOff() }))
	return s.WhileOpen(mux)
}

// AskAdmin asks something at such a socket.
func AskAdmin(socket, method, path string, out any) error {
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (network.Conn, error) {
		return (&network.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer t.CloseIdleConnections()
	c := http.Client{Timeout: 10 * time.Second, Transport: t}
	r, err := http.NewRequest(method, "http://server"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(r)
	if err != nil {
		return fmt.Errorf("the server does not answer here: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return refused(strings.TrimSpace(string(why)))
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// refused is what the server says that is not possible now.
type refused string

func (e refused) Error() string { return string(e) }

// Exit codes of UpdateCommand, on top of those of an UpdateState.
const (
	UpdateCannot   = 2
	UpdateNoServer = 5
)

// UpdateUsage tells of the commands.
const UpdateUsage = `workmate-server update prepare [NAME]  bring the sessions of a computer to a safe
                                       point; the name if more than one is linked
workmate-server update wait            wait until that is so, and show what it waits
                                       for. After a 4: wait on for this
workmate-server update status          show the same once, as JSON
workmate-server update stop ID         end one thing that it waits for
workmate-server update quit            close the app, once all is ready
workmate-server update back WHY        tell the pages that the old version is back
workmate-server update unfinished WHY LEFT
                                       tell the pages what of it is not back
workmate-server update cancel          let all go on

They end with 0 if it is ready or done, 1 if it was called off or never began, 2 if
that is not possible, 3 if it still waits (only status), 4 if a person has to choose
between waiting on, stop and cancel, and 5 if the server does not answer.
After replacing the app, ask status until its phase is "done": a 0 can still be "ready".
`

// UpdateCommand carries out one step of an update, and gives the exit code for it.
func UpdateCommand(socket string, args []string, out io.Writer) int {
	do, arg := "", ""
	if len(args) > 0 {
		do = args[0]
	}
	if len(args) > 1 {
		arg = args[1]
	}
	ends := func(err error) int {
		if _, no := err.(refused); no {
			fmt.Fprintln(out, err)
			return UpdateCannot
		} else if err != nil {
			fmt.Fprintln(out, err)
			return UpdateNoServer
		}
		return 0
	}
	switch {
	case do == "prepare" && len(args) <= 2:
		return ends(AskAdmin(socket, http.MethodPost, "/update?name="+url.QueryEscape(arg), nil))
	case do == "stop" && len(args) == 2:
		return ends(AskAdmin(socket, http.MethodPost, "/update/stop?id="+url.QueryEscape(arg), nil))
	case do == "quit" && len(args) == 1:
		return ends(AskAdmin(socket, http.MethodPost, "/update/quit", nil))
	case do == "back" && len(args) == 2:
		return ends(AskAdmin(socket, http.MethodPost, "/update/back?why="+url.QueryEscape(arg), nil))
	case do == "unfinished" && len(args) == 3:
		return ends(AskAdmin(socket, http.MethodPost, "/update/unfinished?why="+url.QueryEscape(arg)+"&left="+url.QueryEscape(args[2]), nil))
	case do == "cancel" && len(args) == 1:
		return ends(AskAdmin(socket, http.MethodDelete, "/update", nil))
	case do == "status" && len(args) == 1:
		var now UpdateState
		if err := AskAdmin(socket, http.MethodGet, "/update", &now); err != nil {
			return ends(err)
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		e.Encode(now)
		return now.Code
	case do == "wait" && len(args) == 1:
		return waitUpdate(socket, out)
	}
	fmt.Fprint(out, UpdateUsage)
	return UpdateCannot
}

const (
	waitEvery = 2 * time.Second
	waitLost  = time.Minute // a server that starts again is no reason to stop
)

func waitUpdate(socket string, out io.Writer) int {
	last, on, heard := "", "?on=1", time.Now()
	for {
		var now UpdateState
		if err := AskAdmin(socket, http.MethodGet, "/update"+on, &now); err != nil {
			if time.Since(heard) > waitLost {
				fmt.Fprintln(out, err)
				return UpdateNoServer
			}
			time.Sleep(waitEvery)
			continue
		}
		on, heard = "", time.Now()
		if text := now.Text(); text != last {
			last = text
			fmt.Fprint(out, time.Now().Format("15:04:05 "), text)
		}
		if now.Code != UpdateWaits {
			return now.Code
		}
		time.Sleep(waitEvery)
	}
}

// Text puts what an update waits for in words. Names and texts come from sessions;
// quoting keeps them on one line.
func (x UpdateState) Text() string {
	at := func(ms int64) string { return time.UnixMilli(ms).Format("15:04") }
	b := &strings.Builder{}
	switch {
	case x.Phase == "":
		return "No update goes on.\n"
	case x.Code == UpdateChoose:
		fmt.Fprint(b, "This lasts long. Wait on (update wait), end one (update stop ID), or call it off (update cancel).\n")
	case x.Why != "":
		fmt.Fprintf(b, "%s: %s\n", x.Phase, x.Why)
	default:
		fmt.Fprintf(b, "%s\n", x.Phase)
	}
	if !x.Linked && x.Code != UpdateReadyNow {
		fmt.Fprintf(b, "  the computer %q is off\n", x.Computer)
	}
	for _, y := range x.Steps {
		fmt.Fprintf(b, "  %s  %s in %q: %q", y.ID, y.Kind, y.Title, strings.TrimSpace(y.Tool+" "+y.Text))
		if y.Since > 0 {
			fmt.Fprintf(b, ", since %s", at(y.Since))
		}
		if y.Sign > 0 && y.Long { // else each sign would be news
			fmt.Fprintf(b, ", last sign of life %s", at(y.Sign))
		}
		if y.Asked != "" {
			who := "its session"
			if y.Asked != y.Session {
				who = "the session that leads it"
			}
			fmt.Fprintf(b, ", %s says %s: %q", who, cmp.Or(y.Said, "nothing clear"), y.Why)
		}
		fmt.Fprintln(b)
	}
	for _, y := range x.Went {
		fmt.Fprintf(b, "  %q: %s %s\n", y.Title, map[string]string{"on": "goes on", "waiting": "waits for the computer", "not": "does not go on:"}[y.State], y.Why)
	}
	return b.String()
}
