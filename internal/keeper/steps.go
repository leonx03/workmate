package keeper

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
)

// work does the task. What it gives is an end that was laid down, and why it is that one.
func (k *keeper) work() (laid.End, talk.Reason) {
	switch k.task.Do {
	case talk.Mend:
		k.note = *k.task.Note
		return k.mend()
	case talk.Revoke:
		k.note = *k.task.Note
		k.clearTrial() // the change before this can have left it
		if cards[k.task.Card].Hand {
			return k.goneByHand()
		}
		return k.revoke()
	}
	k.note.Name = newName()
	return k.change()
}

func stoppedAt(step int, why talk.Reason) (laid.End, talk.Reason) {
	end, _ := laid.StoppedAt(step)
	return end, why
}

// notReady gives the end if there is no new key that is ready. Up to step 2 nothing was asked
// of the service that can change a key. After that it looks: that the old key still works is
// only said if that was seen.
func (k *keeper) notReady(step int, why talk.Reason) (laid.End, talk.Reason) {
	if step > 2 {
		if works, old := k.oldWorks(); !works {
			return laid.NotReady, worst(why, old)
		}
	}
	return stoppedAt(step, why)
}

// notRevoked gives the end if step 8 stops while the new key is ready.
func (k *keeper) notRevoked(why talk.Reason) (laid.End, talk.Reason) {
	if works, old := k.oldWorks(); !works {
		return laid.NotChecked, worst(why, old)
	}
	return stoppedAt(8, why)
}

// worst gives why it stopped, unless something happened to the old key: a person has to hear
// that first.
func worst(why, old talk.Reason) talk.Reason {
	switch old {
	case talk.OldKeyChanged, talk.OldKeyGone, talk.OldKeyOff:
		return old
	}
	return why
}

// change does steps 1 to 7, or only the first.
func (k *keeper) change() (laid.End, talk.Reason) {
	if why := k.tryVault(); why != "" {
		return stoppedAt(1, why)
	}
	if k.task.Do == talk.Try {
		return laid.AtWork, "" // no key was changed, so none of the ends fits
	}
	if cards[k.task.Card].Hand {
		k.value = k.task.Made
	} else {
		if why := k.findOld(); why != "" {
			return stoppedAt(2, why)
		}
		if why := k.makeNew(); why != "" {
			return k.notReady(3, why)
		}
	}
	if step, why := k.save(); why != "" {
		return k.undo(step, why)
	}
	if why := k.tryNew(); why != "" {
		return k.undo(6, why)
	}
	k.about(7) // also without Go: then an earlier note names the same key and item
	k.clearTrial()
	return k.lookAtOld()
}

// lookAtOld gives the end if the new key is in the vault and works.
func (k *keeper) lookAtOld() (laid.End, talk.Reason) {
	if works, why := k.oldWorks(); !works {
		return laid.NotChecked, why
	}
	return laid.StillWorks, ""
}

// oldWorks says whether the service has the old key now, and shows it as switched on. If not,
// it gives why nobody can say that it works.
func (k *keeper) oldWorks() (bool, talk.Reason) {
	switch {
	case k.note.Rolled:
		return false, talk.OldKeyChanged
	case cards[k.task.Card].Hand:
		return false, "" // nobody gave the old key, and there is no list
	case k.manager.IsZero():
		return false, talk.NoManager
	}
	var why talk.Reason
	for i := range tries {
		if i > 0 {
			time.Sleep(pause)
		}
		if err := k.list(); err != nil {
			why = serviceReason(err)
			continue
		}
		why = talk.OldKeyGone
		if at := slices.IndexFunc(k.keys, func(key talk.Key) bool { return key.Number == k.note.Old.Number }); at >= 0 {
			if !k.keys[at].Off {
				return true, ""
			}
			why = talk.OldKeyOff
		}
	}
	return false, why
}

// Step 1. It leaves nothing in the vault.
func (k *keeper) tryVault() talk.Reason {
	if why := k.about(1); why != "" {
		return why
	}
	for {
		err := k.tryVaultOnce()
		if err == nil {
			return ""
		}
		if why := k.again(1, vaultReason(err)); why != "" {
			k.clearTrial()
			return why
		}
	}
}

