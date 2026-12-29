// Package talk is what the app and the keeper say to each other: a line of JSON each time,
// over the input and output of the keeper. It is apart from the keeper, so that the app can
// use it without the libraries of the vaults, which do not fit in the app.
//
// Keys only go one way. An Order can have one, and nothing in a Say can.
package talk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/leonx03/workmate/internal/laid"
)

// A Secret is a key, or the sign-in to a vault. However it is printed, it does not show.
// Only JSON has it, because that is how it gets to the keeper, and Reveal.
type Secret struct {
	// Behind a pointer, because fmt does not ask a field without a capital how to print it.
	value *string
}

func NewSecret(value string) Secret { return Secret{&value} }

func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

func (s Secret) IsZero() bool                 { return s.Reveal() == "" }
func (s Secret) Is(other Secret) bool         { return !s.IsZero() && s.Reveal() == other.Reveal() }
func (s Secret) Format(f fmt.State, _ rune)   { io.WriteString(f, "(secret)") }
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal(s.Reveal()) }

func (s *Secret) UnmarshalJSON(b []byte) error {
	var value string
	if json.Unmarshal(b, &value) != nil {
		return errors.New("a secret has to be text") // the error of json could show it
	}
	*s = NewSecret(value)
	return nil
}

// What the app can say.
const (
	Start = "start" // first of all, with a Task
	Go    = "go"    // the answer to About: it is written down
	Pick  = "pick"  // the answer to Keys, or to an Ask that shows keys: the Number of one
	Again = "again" // the answer to Ask: try that step once more, or look again whether the old key is gone
	Drop  = "drop"  // the answer to an Ask that Holds, and only from a person: throw the new key away
	Stop  = "stop"  // at any time. While the keeper has the only copy of a new key, it does not end
)

type Order struct {
	Do     string `json:"do"`
	To     int    `json:"to,omitempty"` // the N of what it answers; not with Start and Stop
	Number string `json:"number,omitempty"`
	Task   *Task  `json:"task,omitempty"`
}

// What a Task can be.
const (
	Try    = "try"    // only step 1: does the vault work?
	Change = "change" // steps 1 to 7. It cannot revoke the old key
	Mend   = "mend"   // after a keeper that did not say End, or said that something is Left, and only once that one ended
	Revoke = "revoke" // step 8, after the yes of a person, and only if the change before it ended with a new key that is ready. Also if one before it did not say End
)

type Task struct {
	Do    string `json:"do"`
	Vault Vault  `json:"vault"`
	Card  string `json:"card,omitempty"` // the service

	Manager Source `json:"manager,omitzero"` // the key that may make keys. Mend can do a part without it
	Which   string `json:"which,omitempty"`  // Change: the number or the name of the old key, if that is known
	Made    Secret `json:"made,omitzero"`    // Change, where only a person can make keys: the new key
	Old     Source `json:"old,omitzero"`     // Revoke, there: the old key, to see that it is gone

	Note *Note `json:"note,omitempty"` // Mend and Revoke: the last one that the keeper gave
	Yes  *Key  `json:"yes,omitempty"`  // Revoke: the old key, exactly as the person saw it who said yes
}

// A Vault is a password manager and the sign-in to it. That may reach the vaults that are
// named here and no other.
type Vault struct {
	Kind  string `json:"kind"`
	Name  string `json:"name,omitempty"`  // where the new keys go
	Reads string `json:"reads,omitempty"` // a second one, if there is one: from there keys are only read
	Token Secret `json:"token"`
}

// A Source is where a key comes from: an item in the vault, or typed by a person.
type Source struct {
	Item  string `json:"item,omitempty"`
	Typed Secret `json:"typed,omitzero"`
}

func (s Source) IsZero() bool { return s.Item == "" && s.Typed.IsZero() }

