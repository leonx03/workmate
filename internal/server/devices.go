package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const maxWaiting = 20

type device struct {
	ID       string    `json:"id"`
	Peer     string    `json:"peer"` // who the network says it is
	Key      string    `json:"key"`  // hash of the app's key; empty for a page
	Name     string    `json:"name"`
	Owner    string    `json:"owner"`
	Computer bool      `json:"computer"`
	Addrs    []string  `json:"addrs,omitempty"`
	Added    time.Time `json:"added"`
	Linked   []string  `json:"linked,omitzero"`   // its folders, also while it is off
	Missing  []string  `json:"missing,omitempty"` // those that are not on its disk
	Left     []string  `json:"left,omitempty"`    // those of deleted sessions that stay; see wire.Computer
	Afar     []string  `json:"afar,omitzero"`     // its accounts whose model can be on another computer, also while it is off
	Seat     wire.Seat `json:"seat,omitzero"`     // the account for new sessions on it
	Joins    bool      `json:"joins,omitempty"`   // its app lets a message join a turn, as it last said, also while it is off
	Seen     time.Time `json:"seen,omitzero"`     // when its connection ended; empty while it has one, or if that is not known
	Waiting  bool      `json:"-"`
}

// devices is the list of what is linked. Waiting devices are not on disk.
type devices struct {
	path string
	mu   sync.Mutex
	all  map[string]*device
}

func openDevices(path string) (*devices, error) {
	d := &devices{path: path, all: map[string]*device{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	var list []*device
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	for _, x := range list {
		d.all[x.ID] = x
	}
	return d, nil
}

func (d *devices) saveLocked() error {
	list := []*device{}
	for _, x := range d.all {
		if !x.Waiting {
			list = append(list, x)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFile(d.path, b)
}

// meet finds a device by its network identity and key, both of which must
// match, or puts it on the waiting list.
func (d *devices) meet(p wire.Peer, name, key string) (dev device, fresh bool) {
	hash := ""
	if key != "" {
		sum := sha256.Sum256([]byte(key))
		hash = hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(p.ID + "\n" + hash))
	id := hex.EncodeToString(sum[:10])
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.all[id]; x != nil {
		return *x, false
	}
	x := &device{ID: id, Peer: p.ID, Key: hash, Name: name, Owner: p.Owner, Computer: key != "", Added: time.Now(), Waiting: true}
	var oldest *device
	n := 0
	for _, w := range d.all {
		if w.Waiting {
			n++
			if oldest == nil || w.Added.Before(oldest.Added) {
				oldest = w
			}
		}
	}
	if n >= maxWaiting {
		delete(d.all, oldest.ID)
	}
	d.all[id] = x
	return *x, true
}

var errNoDevice = errors.New("unknown device")

func (d *devices) approve(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	if !x.Waiting {
		return nil
	}
	x.Waiting = false
	if err := d.saveLocked(); err != nil {
		x.Waiting = true
		return err
	}
	return nil
}

func (d *devices) remove(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	delete(d.all, id)
	if err := d.saveLocked(); err != nil {
		d.all[id] = x
		return err
	}
	return nil
}

// addrs remembers the addresses a computer with agents has.
func (d *devices) addrs(id string, list []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	if slices.Equal(x.Addrs, list) {
		return nil
	}
	x.Addrs = list
	return d.saveLocked()
}

const mostAddrs = 100 // of one computer

// more adds the addresses that a computer has by now. Those of before stay until its next
// hello, because a browser there can still come in with one.
func (d *devices) more(id string, list []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	all := []string{}
	for _, a := range slices.Concat(list, x.Addrs) {
		if len(all) < mostAddrs && !slices.Contains(all, a) {
			all = append(all, a)
		}
	}
	if slices.Equal(all, x.Addrs) {
		return nil
	}
	old := x.Addrs
	x.Addrs = all
	if err := d.saveLocked(); err != nil {
		x.Addrs = old // the app says it again
		return err
	}
	return nil
}

// linked remembers the paths of the linked folders of a computer, and nothing of
// their rules. So a page knows that a folder went, also while it is off.
func (d *devices) linked(id string, list []string) error {
	return d.keep(id, func(x *device) *[]string { return &x.Linked }, list)
}

// missing remembers which folders are not on the disk of a computer.
func (d *devices) missing(id string, list []string) error {
	return d.keep(id, func(x *device) *[]string { return &x.Missing }, list)
}

// leftOver remembers which folders of deleted sessions stay on a computer.
func (d *devices) leftOver(id string, list []string) error {
	return d.keep(id, func(x *device) *[]string { return &x.Left }, list)
}

// afar remembers the accounts whose model can be on another computer.
func (d *devices) afar(id string, accounts []wire.Account) error {
	if len(accounts) == 0 { // there is always one, so this says nothing
		return nil
	}
	list := []string{}
	for _, a := range accounts {
		if a.Kind == wire.Own && !a.Here {
			list = append(list, a.ID)
		}
	}
	return d.keep(id, func(x *device) *[]string { return &x.Afar }, list)
}

// reaches says whether the model of an account can be on another computer than its own. Of a
// computer that did not say it yet, that is so.
func (d *devices) reaches(id, account string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	return x != nil && (x.Afar == nil || slices.Contains(x.Afar, account))
}

// joins remembers whether the app of a computer lets a message join a turn.
func (d *devices) joins(id string, yes bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	if x.Joins == yes {
		return nil
	}
	x.Joins = yes
	return d.saveLocked()
}

// joining gives the computers of which that is so.
func (d *devices) joining() map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]bool{}
	for id, x := range d.all {
		if x.Joins {
			out[id] = true
		}
	}
	return out
}

// any says whether something is linked at all.
func (d *devices) any() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range d.all {
		if !x.Waiting {
			return true
		}
	}
	return false
}

func (d *devices) keep(id string, at func(*device) *[]string, list []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	now := at(x)
	old := *now
	if old != nil && slices.Equal(old, list) {
		return nil
	}
	*now = append([]string{}, list...)
	if err := d.saveLocked(); err != nil {
		*now = old // or it would count as saved the next time
		return err
	}
	return nil
}

func (d *devices) places(id string) (linked, missing, left []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.all[id]; x != nil {
		return x.Linked, x.Missing, x.Left
	}
	return nil, nil, nil
}

// seen is when a computer was last there. Nothing means that it is there now, so
// after a hard stop of the server nobody knows it, instead of an older time.
func (d *devices) seen(id string) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.all[id]; x != nil {
		return x.Seen
	}
	return time.Time{}
}

