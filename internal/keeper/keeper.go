// Package keeper is a small program that changes one key at a service and then ends. It is
// the only part of Workmate that has the key: not the model, the app, the server or the page.
//
// The order of the steps is in steps.go, and no order from outside changes it. The keeper
// connects only to the site of a card, see reach.go. It writes nothing to disk and has no
// log. What it says is in the package talk: a step, a fixed reason, and the names, dates and
// numbers of keys. An error of a service or a vault can have a key in it, so none is ever
// passed on: it only decides which reason is given.
//
// While it has the only copy of a new key it does not end, also not if the app is gone.
package keeper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
)

// What a service or a vault gives back as an error, itself or wrapped. Any other error is
// also fine, and means that nobody knows whether something was done.
var (
	// ErrRefuses: it surely did nothing, because this key or sign-in may not. For Try: the
	// service does not take the key.
	ErrRefuses = errors.New("refused")
	// ErrTooMany: the service surely made no key, because there are too many.
	ErrTooMany = errors.New("too many keys")
	// ErrAway: it cannot be reached. An error of the network itself counts as this too.
	ErrAway = errors.New("out of reach")
)

// A Vault is a password manager. The keeper asks it only for items that it made itself, and
// for the ones that the task names.
type Vault interface {
	// Store makes a new item, also if there is one with that name, and gives what Read takes.
	Store(ctx context.Context, name string, value talk.Secret) (item string, err error)
	// Find gives all items with exactly this name that are not archived.
	Find(ctx context.Context, name string) (items []string, err error)
	Read(ctx context.Context, item string) (talk.Secret, error)
	Archive(ctx context.Context, item string) error
	// Remove takes away a made-up value, for good.
	Remove(ctx context.Context, item string) error
}

// A Service makes and revokes keys, with a manager key.
type Service interface {
	// List gives all keys, or an error: never a part of them.
	List(ctx context.Context, manager talk.Secret) ([]talk.Key, error)
	// Make makes one key with this name and the rights of the old one. It asks once.
	Make(ctx context.Context, manager talk.Secret, name string, old talk.Key) (number string, value talk.Secret, err error)
	// Try does a request that changes nothing.
	Try(ctx context.Context, key talk.Secret) error
	Revoke(ctx context.Context, manager talk.Secret, number string) error
}

// A Card is a service with its site. Its Service has only this client to go out with.
type Card struct {
	Site string // https:// and a name
	Hand bool   // only a person can make and revoke keys there. Then only Try is used
	Open func(*http.Client) Service
}

// These are filled by the files of the vaults and the cards.
var (
	vaults = map[string]func(ctx context.Context, name string, token talk.Secret) (Vault, error){}
	cards  = map[string]Card{}
)

// How long things may take. Only the tests change them.
var (
	limit    = 30 * time.Second // one request
	patience = time.Hour        // an answer of a person or a thread
	writing  = time.Minute      // the app, to write something down
	pause    = 2 * time.Second  // between two tries
	retry    = time.Minute      // the same, while it holds a key and the app is gone
	behind   = time.Hour        // a list of a service, at most, after a key was made
)

// Main is the whole program. It takes no arguments, because others can see those. The app
// starts it without GOTRACEBACK, because that can make the system keep its memory.
func Main(args []string, in io.Reader, out io.Writer) int {
	log.SetOutput(io.Discard) // the network library has a log
	if len(args) > 0 || os.Getenv("GOTRACEBACK") != "" || noCrashReport() != nil {
		return 1
	}
	// It ends by itself, and an app that is gone may not end it halfway.
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	k := &keeper{out: out, in: orders(in)}
	if !k.begin() {
		return 1
	}
	k.finish(k.work())
	return 0
}

const mostOrder = 1 << 20

// orders reads what the app says. It is closed when the app is gone.
func orders(in io.Reader) <-chan talk.Order {
	c := make(chan talk.Order, 16)
	go func() {
		defer close(c)
		lines := bufio.NewScanner(in)
		lines.Buffer(nil, mostOrder)
		for lines.Scan() {
			var o talk.Order
			if json.Unmarshal(lines.Bytes(), &o) != nil {
				o = talk.Order{} // which is refused
			}
			c <- o
		}
	}()
	return c
}

