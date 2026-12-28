package main

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/server"
	"github.com/wailsapp/wails/v3/pkg/application"
)

var usable = make(chan struct{})

// late makes the real handler at the first request, when everything it needs
// has been started.
func late(make func() http.Handler) http.Handler {
	get := sync.OnceValue(make)
	ready := sync.OnceFunc(func() { close(usable) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		get().ServeHTTP(w, r)
		if r.URL.Path == "/app/status" { // the page runs and asked its first question
			ready()
		}
	})
}

// measure prints how long the start took, and quits. The build uses it to hold
// the app to the limit in the plan.
func measure(started time.Time, ui *application.App) {
	go func() {
		<-usable
		if server.Release != "" {
			fmt.Println("release", server.Release)
		}
		fmt.Printf("usable after %d ms\n", time.Since(started).Milliseconds())
		time.Sleep(5 * time.Second) // time to read the memory from outside
		ui.Quit()
	}()
}