// A Key is what a service tells about a key: never the key itself.
type Key struct {
	Number string `json:"number"`
	Name   string `json:"name,omitempty"`
	Made   string `json:"made,omitempty"`
	Used   string `json:"used,omitempty"`

	Off bool `json:"off,omitempty"` // the service does not show it as switched on
	Own bool `json:"own,omitempty"` // it is the manager key itself, so it cannot be picked
}

// A Note is what may be there after a crash. The app writes it down before it says Go, and
// gives it back as it is.
type Note struct {
	Step int    `json:"step"`
	Name string `json:"name"`          // of the new key at the service and of its item. Only this task has it
	Old  Key    `json:"old,omitzero"`  // the key to replace
	New  string `json:"new,omitempty"` // the number of the new key, once it is known

	Asked time.Time `json:"asked,omitzero"` // when step 3 began. A list of the service can be behind

	// The service gave the old key another value, instead of making a second key. Then the item
	// of this task has the only value that can still work, and nothing takes it away.
	Rolled bool `json:"rolled,omitempty"`

	// The new key has to go: a person threw it away, or it did not work. Mending only takes it
	// back, also if it works by then.
	Back bool `json:"back,omitempty"`
}

// What the keeper can say.
const (
	Step    = "step"    // it is at Step
	About   = "about"   // it is about to change something: write down Note, then Go
	Keys    = "keys"    // which one is it? Then Pick
	Ask     = "ask"     // Why it does not go on, and which question that is, if one may still be asked
	Refused = "refused" // the last order did not fit. Nothing was done with it
	End     = "end"     // the last thing that it says
)

type Say struct {
	N     int      `json:"n"`
	Say   string   `json:"say"`
	Step  int      `json:"step,omitempty"`
	Note  *Note    `json:"note,omitempty"` // About and End
	Keys  []Key    `json:"keys,omitempty"`
	Ask   laid.Ask `json:"ask,omitempty"`
	Holds bool     `json:"holds,omitempty"` // it has the only copy of a new key, and waits for a person
	Why   Reason   `json:"why,omitempty"`
	End   laid.End `json:"end,omitempty"` // of Try it is AtWork if the vault works: no key was changed

	// Left: something of Note may still be there. That stays so, also over a Revoke that ends
	// without it, until a Mend does. The End of a Mend with Left is only how it is for now: it
	// does not take the place of an End that was seen before.
	Left bool `json:"left,omitempty"`
}

// A Reason is one of these texts and nothing else.
type Reason string

const (
	ServiceAway    Reason = "the service cannot be reached"
	ServiceRefuses Reason = "the service refuses access"
	TooManyKeys    Reason = "the service allows no more keys"
	OtherStep      Reason = "the service wants a step that is not laid down"
	WhichKey       Reason = "more than one key fits"
	NoKeyFits      Reason = "no key fits"
	KeyLost        Reason = "the new key was made, but it did not arrive"
	NewKeyFails    Reason = "the new key does not work"
	OtherRights    Reason = "nobody saw that the new key has exactly the rights of the old one"
	OldKeyChanged  Reason = "the service gave the old key another value, so the value from before may not work any more"
	OldKeyGone     Reason = "the service does not have the old key any more"
	OldKeyOff      Reason = "the service shows the old key as switched off"
	OldKeyStays    Reason = "the old key is still there"
	OldKeyMakes    Reason = "the old key is the one that is used to revoke it"
	OldKeyUnknown  Reason = "what was given as the old key cannot be it, or did not work, so nobody saw that key go"
	OldKeyDiffers  Reason = "the old key is not the one that the person saw"
	NoManager      Reason = "the key that may make keys is needed"
	VaultAway      Reason = "the vault cannot be reached"
	VaultRefuses   Reason = "the vault refuses"
	VaultUnknown   Reason = "the sign-in does not reach the vault that was named"
	VaultTooWide   Reason = "the sign-in reaches another vault than was named"
	NotInVault     Reason = "the new key is not in the vault"
	Dropped        Reason = "a person threw the new key away"
	Stopped        Reason = "it was stopped"
	NoAnswer       Reason = "there was no answer in time"
	AppGone        Reason = "the app is gone"
)
