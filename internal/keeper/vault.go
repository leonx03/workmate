package keeper

import (
	"context"
	"errors"
	"net/http"

	"github.com/leonx03/workmate/internal/keeper/talk"
)

// A Vault is a password manager. The keeper asks it only for items that it made itself, and
// for the ones that the task names. TestVaults holds each kind to what stands here.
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

// A Kind is a kind of vault. Its site stands in the sign-in, so it is known before anything
// goes out, and its Vault has only this client to go out with, as a Service has.
type Kind struct {
	Site func(token talk.Secret) (string, error) // https:// and a name
	Open func(context.Context, *http.Client, talk.Vault) (Vault, error)
}

// kinds has a line for each password manager. Each has a file of its own.
var kinds = map[string]Kind{
	"1password": {onePasswordSite, openOnePassword},
}

var (
	errUnknown = errors.New("the sign-in does not reach the vault that was named")
	errTooWide = errors.New("the sign-in reaches another vault than was named")
)

// A named is a vault as the password manager gives it.
type named struct{ id, name string }

// pick finds the vaults of a task in the list of all that its sign-in reaches. If that is one
// more, also one with the same name, the sign-in is refused: the limit of what the keeper can
// do is what its sign-in can do, and a person has to know that.
func pick(all []named, v talk.Vault) (writes, reads string, err error) {
	for _, x := range all {
		switch {
		case x.id == "":
			return "", "", errShape
		case x.name == v.Name && writes == "":
			writes = x.id
		case x.name == v.Reads && v.Reads != "" && reads == "":
			reads = x.id
		default:
			return "", "", errTooWide
		}
	}
	if v.Name == "" || writes == "" || (reads == "") != (v.Reads == "") {
		return "", "", errUnknown
	}
	return writes, reads, nil
}
