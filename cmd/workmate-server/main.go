// Command workmate-server keeps the sessions and serves the page.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/mesh"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

const usage = `workmate-server            start the server
workmate-server approve    link the devices that wait, one by one
workmate-server devices    list the devices
workmate-server remove ID  unlink a device

To replace the server or the app while sessions are at work:

workmate-server update prepare [NAME]  bring the sessions of a computer to a safe
                                       point; the name if more than one is linked
workmate-server update wait            wait until that is so, and show what it waits
                                       for. After a 4: wait on for this
workmate-server update status          show the same once, as JSON
workmate-server update stop ID         end one thing that it waits for
workmate-server update cancel          let all go on

They end with 0 if it is ready or done, 1 if it was called off or never began, 2 if
that is not possible, 3 if it still waits (only status), 4 if a person has to choose
between waiting on, stop and cancel, and 5 if the server does not answer.
After replacing the app, ask status until its phase is "done": a 0 can still be "ready".

WORKMATE_DIR   where everything is kept (default: workmate-data)
WORKMATE_NAME  name on the network (default: workmate)
`

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	dir := env("WORKMATE_DIR", "workmate-data")
	var err error
	switch args := os.Args[1:]; {
	case len(args) == 0:
		err = serve(dir, env("WORKMATE_NAME", "workmate"))
	case len(args) == 1 && args[0] == "approve":
		err = approve(dir)
	case len(args) == 1 && args[0] == "devices":
		err = list(dir)
	case len(args) == 2 && args[0] == "remove":
		err = call(dir, http.MethodDelete, "/devices/"+args[1], nil)
	case len(args) >= 2 && args[0] == "update":
		os.Exit(update(dir, args[1:], os.Stdout))
	default:
		fmt.Print(usage)
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}

func socket(dir string) string { return filepath.Join(dir, "admin.sock") }

func serve(dir, name string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	node, err := mesh.Start(ctx, filepath.Join(dir, "network"), name, func(url string) {
		log.Printf("sign in once to put this server on your network:\n\n    %s\n", url)
	})
	if err != nil {
		return err
	}
	defer node.Close()
	srv, err := server.New(server.Options{Dir: dir, Identify: node.Identify, HostOK: node.HostOK})
	if err != nil {
		return err
	}
	defer srv.Close()

	// The first device is approved by whoever can run a command on the server.
	os.Remove(socket(dir))
	admin, err := net.Listen("unix", socket(dir))
	if err != nil {
		return err
	}
	if err := os.Chmod(socket(dir), 0o600); err != nil {
		return err
	}
	go http.Serve(admin, adminHandler(srv))

	ln, err := node.Listen()
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: node.Front(srv, srv.Linked), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: log.New(quiet{}, "", 0)}
	if secure, err := node.ListenTLS(ctx); err != nil {
		log.Print("only http, because nothing can listen for https: ", err)
	} else {
		go func() {
			if err := hs.Serve(secure); !errors.Is(err, http.ErrServerClosed) {
				log.Print("https stopped, and only http is left: ", err)
			}
		}()
	}
	go func() {
		<-ctx.Done()
		hs.Close()
	}()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// quiet leaves out of the log that a visitor broke off https. A browser does so
// each time that it tries the short name, which is not in the certificate.
type quiet struct{}

func (quiet) Write(b []byte) (int, error) {
	if !bytes.Contains(b, []byte("TLS handshake error")) {
		log.Print(string(b))
	}
	return len(b), nil
}

func adminHandler(srv *server.Server) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(srv.Devices()) })
	do := func(f func(string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := f(r.PathValue("id")); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
			}
		}
	}
	mux.HandleFunc("POST /devices/{id}", do(srv.Approve))
	mux.HandleFunc("DELETE /devices/{id}", do(srv.Remove))
	step := func(f func(*http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := f(r); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
			}
		}
	}
	mux.HandleFunc("GET /update", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(srv.UpdateState(r.FormValue("on") != ""))
	})
	mux.HandleFunc("POST /update", step(func(r *http.Request) error { return srv.Prepare(r.FormValue("name")) }))
	mux.HandleFunc("POST /update/stop", step(func(r *http.Request) error { return srv.StopStep(r.FormValue("id")) }))
	mux.HandleFunc("DELETE /update", step(func(*http.Request) error { return srv.CallOff() }))
	return mux
}

