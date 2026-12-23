package mesh

import (
	"net/http/httptest"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// A person signs in with the link, now or some time later.
func TestSigningInWithTheLink(t *testing.T) {
	netns.SetEnabled(false)
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), RequireAuth: true,
		DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: "example.ts.net", Logf: logger.Discard}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.CloseClientConnections)
	t.Setenv("WORKMATE_CONTROL_URL", control.HTTPTestServer.URL)
	links := make(chan string, 10)
	n, err := Start(t.Context(), t.TempDir(), "workmate", func(url string) { links <- url })
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	link := <-links
	time.Sleep(3 * time.Second)
	if !control.CompleteAuth(link) {
		t.Fatal("the network does not know the link ", link)
	}
	for range 200 {
		if n.HostOK("workmate") && n.Login() == "" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("not on the network; links left: %d, now %q", len(links), n.Login())
}