func (k *keeper) tryVaultOnce() error {
	if err := k.openVault(); err != nil {
		return err
	}
	if err := k.removeTrial(); err != nil {
		return err
	}
	trial, madeUp := k.trial(), talk.NewSecret("made-up value "+newName())
	return k.inVault(func(ctx context.Context, v Vault) error {
		item, err := v.Store(ctx, trial, madeUp)
		if err != nil {
			return err
		}
		back, err := v.Read(ctx, item)
		if err != nil {
			return err
		}
		if err := v.Remove(ctx, item); err != nil {
			return err
		}
		if !back.Is(madeUp) {
			return errDiffers
		}
		return nil
	})
}

func (k *keeper) trial() string { return k.note.Name + "-try" }

func (k *keeper) removeTrial() error {
	trial := k.trial()
	return k.inVault(func(ctx context.Context, v Vault) error { return each(ctx, v, trial, v.Remove) })
}

// clearTrial tries to leave no made-up value behind, and remembers if one may be there.
func (k *keeper) clearTrial() {
	if k.openVault() != nil || k.removeTrial() != nil {
		k.left = true
	}
}

func (k *keeper) openVault() error {
	if k.vault != nil {
		return nil
	}
	opened, err := get(k.open)
	if err == nil {
		k.vault = opened
	}
	return err
}

// inVault does something in the vault, and gives any error as one of the vault.
func (k *keeper) inVault(do func(context.Context, Vault) error) error {
	_, err := fromVault(k, func(ctx context.Context, v Vault) (none, error) { return none{}, do(ctx, v) })
	return err
}

func fromVault[T any](k *keeper, do func(context.Context, Vault) (T, error)) (T, error) {
	if err := k.openVault(); err != nil {
		var nothing T
		return nothing, err
	}
	v := k.vault
	return get(func(ctx context.Context) (T, error) { return do(ctx, v) })
}

// each does something with every item of one name, as long as somebody waits for it.
func each(ctx context.Context, v Vault, name string, do func(context.Context, string) error) error {
	items, err := v.Find(ctx, name)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := do(ctx, item); err != nil {
			return err
		}
	}
	return nil
}

// from gets a key that the task names.
func (k *keeper) from(s talk.Source) (key talk.Secret, err error) {
	if !s.Typed.IsZero() {
		return s.Typed, nil
	}
	key, err = fromVault(k, func(ctx context.Context, v Vault) (talk.Secret, error) {
		key, err := v.Read(ctx, s.Item)
		if key = trim(key); err == nil && key.IsZero() { // a person may have pasted it there
			err = ErrRefuses
		}
		return key, err
	})
	k.hide(key)
	return key, err
}

// Step 2.
func (k *keeper) findOld() talk.Reason {
	k.step(2)
	for {
		key, err := k.from(k.task.Manager)
		if err == nil {
			k.manager = key
			break
		}
		if why := k.again(2, vaultReason(err)); why != "" {
			return why
		}
	}
	which := k.task.Which
	picks := func(o talk.Order) bool {
		return o.Do == talk.Pick && slices.ContainsFunc(k.keys, func(key talk.Key) bool { return key.Number == o.Number && !key.Own })
	}
	for {
		err := k.list()
		if err == nil {
			err = k.findOwn()
		}
		if err != nil {
			if why := k.again(2, serviceReason(err)); why != "" {
				return why
			}
			continue
		}
		var o talk.Order
		var why talk.Reason
		if which == "" {
			o, why = k.wait(k.say(talk.Say{Say: talk.Keys, Step: 2, Keys: k.keys}), patience, picks)
		} else {
			fits := matching(k.keys, which)
			switch len(fits) {
			case 1:
				k.note.Old = fits[0]
				return ""
			case 0:
				o, why = k.ask(2, talk.NoKeyFits, k.keys, func(o talk.Order) bool { return isAgain(o) || picks(o) })
			default:
				o, why = k.ask(2, talk.WhichKey, fits, picks)
			}
		}
		if why != "" {
			return why
		}
		if o.Do == talk.Pick {
			which = o.Number
		}
	}
}

