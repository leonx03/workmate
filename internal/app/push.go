package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// mayPush says whether a session may send its work out, as the folder says now.
func (a *App) mayPush(w work) string {
	if w.guest() { // the folder that a command pushes from has the say, and where it runs
		return wire.Yes
	}
	list := a.Config().Folders
	if may(list, w) != nil || rights.Local(list, w.Folder) {
		return wire.No
	}
	r := rights.Of(rights.Around(list, w.Folder), w.Account)
	return rights.Least(r.Push, rights.Least(r.Write, wire.Yes))
}

// whyPushes says why sending work out from a folder asks. That can be a clone,
// which follows the folder that it is linked to.
func (a *App) whyPushes(w work, from string) string {
	list := a.Config().Folders
	if f := rights.Around(list, from); a.mayPush(w) == wire.Yes && f != nil {
		return a.whyInto(w, f)
	}
	if f := rights.Around(list, w.Folder); f != nil && rights.Of(f, w.Account).Push == wire.Yes {
		return a.whyAsks(w, wire.Write) // pushing never gets more than that
	}
	return a.whyAsks(w, wire.Push)
}

// push sends the branch of a session to where its repository came from. The
// app does that itself, so the sign-in never reaches the agent.
func (a *App) push(session string, w work, input json.RawMessage) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), copyTime)
	defer cancel()
	p, err := a.pushFrom(ctx, session, w, input)
	if err != nil {
		return err.Error(), false
	}
	if p.level() == wire.No {
		return "Pushing is not allowed in this folder.", false
	}
	if p.branch == "" || !git.HasBranch(ctx, p.folder, p.branch) {
		return "There are no commits of this session to push.", false
	}
	commit, err := git.Commit(ctx, p.folder, "refs/heads/"+p.branch)
	if err != nil {
		return err.Error(), false
	}
	if commit == p.start {
		return "There are no commits of this session to push.", false
	}
	_, _, origin := git.About(ctx, p.folder)
	if origin == "" {
		return "This repository has no origin to push to.", false
	}
	if p.level() == wire.Asks && !a.auto(a.works.get(session)) {
		if err := a.question(session, wire.Event{Tool: "Push", Text: p.branch, At: time.Now().UnixMilli(), Why: a.whyPushes(w, p.folder),
			Detail: "branch: " + p.branch + "\ncommit: " + commit + "\nto: " + origin}, "The user did not approve this push."); err != nil {
			return err.Error(), false
		}
	}
	if now, err := git.Commit(ctx, p.folder, "refs/heads/"+p.branch); err != nil || now != commit || p.level() == wire.No {
		return "This changed in the meantime. Try again.", false
	}
	out, err := git.Push(ctx, p.folder, p.branch, a.opt.GitHub.SignIn(ctx))
	if err != nil {
		return err.Error(), false
	}
	return "Pushed " + p.branch + ".\n" + out, true
}