type keeper struct {
	out io.Writer
	in  <-chan talk.Order
	n   int // of the last Say

	gone    bool // the app
	stopped bool
	asked   []laid.Ask

	task    talk.Task
	vault   Vault
	service Service
	secrets []talk.Secret // all that it had, to look for in what it says

	manager talk.Secret
	keys    []talk.Key // the last list
	value   talk.Secret
	item    string // where value surely is
	made    string // the number of the key that this very keeper made
	seen    bool   // a list had the new key
	rolled  bool   // the service gave the old key another value, instead of making one
	note    talk.Note
	left    bool
}

// begin waits for a task that is right.
func (k *keeper) begin() bool {
	for {
		o, open := <-k.in
		switch {
		case !open || o.Do == talk.Stop:
			return false
		case o.Do == talk.Start && o.Task != nil && k.take(*o.Task):
			return true
		}
		k.say(talk.Say{Say: talk.Refused})
	}
}

// take looks whether a task is complete and has nothing that does not belong in it.
func (k *keeper) take(t talk.Task) bool {
	card, known := cards[t.Card]
	one := func(s talk.Source) bool { return (s.Item == "") != s.Typed.IsZero() }
	manager := one(t.Manager) && !card.Hand || t.Manager.IsZero() && card.Hand
	ok := vaults[t.Vault.Kind] != nil && !t.Vault.Token.IsZero()
	switch t.Do {
	case talk.Try:
		ok = ok && t.Card == "" && t.Manager.IsZero()
	case talk.Change:
		ok = ok && known && manager && t.Made.IsZero() != card.Hand
	case talk.Mend:
		ok = ok && rightNote(t.Note) && t.Note.Step <= 6 && (known || t.Card == "" && t.Note.Step == 1) && (manager || t.Manager.IsZero())
		ok = ok && (t.Note.Step < 3 || card.Hand || !t.Note.Asked.IsZero())
	case talk.Revoke:
		ok = ok && known && rightNote(t.Note) && manager
		if card.Hand {
			ok = ok && t.Yes == nil && (one(t.Old) || t.Old.IsZero())
		} else {
			ok = ok && t.Old.IsZero() && t.Yes != nil && t.Yes.Number != "" && t.Yes.Number == t.Note.Old.Number && t.Yes.Number != t.Note.New
		}
	default:
		return false
	}
	ok = ok && (t.Do == talk.Change || t.Made.IsZero() && t.Which == "")
	ok = ok && (t.Do == talk.Revoke || t.Yes == nil && t.Old.IsZero())
	ok = ok && (t.Do == talk.Mend || t.Do == talk.Revoke || t.Note == nil)
	if !ok {
		return false
	}
	if known {
		client, err := reach(card.Site)
		if err != nil {
			return false
		}
		k.service = card.Open(client)
	}
	k.task = t
	k.hide(t.Vault.Token, t.Manager.Typed, t.Made, t.Old.Typed)
	return true
}

func (k *keeper) hide(secrets ...talk.Secret) {
	for _, s := range secrets {
		if !s.IsZero() {
			k.secrets = append(k.secrets, s)
		}
	}
}

const mostText = 200

// clean is for a text of a service: a name, a date or a number. It is empty if there is a
// key in it, and never long.
func (k *keeper) clean(text string) string {
	for _, s := range k.secrets {
		if strings.Contains(text, s.Reveal()) {
			return ""
		}
	}
	if r := []rune(text); len(r) > mostText {
		return string(r[:mostText])
	}
	return text
}

// say tells the app something. If the app is gone it says nothing: what nobody reads would
// stop the keeper halfway.
func (k *keeper) say(s talk.Say) int {
	k.n++
	s.N = k.n
	line, err := json.Marshal(s)
	if err == nil && !k.gone {
		k.out.Write(append(line, '\n'))
	}
	return s.N
}

func (k *keeper) step(n int) { k.say(talk.Say{Say: talk.Step, Step: n}) }

