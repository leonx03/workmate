//go:build check

package check

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

// TestWhatOthersCall starts the app as people get it, on Linux, and calls all that other
// programs call in it by name: the icon in the tray, its menu, and what a second start does.
// check/build.sh leaves out the lookup of such methods and names them itself, so one that is
// missing there fails here. It needs a screen and a D-Bus of its own:
//
//	WORKMATE_TEST_APP=/path/to/workmate xvfb-run -a dbus-run-session go test -tags check -run TestWhatOthersCall ./check
func TestWhatOthersCall(t *testing.T) {
	program := os.Getenv("WORKMATE_TEST_APP")
	if program == "" {
		t.Skip("WORKMATE_TEST_APP does not say which app")
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var said bytes.Buffer
	dir, err := os.MkdirTemp("", "others") // not of the test: what the browser engine still writes may not fail it
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	start := func(says io.Writer) (*exec.Cmd, chan error) {
		cmd := exec.Command(program)
		cmd.Env = append(os.Environ(), "WORKMATE_DIR="+dir, "WORKMATE_CONTROL_URL=http://127.0.0.1:9")
		cmd.Stderr = says
		cmd.WaitDelay = 5 * time.Second
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		return cmd, ended
	}
	app, ended := start(&said)
	quit := false
	defer func() {
		if !quit {
			app.Process.Kill()
			<-ended
		}
		if t.Failed() {
			t.Logf("the app said:\n%s", said.String())
		}
	}()

	// The tray is there once both of its objects tell what they have.
	name := "org.kde.StatusNotifierItem-" + strconv.Itoa(app.Process.Pid) + "-1"
	objects := map[dbus.ObjectPath]string{"/StatusNotifierItem": "org.kde.StatusNotifierItem", "/StatusNotifierMenu": "com.canonical.dbusmenu"}
	const properties = "org.freedesktop.DBus.Properties"
	for path, kind := range objects {
		object := conn.Object(name, path)
		var node *introspect.Node
		for until := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if node, err = introspect.Call(object); err == nil {
				break
			}
			select {
			case err := <-ended:
				ended <- err
				t.Fatalf("the app ended by itself: %v", err)
			default:
			}
			if time.Now().After(until) {
				t.Fatalf("%s does not tell what it has: %v", path, err)
			}
		}
		seen := map[string]int{}
		for _, i := range node.Interfaces {
			if i.Name == "org.freedesktop.DBus.Peer" { // of the library itself, for each object
				continue
			}
			for _, m := range i.Methods {
				seen[i.Name]++
				there(t, object, i.Name+"."+m.Name)
			}
		}
		if seen[kind] == 0 || seen[properties] != 3 || seen["org.freedesktop.DBus.Introspectable"] != 1 {
			t.Errorf("%s tells of these methods only: %v", path, seen)
		}
		var all map[string]dbus.Variant
		if err := object.Call(properties+".GetAll", 0, kind).Store(&all); err != nil || len(all) == 0 {
			t.Errorf("%s gives no properties: %v %v", path, all, err)
		}
	}

	icon := conn.Object(name, "/StatusNotifierItem")
	if v, err := icon.GetProperty("org.kde.StatusNotifierItem.Menu"); err != nil || v.Value() != dbus.ObjectPath("/StatusNotifierMenu") {
		t.Errorf("the icon gives as its menu %v: %v", v, err)
	}
	if err := icon.Call("org.kde.StatusNotifierItem.Activate", 0, int32(1), int32(1)).Err; err != nil {
		t.Errorf("a click on the icon: %v", err)
	}

	// A second start hands over to the first one and ends.
	const id = "io.github.leonx03.workmate"
	first := conn.Object(id+".SingleInstance", "/"+dbus.ObjectPath(strings.ReplaceAll(id, ".", "/"))+"/SingleInstance")
	there(t, first, id+".SingleInstance.SendMessage")
	second, over := start(nil)
	select {
	case err := <-over:
		if err != nil {
			t.Errorf("the second start: %v", err)
		}
	case <-time.After(30 * time.Second):
		second.Process.Kill()
		t.Error("the second start does not end")
	}

	// The menu, and Quit in it, which ends the app.
	var revision uint32
	var menu struct {
		ID    int32
		Has   map[string]dbus.Variant
		Under []dbus.Variant
	}
	object := conn.Object(name, "/StatusNotifierMenu")
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) { // the icon answers before it has its menu
		if err := object.Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{}).Store(&revision, &menu); err != nil {
			t.Fatal(err)
		}
		if len(menu.Under) > 0 || time.Now().After(until) {
			break
		}
	}
	items := map[string]int32{}
	for _, v := range menu.Under {
		item, _ := v.Value().([]any)
		if len(item) != 3 {
			t.Fatalf("not an item of a menu: %v", v)
		}
		number, _ := item[0].(int32)
		has, _ := item[1].(map[string]dbus.Variant)
		label, _ := has["label"].Value().(string)
		items[label] = number
	}
	if len(items) != 2 || items["Open Workmate"] == 0 || items["Quit"] == 0 {
		t.Fatalf("the menu has %v", items)
	}
	click := func(label string) error {
		return object.Call("com.canonical.dbusmenu.Event", 0, items[label], "clicked", dbus.MakeVariant(""), uint32(0)).Err
	}
	if err := click("Open Workmate"); err != nil {
		t.Errorf("Open Workmate: %v", err)
	}
	if err := click("Quit"); err != nil && !errors.Is(err, dbus.ErrClosed) {
		t.Logf("Quit: %v", err) // it may be gone before it answers
	}
	select {
	case <-ended:
		quit = true
	case <-time.After(30 * time.Second):
		t.Error("Quit in the menu does not end the app")
	}
}

// there calls a method without what it needs. So it does nothing, and says that something is
// missing. A method that is not there gives another error.
func there(t *testing.T, object dbus.BusObject, method string) {
	t.Helper()
	err := object.Call(method, 0).Err
	var e dbus.Error
	if err != nil && (!errors.As(err, &e) || e.Name != dbus.ErrMsgInvalidArg.Name) {
		t.Errorf("%s: %v", method, err)
	}
}
