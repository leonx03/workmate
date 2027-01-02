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

const (
	whySpeaks = "Others at GitHub see this as if you did it, or it cannot be undone"
	whyMain   = "This deletes the main branch"
	whyMaybe  = "This can delete the main branch: git did not say which one that is"
)

// endsMain says why a request that deletes a branch asks: it is the main branch of
// a repository of the session, as origin says it or a remote that leads to the
// repository of the request, or git did not say which one that is. It is nothing for
// any other request.
func (a *App) endsMain(r *http.Request, w work) (why string) {
	repo, branch, ok := strings.Cut(r.URL.Path, "/git/refs/heads/")
	if !ok || r.Method != http.MethodDelete {
		return ""
	}
	repo = strings.TrimPrefix(repo, "/repos/")
	dirs := []string{w.Folder}
	for _, x := range w.Copies {
		dirs = append(dirs, x.Clone)
	}
	for i, dir := range dirs {
		names, err := git.MainOf(r.Context(), dir, "origin")
		// The folder of a session with clones does not have to be a repository. Then
		// it says nothing about other branches, but the usual names still count.
		if err != nil && i == 0 && len(w.Copies) > 0 && git.Outside(r.Context(), dir) {
			names, err = []string{"main", "master"}, nil
		} else if remotes, err2 := git.RemotesTo(r.Context(), dir, repo); err2 != nil {
			why = whyMaybe
		} else {
			for _, x := range remotes { // each can have a main branch of its own
				if x == "origin" {
					continue
				}
				more, err := git.MainAt(r.Context(), dir, x)
				if names = append(names, more...); err != nil {
					why = whyMaybe
				}
			}
		}
		if slices.ContainsFunc(names, func(m string) bool { return strings.EqualFold(m, branch) }) {
			return whyMain
		}
		if err != nil {
			why = whyMaybe
		}
	}
	return why
}

// goesAtGitHub reports whether what a command in the sandbox asks of GitHub goes on without a question.
// From is the folder with the repository. Main is for what ends on the main branch, and speaks for what
// others read in the name of a person. What a person approved counts, and auto mode as for pushing.
func (a *App) goesAtGitHub(w work, from string, level func() string, main, speaks bool, ks []string) bool {
	goes := !main && level() == wire.Yes && a.mode() == wire.ModeAuto && a.auto(w)
	return goes || !speaks && level() == wire.Yes || a.approved(w, ks, a.auto(w) && !a.pushAsks(w, from, level()))
}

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
	if err := a.settleOpened(r.Context(), x.places()...); err != nil {
		refuse(http.StatusForbidden, err.Error())
		return
	}
	level, found := a.atGitHub(r.Context(), x, q.Repo)
	if !found {
		refuse(http.StatusForbidden, q.Repo+" is not a repository of this folder")
		return
	}
	if level() == wire.No {
		refuse(http.StatusForbidden, "this session may not push to "+q.Repo+", and so not use it on GitHub")
		return
	}
	if q.Vague && a.anyOnly(x.places()...) {
		refuse(http.StatusForbidden, "this folder is only linked to one repository, and this does not say in which repository the other issue is")
		return
	}
	if !q.Reads {
		x, main := a.works.get(session), a.endsMain(r, x)
		why, from := whySpeaks, x.Folder
		for _, c := range x.Copies {
			if strings.EqualFold(c.Repo, q.Repo) {
				from = c.Clone
			}
		}
		if main != "" {
			why = main
		} else if level() != wire.Yes {
			why = a.whyPushes(x, from)
		}
		if !a.goesAtGitHub(x, from, level, main != "", q.Speaks, q.Kinds) {
			got := a.opt.Agent.AskWithin(session, wire.Event{Tool: "GitHub", Text: q.Does, Detail: q.Text(), Kinds: q.Kinds, Why: why, At: time.Now().UnixMilli()})
			if got.Nobody {
				refuse(http.StatusForbidden, wire.NobodyText)
				return
			} else if !got.OK {
				refuse(http.StatusForbidden, "the user did not approve this")
				return
			}
		}
		if level() == wire.No {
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
