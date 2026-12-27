// Package madeup gives tests a private network that does not exist.
package madeup

import (
	"net"
	"net/http/httptest"
	"os"
	"runtime"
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
	if !may(runtime.GOOS, os.Getenv(Setting)) {
		t.Skipf("it listens on all addresses, and then the firewall of Windows asks for permission. GitHub runs it. To run it here: %s=1", Setting)
	}
}

func may(system, setting string) bool { return system != "windows" || setting == "1" }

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
