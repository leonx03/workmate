package mesh

import (
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/madeup"
)

// A person signs in with the link, now or some time later.
func TestSigningInWithTheLink(t *testing.T) {
	control := madeup.Network(t, "127.0.0.1", true)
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