// findOwn looks which key of the list is the manager key itself. That one is never replaced:
// revoking it would leave nobody who can, and nobody who can look whether it is gone.
func (k *keeper) findOwn() error {
	manager := k.manager
	own, err := get(func(ctx context.Context) (string, error) { return k.service.Own(ctx, manager) })
	if err != nil {
		return err
	}
	k.own = own
	for i, key := range k.keys {
		k.keys[i].Own = key.Number == own
	}
	return nil
}

// matching gives the key with this number, or else all with this name, and never the manager
// key itself. Of a service whose numbers do not leave the keeper it can also be the one that
// the service itself shows.
func matching(keys []talk.Key, which string) []talk.Key {
	var named []talk.Key
	for _, key := range keys {
		if key.Own {
			continue
		}
		if key.Number == which || key.Number == stand(which) {
			return []talk.Key{key}
		}
		if key.Name == which {
			named = append(named, key)
		}
	}
	return named
}

// list asks the service for its keys. Texts with a key in them are empty from here on, and a
// list that cannot be right is an error: later steps believe that a key is gone if it is not
// in here.
func (k *keeper) list() error {
	manager := k.manager
	keys, err := get(func(ctx context.Context) ([]talk.Key, error) { return k.service.List(ctx, manager) })
	if err != nil {
		return err
	}
	seen := map[string]bool{"": true}
	clean := make([]talk.Key, 0, len(keys))
	for _, key := range keys {
		number := k.clean(key.Number)
		if number != key.Number || seen[number] {
			return errShape
		}
		seen[number] = true
		clean = append(clean, talk.Key{Number: number, Name: k.clean(key.Name), Made: k.clean(key.Made), Used: k.clean(key.Used), Off: key.Off})
	}
	if len(clean) == 0 {
		return errShape // at least the old key or the new one is there
	}
	k.keys = clean
	return nil
}

// Step 3. It asks the service for a second time only if that surely made nothing the first
// time.
func (k *keeper) makeNew() talk.Reason {
	for {
		k.note.Asked = time.Now().UTC().Truncate(time.Second)
		if why := k.about(3); why != "" {
			return why
		}
		type key struct {
			number string
			value  talk.Secret
		}
		manager, name, old := k.manager, k.note.Name, k.note.Old
		got, err := get(func(ctx context.Context) (key, error) {
			number, value, err := k.service.Make(ctx, manager, name, old)
			return key{number, value}, err
		})
		number, value := got.number, got.value
		k.hide(value)
		k.value = value
		k.note.Rolled = number != "" && number == k.note.Old.Number
		// A number that was there before is not of a key that this task made.
		before := slices.ContainsFunc(k.keys, func(key talk.Key) bool { return key.Number == number })
		if number != "" && !before && number != k.note.Old.Number && number == k.clean(number) {
			k.made, k.note.New = number, number
		}
		if k.has() {
			if k.made == "" {
				k.lookForNew() // a key without its number can still be saved
			}
			return ""
		}
		if k.note.Rolled {
			k.left = true
			return talk.OldKeyChanged
		}
		surely := errors.Is(err, ErrRefuses) || errors.Is(err, ErrTooMany) || errors.Is(err, errNotMade)
		there, lookErr := k.lookForNew()
		switch {
		case there || k.made != "":
			// Nobody can get to know it any more, or nobody may, so it goes. The old one was not
			// touched.
			k.note.Back = true
			if k.revokeNew() != nil {
				k.left = true
			}
			if errors.Is(err, errRights) {
				return talk.OtherRights
			}
			return talk.KeyLost
		case lookErr != nil || !surely:
			k.left = true // it could still come
			if err == nil {
				return talk.KeyLost
			}
			return serviceReason(err)
		}
		if why := k.again(3, serviceReason(err)); why != "" {
			return why
		}
	}
}

// lookForNew looks at the service for the key of this task, a few times, because a list can
// be behind.
func (k *keeper) lookForNew() (there bool, err error) {
	for i := range tries {
		if i > 0 {
			time.Sleep(pause)
		}
		if err = k.list(); err != nil {
			continue
		}
		if i := slices.IndexFunc(k.keys, k.isNew); i >= 0 {
			k.note.New = k.keys[i].Number
			return true, nil
		}
	}
	return false, err
}

const tries = 3