func (d *devices) setSeen(id string, at time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	old := x.Seen
	if old.Equal(at) {
		return nil
	}
	x.Seen = at
	if err := d.saveLocked(); err != nil {
		x.Seen = old
		return err
	}
	return nil
}

// seat is the account that a person set for new sessions on a computer.
func (d *devices) seat(id string) wire.Seat {
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.all[id]; x != nil {
		return x.Seat
	}
	return wire.Seat{}
}

func (d *devices) setSeat(id string, to wire.Seat) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	if x == nil {
		return errNoDevice
	}
	old := x.Seat
	x.Seat = to
	if err := d.saveLocked(); err != nil {
		x.Seat = old
		return err
	}
	return nil
}

// Linked reports whether a request comes from a linked device.
func (s *Server) Linked(r *http.Request) bool {
	_, err := s.who(r)
	return err == nil
}

// runsAgents reports whether an address belongs to a linked computer. A
// browser on that computer comes in with it, and so does an agent there.
func (d *devices) runsAgents(addr string) bool { return len(d.at(addr)) > 0 }

// at gives the linked computers that have an address.
func (d *devices) at(addr string) (list []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, x := range d.all {
		if x.Computer && !x.Waiting && slices.Contains(x.Addrs, addr) {
			list = append(list, id)
		}
	}
	return list
}

// person reports whether this is a linked device without an app, such as a phone.
func (d *devices) person(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	return x != nil && !x.Waiting && !x.Computer
}

// is reports whether a device is the linked computer that the network gives as this one.
func (d *devices) is(id, peer string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	return x != nil && x.Computer && x.Peer == peer
}

// has reports whether a device is linked.
func (d *devices) has(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	return x != nil && !x.Waiting
}

// since says when a device was linked. Its ID is the same if it is linked once more, and this is not.
func (d *devices) since(id string) int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if x := d.all[id]; x != nil {
		return x.Added.UnixMilli()
	}
	return 0
}

// isComputer reports whether this is a linked computer, so not a phone or a browser.
func (d *devices) isComputer(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.all[id]
	return x != nil && x.Computer && !x.Waiting
}

func (d *devices) list() []wire.Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []wire.Device{}
	for _, x := range d.all {
		out = append(out, wire.Device{ID: x.ID, Name: x.Name, Owner: x.Owner, Computer: x.Computer, Waiting: x.Waiting})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name+out[i].ID < out[j].Name+out[j].ID })
	return out
}
