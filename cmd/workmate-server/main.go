// Command workmate-server keeps the sessions and serves the page.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/mesh"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const usage = `workmate-server            start the server
workmate-server approve    link the devices that wait, one by one
workmate-server devices    list the devices
workmate-server remove ID  unlink a device

To replace the server or the app while sessions are at work:

` + server.UpdateUsage + `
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
		os.Exit(server.UpdateCommand(socket(dir), args[1:], os.Stdout))
	default:
		fmt.Print(usage)
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}

func socket(dir string) string { return server.AdminSocket(dir) }

func serve(dir, name string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// First the folder: the name on the network is in it too, and may not be there twice.
	var node *mesh.Node
	srv, err := open(ctx, server.Options{Dir: dir,
		Identify: func(r *http.Request) (wire.Peer, error) { return node.Identify(r) },
		HostOK:   func(host string) bool { return node.HostOK(host) }})
	if err != nil {
		return err
	}
	defer srv.Close() // last, so that the next one finds nothing at work here
	node, err = mesh.Start(ctx, filepath.Join(dir, "network"), name, func(url string) {
		log.Printf("sign in once to put this server on your network:\n\n    %s\n", url)
	})
	if err != nil {
		return err
	}
	defer node.Close()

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

// patience is how long the server from before this one gets to end.
var patience = 10 * time.Second

// open makes the server, once the one before it let go of the folder.
func open(ctx context.Context, opt server.Options) (*server.Server, error) {
	for end := time.Now().Add(patience); ; {
		srv, err := server.New(opt)
		if !errors.Is(err, store.ErrTaken) || time.Now().After(end) {
			return srv, err
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return nil, err
		}
	}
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
	mux.Handle("/update", srv.UpdateHandler())
	mux.Handle("/update/", srv.UpdateHandler())
	return srv.WhileOpen(mux)
}

func call(dir, method, path string, out any) error {
	return server.AskAdmin(socket(dir), method, path, out)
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
