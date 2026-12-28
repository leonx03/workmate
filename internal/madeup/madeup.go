// Package madeup gives tests a private network that does not exist.
package madeup

import (
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// Setting is 1 where a test may listen beyond this computer on Windows too. The
// checks on GitHub have it. check/part and build.yml name it as well.
const Setting = "WORKMATE_TEST_LISTEN"

// Listens is what a test calls before it listens on anything else than
// loopback, itself or through a library. The firewall of Windows asks a person
// about each new program that does so, and each test program is new. So on
// Windows such a test only runs where Setting says that it may.
func Listens(t testing.TB) {
	t.Helper()
	if os.Getenv(SameTags) == "1" {
		app, err := appTags()
		if err == nil {
			err = compare(builtWith(), app)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if !may(runtime.GOOS, os.Getenv(Setting)) {
		t.Skipf("it listens on all addresses, and then the firewall of Windows asks for permission. GitHub runs it. To run it here: %s=1", Setting)
	}
}

func may(system, setting string) bool { return system != "windows" || setting == "1" }

// SameTags is 1 where what uses the network has to be tested with the tags of the app
// that people get. That app lacks parts of the library, and only then a test notices one
// that it needs. The checks on GitHub have it, in build.yml.
const SameTags = "WORKMATE_TEST_TAGS"

// here is the folder of the test, also when the test goes to another one.
var here, _ = os.Getwd()

// appTags reads the tags that the app is built with.
func appTags() (string, error) {
	for dir := here; ; dir = filepath.Dir(dir) {
		b, err := os.ReadFile(filepath.Join(dir, "cmd", "workmate", "tags"))
		if err == nil || dir == filepath.Dir(dir) {
			return string(b), err
		}
	}
}

func builtWith() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			if kv.Key == "-tags" {
				return kv.Value
			}
		}
	}
	return ""
}

// compare looks if a test was built with the tags of the app. Only check may be there too.
func compare(built, app string) error {
	list := func(tags string) []string {
		all := strings.Split(strings.TrimSpace(tags), ",")
		slices.Sort(all)
		return slices.DeleteFunc(all, func(tag string) bool { return tag == "check" })
	}
	if !slices.Equal(list(built), list(app)) {
		return fmt.Errorf("this test is built with the tags %q, and the app with %q", built, app)
	}
	return nil
}

// Network is a made-up private network that nodes reach at ip. With signIn,
// a person has to let each node in.
func Network(t testing.TB, ip string, signIn bool) *testcontrol.Server {
	t.Helper()
	Listens(t)
	netns.SetEnabled(false)
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, ip), RequireAuth: signIn,
		DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: "example.ts.net", Logf: logger.Discard}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(control)
	hs.Listener.Close()
	hs.Listener = ln
	control.HTTPTestServer = hs
	hs.Start()
	t.Cleanup(hs.CloseClientConnections)
	return control
}