// isNew says whether this is the new key, by its name or by the number in the note.
func (k *keeper) isNew(key talk.Key) bool {
	return key.Number != k.note.Old.Number && (key.Name == k.note.Name || key.Number == k.note.New)
}

// isMine is stricter: a number counts only if this very keeper got it from the service, and
// not if a note says so. Only these keys are ever revoked without a person.
func (k *keeper) isMine(key talk.Key) bool {
	return key.Number != k.note.Old.Number && (key.Name == k.note.Name || key.Number == k.made)
}

// revokeNew takes back what this task made at the service. A list can be behind, so one
// without the new key only counts if an earlier one had it, or long after step 3. And it never
// counts as long as the service did not say that it revoked that key. A number that this very
// keeper got is revoked, also if no list has it yet.
func (k *keeper) revokeNew() error {
	manager := k.manager
	_, err := k.lookForNew() // before it goes: only then can it be seen to go
	unsure := map[string]bool{}
	if k.made != "" {
		unsure[k.made] = true
	}
	for i := range tries + 1 {
		if i > 1 {
			time.Sleep(pause)
		}
		for _, key := range k.keys {
			if k.isMine(key) {
				k.seen, unsure[key.Number] = true, true
			}
		}
		for number := range unsure {
			if safely(func(ctx context.Context) error { return k.service.Revoke(ctx, manager, number) }) == nil {
				delete(unsure, number)
			}
		}
		if err = k.list(); err != nil {
			continue
		}
		if len(unsure) > 0 || slices.ContainsFunc(k.keys, k.isNew) {
			err = errStays
		} else if k.seen || time.Since(k.note.Asked) > behind {
			return nil
		} else {
			err = errBehind
		}
	}
	return err
}

// Steps 4 and 5. It only gives up if a person throws the key away.
func (k *keeper) save() (int, talk.Reason) {
	for {
		step, err := k.saveOnce()
		if err == nil {
			return 0, ""
		}
		if !k.hold(step, vaultReason(err)) {
			return step, talk.Dropped
		}
	}
}

func (k *keeper) saveOnce() (step int, err error) {
	k.about(4) // it goes on without Go: this is the only copy
	// An answer can have been lost, so first it looks what is there from the last time.
	name, value := k.note.Name, k.value
	item, err := fromVault(k, func(ctx context.Context, v Vault) (item string, err error) {
		err = each(ctx, v, name, func(ctx context.Context, old string) error {
			back, err := v.Read(ctx, old)
			if err != nil {
				return err
			}
			if item == "" && back.Is(value) {
				item = old
				return nil
			}
			return v.Archive(ctx, old)
		})
		return item, err
	})
	if err != nil {
		return 4, err
	}
	if item == "" {
		item, err = fromVault(k, func(ctx context.Context, v Vault) (string, error) { return v.Store(ctx, name, value) })
		if err != nil {
			return 4, err
		}
	}
	k.step(5)
	err = k.inVault(func(ctx context.Context, v Vault) error {
		back, err := v.Read(ctx, item)
		if err == nil && !back.Is(value) {
			err = errDiffers
		}
		return err
	})
	if err != nil {
		return 5, err
	}
	k.item = item
	return 0, nil
}

// Step 6. The question only comes after three tries.
func (k *keeper) tryNew() talk.Reason {
	k.step(6)
	for {
		if k.works(k.value) == nil {
			return ""
		}
		if why := k.again(6, talk.NewKeyFails); why != "" {
			return why
		}
	}
}

// works tries a key at the service, three times.
func (k *keeper) works(key talk.Secret) error {
	var err error
	for i := range tries {
		if i > 0 {
			time.Sleep(pause)
		}
		if err = safely(func(ctx context.Context) error { return k.service.Try(ctx, key) }); err == nil {
			return nil
		}
	}
	return err
}

// undo takes the new key back: first at the service, and only then in the vault, so that no
// key that still works is out of sight. The old one is not touched. If the new value is one of
// the old key, there is nothing to take back: that would lose the only value that can work.
// The note says that it goes, so that mending does not take it for a good one.
func (k *keeper) undo(step int, why talk.Reason) (laid.End, talk.Reason) {
	if k.note.Rolled {
		k.left = true
		return k.notReady(step, talk.OldKeyChanged)
	}
	k.note.Back = true
	k.about(step) // also without Go, because an earlier note names the same key and item
	if !cards[k.task.Card].Hand && k.revokeNew() != nil || k.archive("") != nil {
		k.left = true
	}
	return k.notReady(step, why)
}

