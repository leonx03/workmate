// Package cards shows what is in the cards that come with Workmate, so that a person sees the
// site and all requests of a service before they say yes. The keeper reads the same files by
// itself: what this package says changes nothing of what it does.
package cards

import (
	"embed"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

//go:embed *.json
var files embed.FS

// The method of each request, as the keeper has it: see cards.go there.
var methods = []struct{ does, method string }{
	{"list", http.MethodGet}, {"rights", http.MethodGet}, {"make", http.MethodPost}, {"try", http.MethodGet}, {"revoke", http.MethodDelete},
}

// Services gives all cards, by their names.
func Services() (all []wire.KeyService) {
	list, _ := files.ReadDir(".")
	for _, f := range list {
		b, _ := files.ReadFile(f.Name())
		s := wire.KeyService{Card: strings.TrimSuffix(f.Name(), ".json")}
		var requests map[string]json.RawMessage
		if json.Unmarshal(b, &s) != nil || json.Unmarshal(b, &requests) != nil {
			continue
		}
		for _, m := range methods {
			var q struct{ Path string }
			if json.Unmarshal(requests[m.does], &q) == nil && q.Path != "" {
				s.Requests = append(s.Requests, wire.KeyRequest{Does: m.does, Method: m.method, Path: q.Path})
			}
		}
		all = append(all, s)
	}
	return all
}