func call(dir, method, path string, out any) error {
	c := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket(dir))
	}}}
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

// Exit codes of update, on top of those that the server gives.
const (
	cannot   = 2
	noServer = 5
)

// update carries out one step of an update, and gives the exit code for it.
func update(dir string, args []string, out io.Writer) int {
	arg := ""
	if len(args) > 1 {
		arg = args[1]
	}
	ends := func(err error) int {
		if _, no := err.(refused); no {
			fmt.Fprintln(out, err)
			return cannot
		} else if err != nil {
			fmt.Fprintln(out, err)
			return noServer
		}
		return 0
	}
	switch do := args[0]; {
	case do == "prepare" && len(args) <= 2:
		return ends(call(dir, http.MethodPost, "/update?name="+url.QueryEscape(arg), nil))
	case do == "stop" && len(args) == 2:
		return ends(call(dir, http.MethodPost, "/update/stop?id="+url.QueryEscape(arg), nil))
	case do == "cancel" && len(args) == 1:
		return ends(call(dir, http.MethodDelete, "/update", nil))
	case do == "status" && len(args) == 1:
		var now server.UpdateState
		if err := call(dir, http.MethodGet, "/update", &now); err != nil {
			return ends(err)
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		e.Encode(now)
		return now.Code
	case do == "wait" && len(args) == 1:
		return wait(dir, out)
	}
	fmt.Fprint(out, usage)
	return cannot
}

const (
	waitEvery = 2 * time.Second
	waitLost  = time.Minute // a server that starts again is no reason to stop
)

func wait(dir string, out io.Writer) int {
	last, on, heard := "", "?on=1", time.Now()
	for {
		var now server.UpdateState
		if err := call(dir, http.MethodGet, "/update"+on, &now); err != nil {
			if time.Since(heard) > waitLost {
				fmt.Fprintln(out, err)
				return noServer
			}
			time.Sleep(waitEvery)
			continue
		}
		on, heard = "", time.Now()
		if text := tellUpdate(now); text != last {
			last = text
			fmt.Fprint(out, time.Now().Format("15:04:05 "), text)
		}
		if now.Code != server.UpdateWaits {
			return now.Code
		}
		time.Sleep(waitEvery)
	}
}

// tellUpdate puts what an update waits for in words. Names and texts come from
// sessions; quoting keeps them on one line.
func tellUpdate(x server.UpdateState) string {
	at := func(ms int64) string { return time.UnixMilli(ms).Format("15:04") }
	b := &strings.Builder{}
	switch {
	case x.Phase == "":
		return "No update goes on.\n"
	case x.Code == server.UpdateChoose:
		fmt.Fprint(b, "This lasts long. Wait on (update wait), end one (update stop ID), or call it off (update cancel).\n")
	case x.Why != "":
		fmt.Fprintf(b, "%s: %s\n", x.Phase, x.Why)
	default:
		fmt.Fprintf(b, "%s\n", x.Phase)
	}
	if !x.Linked && x.Code != server.UpdateReadyNow {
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

func describe(d wire.Device) string {
	kind := "browser"
	if d.Computer {
		kind = "computer"
	}
	// Names come from the devices; quoting keeps them on one line.
	return fmt.Sprintf("%s  %-8s  %q  owner %q", d.ID, kind, d.Name, d.Owner)
}

func list(dir string) error {
	var all []wire.Device
	if err := call(dir, http.MethodGet, "/devices", &all); err != nil {
		return err
	}
	for _, d := range all {
		state := "linked "
		if d.Waiting {
			state = "waiting"
		}
		fmt.Println(state, describe(d))
	}
	return nil
}

func approve(dir string) error {
	var all []wire.Device
	if err := call(dir, http.MethodGet, "/devices", &all); err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	n := 0
	for _, d := range all {
		if !d.Waiting {
			continue
		}
		n++
		fmt.Printf("%s\nLink this device? [y/N] ", describe(d))
		line, _ := in.ReadString('\n')
		if s := strings.ToLower(strings.TrimSpace(line)); s != "y" && s != "yes" {
			fmt.Println("Not linked.")
			continue
		}
		if err := call(dir, http.MethodPost, "/devices/"+d.ID, nil); err != nil {
			return err
		}
		fmt.Println("Linked.")
	}
	if n == 0 {
		fmt.Println("No device waits. Open the page on the device first.")
	}
	return nil
}