// archive puts away the items of this task, all but one.
func (k *keeper) archive(keep string) error {
	name := k.note.Name
	return k.inVault(func(ctx context.Context, v Vault) error {
		return each(ctx, v, name, func(ctx context.Context, item string) error {
			if item == keep {
				return nil
			}
			return v.Archive(ctx, item)
		})
	})
}

// mend goes on after a keeper that did not come to its end. If the new key is in the vault
// and works, it is ready after all, unless it was going already. If it was lost, it is
// revoked. It never makes one, and asks nothing: if something is in the way, it is Left for
// another time. From step 7 on no key goes any more: the new one was called ready, and after
// step 8 the old one may be gone. Then it only clears up. That the new key is ready is said
// only after this keeper tried it.
func (k *keeper) mend() (laid.End, talk.Reason) {
	step := k.note.Step
	hand, ready := cards[k.task.Card].Hand, step >= 7
	leave := func(why talk.Reason) (laid.End, talk.Reason) {
		k.left = true
		if ready {
			return k.notReady(min(step, 5), why) // nobody read it back now
		}
		return k.notReady(step, why)
	}
	if err := k.removeTrial(); err != nil {
		return leave(vaultReason(err))
	}
	if step < 3 {
		return stoppedAt(step, talk.Stopped)
	}
	if !k.task.Manager.IsZero() {
		key, err := k.from(k.task.Manager)
		if err != nil {
			return leave(vaultReason(err))
		}
		k.manager = key
	}
	why := talk.KeyLost
	if err := k.findSaved(); err != nil {
		return leave(vaultReason(err))
	}
	switch {
	case !k.note.Back:
	case step == 6:
		why = talk.NewKeyFails
	case step > 3:
		why = talk.Dropped // the only way back from there
	}
	if k.has() && !k.note.Back {
		k.step(6)
		err := k.works(k.value)
		if err == nil {
			if k.archive(k.item) != nil {
				k.left = true
			}
			if !k.manager.IsZero() {
				k.lookForNew() // for its number, if that was not known yet
			}
			k.step(7)
			end, why := k.lookAtOld()
			switch { // there is only a note of step 8 after the yes of a person
			case step == 8 && why == talk.OldKeyGone && slices.ContainsFunc(k.keys, k.isNew):
				return laid.Revoked, ""
			case step == 8 && end == laid.StillWorks:
				return laid.NotChecked, talk.OldKeyStays // the list can be behind
			}
			return end, why
		}
		if !errors.Is(err, ErrRefuses) { // it may work
			k.left = true
			return k.notReady(min(step, 6), serviceReason(err))
		}
		if ready {
			return k.notReady(6, talk.NewKeyFails)
		}
		step, why = 6, talk.NewKeyFails
	}
	if ready {
		return k.notReady(5, talk.NotInVault)
	}
	if !hand && !k.note.Rolled && k.manager.IsZero() {
		return leave(talk.NoManager)
	}
	return k.undo(step, why)
}

// findSaved gets the new key back from the vault, if it is there.
func (k *keeper) findSaved() error {
	type saved struct {
		value talk.Secret
		item  string
	}
	name, before := k.note.Name, saved{k.value, k.item}
	got, err := fromVault(k, func(ctx context.Context, v Vault) (saved, error) {
		found := before
		err := each(ctx, v, name, func(ctx context.Context, item string) error {
			value, err := v.Read(ctx, item)
			if err == nil && found.item == "" && !value.IsZero() {
				found = saved{value, item}
			}
			return err
		})
		return found, err
	})
	if got.item != "" {
		k.value, k.item = got.value, got.item
	}
	k.hide(k.value)
	return err
}

