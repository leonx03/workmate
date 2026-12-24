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
	"github.com/leonx03/workmate/internal/wire"
)

const usage = `workmate-server            start the server
workmate-server approve    link the devices that wait, one by one
workmate-server devices    list the devices
workmate-server remove ID  unlink a device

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
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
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
