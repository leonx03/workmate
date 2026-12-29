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
// known, each under one word. The file has those words and random IDs, and nothing else, and it is
// gone when the list is empty.
type PrivateBook struct {
	mu    sync.Mutex
	path  string
	all   map[PrivateID]string
	why   error // that the file could not be read; then it stays as it is
	stale bool  // the disk did not take the last change
}

// OpenPrivateBook reads the file. If that does not work, the book knows no thread and takes none.
func OpenPrivateBook(path string) *PrivateBook {
	b := &PrivateBook{path: path}
	b.read()
	return b
}

func (b *PrivateBook) read() {
	b.all = map[PrivateID]string{}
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
	for word, ids := range all {
		for _, s := range ids {
			if id, ok := ReadPrivateID(s); ok {
				b.all[id] = word
			}
		}
	}
}

// Put writes a thread down under a word, or takes it out if that is empty. After an error the book
// has it all the same, but the disk does not; Save and the next Put try that again.
func (b *PrivateBook) Put(id PrivateID, word string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.why != nil {
		if b.read(); b.why != nil {
			return b.why
		}
	}
	if b.all[id] == word && !b.stale {
		return nil
	}
	if word == "" {
		delete(b.all, id)
	} else {
		b.all[id] = word
	}
	return b.write()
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
		for id, word := range b.all {
			all[word] = append(all[word], id.id)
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
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.all[id]
}

// Of gives the threads under one of these words, or all of them, always in the same order.
func (b *PrivateBook) Of(words ...string) (list []PrivateID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, word := range b.all {
		if len(words) == 0 || slices.Contains(words, word) {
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