// revoke is step 8, and the only place where the old key goes. take has seen that there is
// the yes of a person for exactly this key.
func (k *keeper) revoke() (laid.End, talk.Reason) {
	k.step(8)
	yes := *k.task.Yes
	var err error
	if k.manager, err = k.from(k.task.Manager); err != nil {
		k.manager = talk.Secret{}
		return k.notRevoked(vaultReason(err))
	}
	if err := k.findSaved(); err != nil {
		return k.notRevoked(vaultReason(err))
	}
	// Without a new key that is ready the end names the step of the change that does not hold
	// any more: reading it back, or trying it.
	if !k.has() {
		return k.notReady(5, talk.NotInVault)
	}
	there, err := k.lookForNew()
	if err != nil {
		return k.notRevoked(serviceReason(err))
	}
	isOld := func(key talk.Key) bool { return key.Number == yes.Number }
	at := slices.IndexFunc(k.keys, isOld)
	works := k.works(k.value)
	switch {
	case errors.Is(works, ErrRefuses): // only this says that it does not work
		return k.notReady(6, talk.NewKeyFails)
	case works != nil:
		return k.notRevoked(serviceReason(works))
	case k.note.Rolled:
		return k.notRevoked(talk.OldKeyChanged) // the new key has the number of the old one
	case !there: // it works, and the list does not have it
		return k.notRevoked(serviceReason(errShape))
	case at < 0:
		return laid.Revoked, "" // one before this one did it, or a person
	case k.keys[at].Name != yes.Name || k.keys[at].Made != yes.Made:
		return k.notRevoked(talk.OldKeyDiffers)
	}
	// It can be another manager key than at the change.
	if err := k.findOwn(); err != nil {
		return k.notRevoked(serviceReason(err))
	}
	if k.own == yes.Number {
		return k.notRevoked(talk.OldKeyMakes)
	}
	if why := k.about(8); why != "" {
		return k.notRevoked(why)
	}
	done := safely(func(ctx context.Context) error { return k.service.Revoke(ctx, k.manager, yes.Number) })
	for i := range tries {
		if i > 0 {
			time.Sleep(pause)
		}
		if err = k.list(); err != nil {
			continue
		}
		if !slices.ContainsFunc(k.keys, k.isNew) {
			err = errShape // a list without the new key says nothing about the old one
			continue
		}
		if !slices.ContainsFunc(k.keys, isOld) {
			// Revoked would say that the new key is ready.
			switch err := k.works(k.value); {
			case errors.Is(err, ErrRefuses):
				return laid.NotReady, talk.NewKeyFails
			case err != nil:
				return laid.NotChecked, serviceReason(err)
			}
			return laid.Revoked, ""
		}
		err = errStays
	}
	switch {
	case !errors.Is(err, errStays):
		return laid.NotChecked, serviceReason(err)
	case errors.Is(done, ErrRefuses): // then it surely did nothing
		return k.notRevoked(serviceReason(done))
	case done != nil:
		return laid.NotChecked, serviceReason(done)
	}
	return laid.NotChecked, talk.OldKeyStays // the list can be behind
}

// goneByHand is step 8 where a person revokes the old key. Only with that key can the
// keeper see that it is gone: it sees it work, waits for the person, and tries again.
func (k *keeper) goneByHand() (laid.End, talk.Reason) {
	if why := k.about(8); why != "" { // the person may revoke it at any time from here
		return k.notRevoked(why)
	}
	if err := k.findSaved(); err != nil {
		return k.notRevoked(vaultReason(err))
	}
	if !k.has() {
		return k.notReady(5, talk.NotInVault)
	}
	switch err := k.works(k.value); {
	case errors.Is(err, ErrRefuses):
		return k.notReady(6, talk.NewKeyFails)
	case err != nil:
		return k.notRevoked(serviceReason(err))
	}
	if k.task.Old.IsZero() {
		return laid.NotChecked, ""
	}
	old, err := k.from(k.task.Old)
	if err != nil {
		return laid.NotChecked, vaultReason(err)
	}
	if old.Is(k.value) {
		return laid.NotChecked, talk.OldKeyUnknown // the person may not be asked to revoke this one
	}
	// Only a value that was seen to work can be seen to go. One that is refused at once can
	// be a wrong one, while the old key still works.
	try := func(ctx context.Context) error { return k.service.Try(ctx, old) }
	err = safely(try)
	if errors.Is(err, ErrRefuses) {
		return laid.NotChecked, talk.OldKeyUnknown
	}
	for err == nil {
		n := k.say(talk.Say{Say: talk.Ask, Step: 8, Why: talk.OldKeyStays})
		_, why := k.wait(n, patience, isAgain)
		// Also without an answer: the person may have revoked it meanwhile.
		if err = safely(try); errors.Is(err, ErrRefuses) {
			// The person may have revoked the wrong one, or the service refuses all for a
			// moment. So the new one has to work, and after that the old one is tried again.
			switch err := k.works(k.value); {
			case errors.Is(err, ErrRefuses):
				return laid.NotReady, talk.NewKeyFails
			case err != nil:
				return laid.NotChecked, serviceReason(err)
			}
			err = safely(try)
		}
		if err == nil && why != "" {
			return stoppedAt(8, talk.OldKeyStays) // it was just seen to work
		}
	}
	if errors.Is(err, ErrRefuses) {
		return laid.Revoked, ""
	}
	return laid.NotChecked, serviceReason(err)
}

