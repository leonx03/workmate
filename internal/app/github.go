package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/wire"
)

// gitHub answers what a command in the sandbox asks of GitHub. The app does it
// with the sign-in of this computer, so that never gets into the sandbox. It
// goes by the right to push, and only for the repositories of the folder.
func (a *App) gitHub(session string, w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, text string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"message": "Workmate: " + text})
	}
	x := a.works.get(session)
	if a.mayPush(x) == wire.No {
		refuse(http.StatusForbidden, "this folder does not allow to push, and so not to use GitHub")
		return
	}
	q, err := github.Read(r)
	if err != nil {
		refuse(http.StatusForbidden, err.Error())
		return
	}
	// Those of the linked folder, not of the copy: an agent can change that one.
	repos, err := git.GitHub(r.Context(), x.Folder)
	if err != nil || !slices.ContainsFunc(repos, func(n string) bool { return strings.EqualFold(n, q.Repo) }) {
		refuse(http.StatusForbidden, q.Repo+" is not a repository of this folder")
		return
	}
	if !q.Reads {
		if (q.Speaks || a.mayPush(x) != wire.Yes) && !a.opt.Agent.Ask(session, wire.Event{Tool: "GitHub", Text: q.Does, Detail: q.Text(), At: time.Now().UnixMilli()}) {
			refuse(http.StatusForbidden, "the user did not approve this")
			return
		}
		if a.mayPush(x) == wire.No {
			refuse(http.StatusForbidden, "this changed in the meantime")
			return
		}
	}
	made, err := a.opt.GitHub.Send(w, r, q)
	if err != nil {
		refuse(http.StatusBadGateway, err.Error())
		return
	}
	a.works.madeAt(session, made)
}
