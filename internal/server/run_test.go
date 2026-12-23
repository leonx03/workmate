package server

import (
	"net/http"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A phone may start a model, a computer with agents may not: an agent there
// could do it with the sign-in of the app.
func TestRunServer(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	n.join("phone", "")
	id := ""
	for _, d := range n.srv.Devices() {
		if d.Computer {
			id = d.ID
		}
	}
	n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a", Kind: wire.Own, Runs: wire.RunsOff}, {ID: "b", Kind: wire.Own}}})
	on := map[string]bool{"on": true}
	for _, x := range []struct {
		peer, key, account string
		want               int
	}{{"phone", "", "a", http.StatusNoContent}, {"phone", "", "b", http.StatusBadRequest}, {"phone", "", "z", http.StatusBadRequest}, {"pc", "key", "a", http.StatusForbidden}, {"pc", "", "a", http.StatusForbidden}} {
		if got := n.do(x.peer, x.key, "POST", "/api/computers/"+id+"/accounts/"+x.account+"/run", on); got != x.want {
			t.Errorf("%+v got %d", x, got)
		}
	}
}
