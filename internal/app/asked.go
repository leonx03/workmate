package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// askedAgain gives what was asked of a session, for its agent after a summary; see
// agent.Host.GiveBack. The server makes the text from the steps, so first it has to have them all:
// the message that the agent is at work on can be one of the last. An older server gives nothing.
func (a *App) askedAgain(ctx context.Context, session string) (agent.Again, error) {
	if err := a.outbox.reaches(ctx); err != nil {
		return agent.Again{}, err
	}
	w := a.works.get(session)
	b, err := json.Marshal(wire.AskAgain{Session: session, Account: w.Account, Model: w.Model})
	if err != nil {
		return agent.Again{}, err
	}
	r, err := a.request(ctx, http.MethodPost, "/api/app/asked", bytes.NewReader(b))
	if err != nil {
		return agent.Again{}, err
	}
	resp, err := a.client().Do(r)
	if ctx.Err() != nil {
		return agent.Again{}, ctx.Err()
	} else if err != nil {
		return agent.Again{}, a.noServer()
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed: // it does not know this
		return agent.Again{}, nil
	default:
		return agent.Again{}, errors.New("the server did not give it")
	}
	var got wire.Again
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return agent.Again{}, cmp.Or(ctx.Err(), errors.New("the server gave no whole answer"))
	}
	at := ""
	if got.Files && len(w.Added) > 0 {
		if at = boxShared; w.Place == wire.Direct {
			at, _ = takenAt(w.Folder, session) // without it the agent still has their names
		}
	}
	return *a.withFiles(got, at), nil
}

// withFiles says in that text where the files are that came with those messages, if there is room.
func (a *App) withFiles(x wire.Again, folder string) *agent.Again {
	if more := "\n\n" + agent.EarlierFiles(folder); x.Files && folder != "" && utf8.RuneCountInString(x.Text+more) <= wire.MostAgain {
		x.Text += more
	}
	return &agent.Again{Text: x.Text, More: x.More, From: x.From}
}
