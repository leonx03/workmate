package store

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
)

// PrivateBook is a short list on disk of private threads for which something has to be done or
// known, each under one word. That of a server also has the ID of the computer that a thread was on,
// or of those that asked for something.
// The file has nothing else in it, and it is gone when the list is empty.
type PrivateBook struct {
	mu    sync.Mutex
	path  string
	all   map[PrivateID]booked
	why   error // that the file could not be read; then it stays as it is
	stale bool  // the disk did not take the last change
}

type booked struct{ word, of string }

// OpenPrivateBook reads the file. If that does not work, the book knows no thread and takes none.
func OpenPrivateBook(path string) *PrivateBook {
	b := &PrivateBook{path: path}
	b.read()
	return b
}

func (b *PrivateBook) read() {
	b.all = map[PrivateID]booked{}
	text, err := readQuietly(b.path)
	if errors.Is(err, os.ErrNotExist) {
		b.why = nil
		return
	}
	var all map[string][]string
	if err == nil && json.Unmarshal(text, &all) != nil {
		err = errors.New("the list of private threads is damaged")
	}
	if b.why = err; err != nil {
		return
	}
	for key, ids := range all {
		word, of, _ := strings.Cut(key, " ")
		for _, s := range ids {
			if id, ok := ReadPrivateID(s); ok {
				b.all[id] = booked{word, of}
			}
		}
	}
}

// Put writes a thread down under a word, or takes it out if that is empty. After an error the book
// has it all the same, but the disk does not; Save and the next Put try that again. As long as the
// file cannot be read, the book takes nothing.
func (b *PrivateBook) Put(id PrivateID, word string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.put(id, booked{word, b.all[id].of})
}

// PutOf is Put with the computer that the thread was on, which stays with it.
func (b *PrivateBook) PutOf(id PrivateID, word, computer string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.put(id, booked{word, computer})
}

// Change gives a thread another word and computer, by those that it has now. Nothing comes in between.
func (b *PrivateBook) Change(id PrivateID, to func(word, computer string) (string, string)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	word, computer := to(b.all[id].word, b.all[id].of)
	if word == "" {
		computer = ""
	}
	return b.put(id, booked{word, computer})
}

func (b *PrivateBook) put(id PrivateID, x booked) error {
	if err := b.ready(); err != nil {
		return err
	}
	if b.all[id] == x && !b.stale {
		return nil
	}
	if x.word == "" {
		delete(b.all, id)
	} else {
		b.all[id] = x
	}
	return b.write()
}

// Ready says why the file cannot be read, after it tried that once more.
func (b *PrivateBook) Ready() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ready()
}

func (b *PrivateBook) ready() error {
	if b.why != nil {
		b.read()
	}
	return b.why
}

// Save writes down what the disk did not take before.
func (b *PrivateBook) Save() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.stale {
		return b.why
	}
	return b.write()
}

func (b *PrivateBook) write() error {
	b.stale = true
	var err error
	if len(b.all) == 0 {
		if err = quietly(func() error { return privateDisk.remove(b.path) }); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		all := map[string][]string{}
		for id, x := range b.all {
			key := strings.TrimSpace(x.word + " " + x.of)
			all[key] = append(all[key], id.id)
		}
		for _, ids := range all {
			slices.Sort(ids)
		}
		text, _ := json.Marshal(all)
		err = quietly(func() error { return privateDisk.replace(b.path, text) })
	}
	b.stale = err != nil
	return err
}

// Is gives the word of a thread, or nothing.
func (b *PrivateBook) Is(id PrivateID) string {
	word, _ := b.Whose(id)
	return word
}

// Whose gives that word, and the computer if that is known.
func (b *PrivateBook) Whose(id PrivateID) (word, computer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.all[id].word, b.all[id].of
}

// Of gives the threads under one of these words, or all of them, always in the same order.
func (b *PrivateBook) Of(words ...string) (list []PrivateID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, x := range b.all {
		if len(words) == 0 || slices.Contains(words, x.word) {
			list = append(list, id)
		}
	}
	slices.SortFunc(list, func(x, y PrivateID) int { return strings.Compare(x.id, y.id) })
	return list
}

// Err says why the file could not be read.
func (b *PrivateBook) Err() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.why
}