// wait gives the answer to one thing that was said, or why there is none. What is not an
// answer to that is refused. Without a time it waits for ever.
func (k *keeper) wait(n int, most time.Duration, fits func(talk.Order) bool) (talk.Order, talk.Reason) {
	var over <-chan time.Time
	if most > 0 {
		t := time.NewTimer(most)
		defer t.Stop()
		over = t.C
	}
	for !k.gone {
		select {
		case o, open := <-k.in:
			switch {
			case !open:
				k.gone = true
			case o.Do == talk.Stop:
				k.stopped = true
				return talk.Order{}, talk.Stopped
			case o.To == n && fits(o):
				return o, ""
			default:
				k.say(talk.Say{Say: talk.Refused})
			}
		case <-over:
			return talk.Order{}, talk.NoAnswer
		}
	}
	return talk.Order{}, talk.AppGone
}

// about lets the app write down what is going to change. Without its Go the step may not be
// done, except to bring a new key to safety: an earlier note names that one already.
func (k *keeper) about(step int) talk.Reason {
	saving := k.has() && step != 8
	if k.stopped && !saving {
		return talk.Stopped
	}
	k.note.Step = step
	note := k.note
	n := k.say(talk.Say{Say: talk.About, Step: step, Note: &note})
	for {
		_, why := k.wait(n, writing, func(o talk.Order) bool { return o.Do == talk.Go })
		if why != talk.Stopped || !saving {
			return why
		}
	}
}

// has says whether there is a new key that has to be brought to safety or taken back.
func (k *keeper) has() bool { return !k.value.IsZero() }

// ask gives why it does not go on, and waits for an answer. At most two questions can be
// asked for a task. After that, or after a stop, there is no answer and why stays.
func (k *keeper) ask(step int, why talk.Reason, keys []talk.Key, fits func(talk.Order) bool) (talk.Order, talk.Reason) {
	a := questions[why]
	if k.stopped || k.gone || laid.MayAsk(k.asked, a) != nil {
		return talk.Order{}, why
	}
	k.asked = append(k.asked, a)
	n := k.say(talk.Say{Say: talk.Ask, Step: step, Ask: a, Why: why, Keys: keys})
	return k.wait(n, patience, fits)
}

// again asks, and gives nothing if the step may be tried once more.
func (k *keeper) again(step int, why talk.Reason) talk.Reason {
	_, no := k.ask(step, why, nil, isAgain)
	return no
}

func isAgain(o talk.Order) bool { return o.Do == talk.Again }

// hold waits for a person while the keeper has the only copy of a new key. A stop does not
// end it, and neither does time. It is false if the person throws the key away.
func (k *keeper) hold(step int, why talk.Reason) bool {
	a := questions[why]
	if laid.MayAsk(k.asked, a) == nil {
		k.asked = append(k.asked, a)
	} else {
		a = 0
	}
	n := k.say(talk.Say{Say: talk.Ask, Step: step, Ask: a, Why: why, Holds: true})
	for {
		o, no := k.wait(n, 0, func(o talk.Order) bool { return o.Do == talk.Again || o.Do == talk.Drop })
		switch no {
		case "":
			return o.Do == talk.Again
		case talk.AppGone:
			time.Sleep(retry)
			return true
		}
	}
}

// questions says which of the eight belongs to a reason. The others have none.
var questions = map[talk.Reason]laid.Ask{
	talk.WhichKey:       laid.WhichKey,
	talk.NoKeyFits:      laid.NoKeyFits,
	talk.ServiceRefuses: laid.ServiceRefuses,
	talk.TooManyKeys:    laid.TooManyKeys,
	talk.NewKeyFails:    laid.NewKeyFails,
	talk.VaultAway:      laid.NoVault,
	talk.VaultRefuses:   laid.VaultRefuses,
	talk.OtherStep:      laid.OtherStep,
}

func (k *keeper) finish(end laid.End, why talk.Reason) {
	s := talk.Say{Say: talk.End, End: end, Why: why, Left: k.left}
	if k.note.Name != "" {
		s.Note = &k.note
	}
	k.say(s)
}
