package agent

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A folder can be kept for some models. Which model may work there is for the app: it
// gives the full name of one that may, with Job.Only. Here the agent is held to that one
// name, as far as its own settings do that, and stopped if it says that another one
// answers. That is no wall: what it asks its provider goes out by itself.

// onlyEnv keeps Claude Code to the one model of a job, also for its helpers and for small
// work beside the conversation. Codex has no helpers here, and an own model has the same
// for all its work already; see ownModel. The names are from
// https://code.claude.com/docs/en/env-vars, 2026-12-28.
func onlyEnv(j Job) []string {
	if !j.Only || j.Account.Kind != wire.Claude {
		return nil
	}
	return []string{
		"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + j.Model, // titles, and reading web pages
		// Together with CLAUDE_CODE_SUBAGENT_MODEL_FORCE. Without a name the helper that
		// explores takes an Opus in a session with Fable.
		"CLAUDE_CODE_SUBAGENT_MODEL=" + j.Model,
		"CLAUDE_CODE_WEB_SEARCH_MODEL=inherit",
		"CLAUDE_CODE_DISABLE_MODEL_ACCESS_FALLBACK=1", // when the account may not use the model
		"CLAUDE_CODE_DISABLE_LEGACY_MODEL_REMAP=1",    // a newer one in the place of an old one
		"CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1",
	}
}

// changesModel reports whether a variable of the computer gives a name another model than
// Workmate looked up, or lets small work go to another one. Those never come along.
func changesModel(name string) bool {
	return name == "ANTHROPIC_SMALL_FAST_MODEL" || strings.HasPrefix(name, "ANTHROPIC_DEFAULT_") && strings.HasSuffix(name, "_MODEL")
}

// errUnlike gives a message back that waited for the turn before it. It comes again, and
// then a new agent gets it.
var errUnlike = errors.New("this needs a new agent, for its model or its tools; send it again")

// unlike reports whether a job cannot go to this agent: it is held to another model, or
// the job wants an agent that is held to one.
func (r *run) unlike(j *Job) bool {
	return j.Only && !r.only || r.only && r.model != j.Model || j.Anew || j.Tooled && !r.hasTools(r.host, j.Tools)
}

// otherwise ends the agent if it says that it answers with another model than the only
// one that it may use. The caller does not hold the lock.
func (r *run) otherwise(model string) bool {
	if !r.only || model == "" || model[0] == '<' || sameModel(r.account.Kind, r.model, model) { // <synthetic> are words of Claude Code itself
		return false
	}
	r.wrong = true
	r.stop(fmt.Sprintf("This folder is kept for some models. The agent had to work with %s and answered with %s, so Workmate stopped it.", r.model, word(model)))
	return true
}

// variant is what a provider can leave out of a name or add to it: a date, and the size of
// the conversation, such as [1m].
var variant = regexp.MustCompile(`(-\d{8})?(\[[^\[\]]*\])?$`)

// sameModel compares two full names. That of an own model is what its server calls it, so
// there each difference counts.
func sameModel(kind, a, b string) bool {
	if kind != wire.Own {
		a, b = variant.ReplaceAllString(a, ""), variant.ReplaceAllString(b, "")
	}
	return a == b
}

// others gives the models of a result that worked since the one before and are not the
// one of the session. A conversation that goes on also counts those of earlier turns, and
// after a restart it is not known how much that was: then its Name tells them apart.
func (c *claude) others(now map[string]tally) (names []string) {
	for _, name := range slices.Sorted(maps.Keys(now)) {
		worked := now[name] != c.each[name] && (c.each != nil || now[name].Name != "")
		if worked && !sameModel(c.r.account.Kind, c.r.model, name) {
			names = append(names, name)
		}
	}
	return names
}