var (
	errDiffers = errors.New("another value came back")
	errShape   = errors.New("this cannot be right")
	errStays   = errors.New("it is still there")
	errBehind  = errors.New("nobody saw it yet, so nobody knows that it is gone")
	errPanic   = errors.New("a card or a vault failed")
	errSlow    = fmt.Errorf("%w: there was no answer in time, so nobody knows what was done", ErrAway)
)

type none struct{}

// safely does one thing at a service or a vault. If their code fails, that is an error as
// any other: the keeper may have the only copy of a key.
func safely(do func(context.Context) error) error {
	_, err := get(func(ctx context.Context) (none, error) { return none{}, do(ctx) })
	return err
}

// get is safely for something that gives an answer. It waits no longer than the limit, also
// if their code does not look at its context. That code can then still go on, so do may only
// use what does not change meanwhile, and gives all that it finds as its answer: one that
// comes too late is thrown away.
func get[T any](do func(context.Context) (T, error)) (T, error) {
	type answer struct {
		got T
		err error
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	c := make(chan answer, 1)
	go func() {
		a := answer{err: errPanic}
		defer func() {
			recover()
			c <- a
		}()
		got, err := do(ctx)
		a = answer{got, err}
	}()
	select {
	case a := <-c:
		return a.got, a.err
	case <-ctx.Done():
	}
	select {
	case a := <-c: // just in time
		return a.got, a.err
	default:
		var nothing T
		return nothing, errSlow
	}
}

func away(err error) bool {
	var ofNet net.Error
	var ofURL *url.Error
	return errors.Is(err, ErrAway) || errors.As(err, &ofNet) || errors.As(err, &ofURL)
}

func serviceReason(err error) talk.Reason {
	switch {
	case errors.Is(err, errRights):
		return talk.OtherRights
	case errors.Is(err, ErrRefuses):
		return talk.ServiceRefuses
	case errors.Is(err, ErrTooMany):
		return talk.TooManyKeys
	case errors.Is(err, errRedirect), errors.Is(err, errElsewhere):
		return talk.OtherStep
	case away(err):
		return talk.ServiceAway
	}
	return talk.OtherStep
}

func vaultReason(err error) talk.Reason {
	switch {
	case errors.Is(err, errUnknown):
		return talk.VaultUnknown
	case errors.Is(err, errTooWide):
		return talk.VaultTooWide
	case !errors.Is(err, ErrRefuses) && away(err):
		return talk.VaultAway
	}
	return talk.VaultRefuses
}

const prefix = "workmate-"

// newName makes the name of a new key. Nobody can guess it, so a key with this name was made
// by this task.
func newName() string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

var ownName = regexp.MustCompile(`^` + prefix + `[a-z2-7]{26}$`)

// rightNote refuses a note with a name that newName did not make: what has that name can be
// revoked. A new key never goes from step 7 on, or if it is another value of the old one.
func rightNote(n *talk.Note) bool {
	return n != nil && n.Step >= 1 && n.Step <= 8 && ownName.MatchString(n.Name) && (n.New == "" || n.New != n.Old.Number) && !(n.Back && (n.Step >= 7 || n.Rolled))
}
