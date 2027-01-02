package app

import (
	"reflect"
	"testing"
)

// Another app can go on with a session while its agent runs on; see internal/agent/state.go.
// This says of each field of the app what happens with it then. A field without a place
// would be forgotten, so it is a mistake.
const (
	isStored = "stored"           // with the session
	isAgain  = "made again"       // or read from the disk, or fetched
	isEmpty  = "empty when quiet" // so a session cannot be handed on while it holds something of it
)

var statePlaces = map[string]string{
	"taken": isStored, // of that session, or a command that the server sends again would be carried out twice

	"held": isEmpty, "asks": isEmpty, // of messages whose turn did not begin
	"sends": isEmpty, "fars": isEmpty, "desks": isEmpty, // work of Workmate itself; the desktop is asked for again

	"opt": isAgain, "outbox": isAgain, "cfg": isAgain, "works": isAgain, "journal": isAgain, "files": isAgain, "clicks": isAgain, "halts": isAgain, "runs": isAgain, "homes": isAgain, "tries": isAgain, "temps": isAgain, // on disk
	"answering": isAgain, "mu": isAgain, "toldMu": isAgain, "setup": isAgain, "cuts": isAgain, "choice": isAgain, "telling": isAgain, "widths": isAgain, "look": isAgain, "relink": isAgain, "line": isAgain, "patience": isAgain,

	"addrsAt":   isAgain,                       // each app says its own addresses with its hello
	"toolRules": isAgain, "toolLists": isAgain, // from the server
	"toolsTold": isAgain, "tellingTools": isAgain, // each app tells its own half anew with a new line
	"toolSigns": isAgain, // a sign-in that is open ends with the app, and a person begins again
	"toolCards": isAgain, // an open card ends with its app, as each step of Workmate itself, and the agent asks again
	"yesHere":   isAgain, // on disk; a yes for one session is in work.json
	"wideThere": isAgain, // the server says it with each new line. The yes itself is in desks
	"gave":      isAgain, // it is about one line, and the next app has its own: what was given back is not in taken, so the server sends all of it there
	"lookUp":    isAgain, // only a test has one
	"diskOf":    isAgain, // the same
	"brought":   isAgain, // the same
	"through":   isAgain, // the switch is on disk
	"vaults":    isAgain, // the sign-ins are on disk, and whether a session works directly is asked of the session
	"keys":      isAgain, // on disk; its keeper goes on by itself, and the next app sees that

	"link": isAgain, "down": isAgain, "problem": isAgain, "usage": isAgain, "stale": isAgain, "vpn": isAgain, "repos": isAgain, "missing": isAgain, "aims": isAgain, "memory": isAgain, "newest": isAgain, "laid": isAgain,
	"lives": isAgain, "boxes": isAgain, "lands": isAgain, "admins": isAgain,
	"comes":  isAgain, // on disk, and there is no session yet; the server says again what to do
	"moves":  isAgain, // on disk, and no session is handed on in it: its agent is gone, and nothing begins there
	"hears":  isAgain, // until the turn ended well the disk says that nothing was told, so the agent gets all of its notes once more
	"drives": isAgain, // each app measures them itself, and says it with its hello. How low they were before does not go along
	"missed": isAgain, // the page knows it from the steps
	"behind": isAgain, // the server says again what is not on disk, and nothing begins before that where it held a folder
	"update": isAgain, // but not while its inside has a message for the session; what was cut off is on disk
	// The switch and what is ready are on disk. The next app looks anew, and nothing of a session is in it.
	"releases": isAgain,

	"yeses":   isAgain, // on disk; each way asks for its own
	"threads": isAgain, // these are no sessions and are never handed on: they close with the app, and what stays of them is in Docker
	"ends":    isAgain, // on disk is which of those rest or have to go. What they said and the server does not have is lost on purpose, and an update waits for it
	"outs":    isAgain, // of private threads only. A person looks once more before they take something out
	"sites":   isAgain, // of private threads only, and in memory on purpose: with another app each site is shut
	"adding":  isAgain, // a message whose files still come in did not reach the agent; what a gone app left half goes at the next start
	"orders":  isAgain, // no session asks for anything in it. What did not begin yet is lost, and the server hears that when it asks
}

func TestEveryFieldOfTheAppHasAPlace(t *testing.T) {
	typ := reflect.TypeFor[App]()
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; statePlaces[name] == "" {
			t.Errorf("App.%s: what happens with it when another app goes on with a session? Say so in statePlaces and in the plan", name)
		}
	}
	for name := range statePlaces {
		if _, there := typ.FieldByName(name); !there {
			t.Errorf("App has no field %s any more", name)
		}
	}
}
