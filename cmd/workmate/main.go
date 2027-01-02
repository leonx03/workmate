// Command workmate is the app: a window, a tray icon and the part that runs
// agents on this computer.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/mesh"
	"github.com/leonx03/workmate/internal/server"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// instance is the name by which a second start finds the first one.
const instance = "io.github.leonx03.workmate"

var notName = regexp.MustCompile(`[^a-z0-9]+`)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	started := time.Now()
	dir := os.Getenv("WORKMATE_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(base, "workmate")
	}
	if over, err := first(os.Args[1:], dir); over || err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var ui *application.App
	var window *application.WebviewWindow
	var core *app.App
	var node *mesh.Later
	var quitting atomic.Bool
	show := func() { window.Show(); window.Focus() }

	host, _ := os.Hostname()
	ui = application.New(application.Options{
		Name:        "Workmate",
		Description: "Your AI sessions, on every device",
		Icon:        icon,
		Assets: application.AssetOptions{DisableLogging: true, Handler: late(func() http.Handler {
			return core.Window(app.Desktop{
				LoginURL:  node.Login,
				Installs:  installs(dir),
				Open:      func(url string) { ui.Browser.OpenURL(url) },
				Shield:    func(on bool) { window.SetContentProtection(on) },
				OpenLogin: func() { ui.Browser.OpenURL(node.Login()) },
				PickFolder: func(title string) (string, error) {
					return ui.Dialog.OpenFile().SetTitle(title).ShowHiddenFiles(true).CanChooseDirectories(true).
						CanChooseFiles(false).CanCreateDirectories(true).AttachToWindow(window).PromptForSingleSelection()
				},
				PickFile: func(title string) (string, error) {
					return ui.Dialog.OpenFile().SetTitle(title).AttachToWindow(window).PromptForSingleSelection()
				},
				SaveFile: func(title, name string) (string, error) {
					d := ui.Dialog.SaveFile()
					d.SetOptions(&application.SaveFileDialogOptions{Title: title, Filename: name, CanCreateDirectories: true, Window: window})
					return d.PromptForSingleSelection()
				},
			})
		})},
		// Else the page may only sound after a click, so not after a new start in the
		// tray. If this flag stops working, Settings says that it needs that click.
		Windows: application.WindowsOptions{AdditionalBrowserArgs: []string{"--autoplay-policy=no-user-gesture-required"}},
		// A second start shows the first one, and never runs beside it.
		SingleInstance: &application.SingleInstanceOptions{UniqueID: instance,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { show() }},
	})

	// It starts at the first request to a server, so at once if this computer uses one.
	node = mesh.StartLater(ctx, filepath.Join(dir, "network"), "workmate-"+strings.Trim(notName.ReplaceAllString(strings.ToLower(host), "-"), "-"),
		func(url string) { ui.Browser.OpenURL(url) })
	defer node.Close()
	runner := &agent.Host{}
	leave := func() { quitting.Store(true); core.Quit(); ui.Quit() }
	core, err := app.Open(app.Options{Dir: dir, Version: server.Version(), Client: node.Client(), Addrs: node.Addrs, Near: node, Network: node.State, Agent: runner, Close: leave, Ask: true, FindsReleases: true, Holder: holder})
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()

	window = ui.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Workmate", Width: 1100, Height: 760, MinWidth: 360, MinHeight: 480, URL: "/",
		BackgroundColour: application.NewRGB(11, 34, 39),
	})
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if !quitting.Load() { // work goes on in the tray
			window.Hide()
			e.Cancel()
		}
	})
	menu := ui.NewMenu()
	menu.Add("Open Workmate").OnClick(func(*application.Context) { show() })
	menu.Add("Quit").OnClick(func(*application.Context) { leave() })
	tray := ui.SystemTray.New()
	tray.SetIcon(icon)
	tray.SetTooltip("Workmate")
	tray.SetMenu(menu)
	tray.OnClick(show)

	if os.Getenv("WORKMATE_MEASURE") != "" {
		measure(started, ui)
	}
	err = ui.Run()
	core.Quit() // it can also end without the tray
	cancel()
	<-done
	return err
}
