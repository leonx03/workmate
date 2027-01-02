package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// A session that works directly on the computer gets a folder of its own for temporary files. It
// goes when the session is deleted, and nothing else may go with it. So no path ever comes in here:
// the app makes it itself, from the ID of the session and from its own list, which says for which
// session and in which temporary folder it made one. What is not in the list stays as it is.

var (
	errTempID    = errors.New("this is not the ID of a session, so it has no temporary folder")
	errTempAway  = errors.New("the temporary folder is not at its own place: it is gone, or there is a link on the way")
	errTempOwner = errors.New("the temporary folder is of another user")
	errTempOther = errors.New("there is a folder with the name of this one already, with something in it, and Workmate did not note that it made it")
	errTempInUse = errors.New("something in the temporary folder is still in use")
	errTempMount = errors.New("another disk has its place in the temporary folder, so that folder stays")
	errTempList  = errors.New("the list of temporary folders is damaged, so none of them goes")
	errTempDark  = errors.New("this system does not say whether another disk has its place in the temporary folder, so that folder stays")
	errTempLate  = errors.New("making the temporary folder takes too long")
	errTempBlind = errors.New("nobody looked whether there is work in the temporary folder, so it stays")
)

// wholeID is the ID of a session as the server makes it. Only that becomes a name in a path here.
var wholeID = regexp.MustCompile(`^[a-z0-9]{26}$`)

// tempsOf is what the list has of one session. A person can choose another temporary folder while
// the session exists, so there can be more than one.
type tempsOf struct {
	In []string `json:"in"` // the temporary folders of the person in which it has one
}

// ownTemps makes and clears those folders. The list is read again each time: it is small, and so
// nothing here can be older than what is on disk.
type ownTemps struct {
	path string // of the list
	log  func(string)
	temp func() string // where programs put temporary files now, for tests; nil is the system

	step tempStep // for tests

	late atomic.Int32 // how many it is still making that nobody waits for any more

	mu   sync.Mutex // for the list
	busy sync.Map   // by session, a *sync.Mutex: it is held while its folder is made or cleared
}

// tempStep hears what is about to happen to a path, so that a test can do something right then:
// "open" before a folder opens, and "make", "rights", "list" and "remove" before the last look at where
// something is, after which it is made, gets its rights, comes in the list or goes. It is nil if nobody
// has to hear it.
type tempStep func(what, path string)

func (s tempStep) at(what string, in *os.File, name string) {
	if s != nil {
		s(what, filepath.Join(in.Name(), name))
	}
}

func (t *ownTemps) open(path string, log func(string)) { t.path, t.log = path, log }

// make gives the temporary folder of a session, and makes it if it is not there yet. With an error
// there is none, and the agent can start with the ordinary one.
//
// The folder comes first and the list after it, so the list never names what Workmate did not make.
// A crash in between leaves an empty folder that nobody clears. The other way round it would leave a
// name in the list, and whatever gets that name later would be cleared.
//
// A folder that was there already keeps its rights, and the list stays as it is, until it is clear that
// the folder is ours.
func (t *ownTemps) make(session string) (dir string, err error) {
	if !wholeID.MatchString(session) {
		return "", errTempID
	}
	defer t.holds(session)()
	temp := os.TempDir
	if t.temp != nil {
		temp = t.temp
	}
	all, real, err := openTemps(temp(), true, t.step)
	if err != nil {
		return "", err
	}
	defer all.Close()

	t.mu.Lock()
	defer t.mu.Unlock()
	list, err := t.read()
	damaged := errors.Is(err, errTempList)
	if damaged {
		list = map[string]tempsOf{}
	} else if err != nil {
		return "", err
	}
	t.step.at("make", all, session)
	if err := isStill(all); err != nil {
		return "", err
	}
	err = makeOwn(all, session)
	fresh := err == nil
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	t.step.at("open", all, session)
	in, err := openFolder(all, session, isOwn)
	if err != nil {
		return "", err
	}
	defer in.Close()
	defer func() {
		if err != nil && fresh {
			dropEmptied(all, in, session, t.step)
		}
	}()
	x := list[session]
	had := slices.Contains(x.In, real)
	if !had {
		// An empty one can be of a crash, and there is nothing in it to lose.
		if empty, err := nothingIn(in); err != nil {
			return "", err
		} else if !empty {
			return "", errTempOther
		}
	}
	t.step.at("rights", all, session)
	if err := shutOwn(all, in); err != nil {
		return "", err
	}
	if !had {
		t.step.at("list", all, session)
		if err := isStill(all, in); err != nil {
			return "", err
		}
		if damaged {
			if err := t.setAside(); err != nil {
				return "", err
			}
		}
		x.In = append(x.In, real)
		list[session] = x
		if err := t.write(list); err != nil {
			return "", err
		}
	}
	return filepath.Join(real, tempsName(), session), nil
}

// longMake is how long an agent waits for its temporary folder. A test sets it.
var longMake = 5 * time.Second

// soon is make for an agent that starts: it waits only so long. What is made after that is for the
// next start. Until then no other agent waits either, because all of them need the same disk and list.
func (t *ownTemps) soon(session string) (dir string, err error) {
	if t.late.Load() > 0 {
		return "", errTempLate
	}
	type made struct {
		dir string
		err error
	}
	got := make(chan made, 1)
	go func() {
		dir, err := t.make(session)
		got <- made{dir, err}
	}()
	wait := time.NewTimer(longMake)
	defer wait.Stop()
	select {
	case x := <-got:
		return x.dir, x.err
	case <-wait.C:
	}
	t.late.Add(1)
	go func() {
		<-got
		t.late.Add(-1)
	}()
	return "", errTempLate
}

// clear removes the temporary folder of a session, and nothing if the list does not have one. look
// gets its path first, and with an error from it the folder stays as it is: there can be work in it
// that is nowhere else. Without a look nothing goes. errTempInUse says that trying again can help.
// What could go is gone by then, and the list still has the folder. The folder has its own rights while
// look is at it, so it can be closed: what look cannot read has to count as work.
//
// The programs of the session have to be stopped first. One that goes on can do no harm outside, but
// for what stands at dropOwn, and it can keep the folder from going.
//
// Here too the folder comes first. After a crash in between the list names a folder that is gone,
// and the next time only that name goes. The other way round nobody would clear the rest of it.
func (t *ownTemps) clear(session string, look func(dir string) error) error {
	if !wholeID.MatchString(session) {
		return errTempID
	} else if look == nil {
		return errTempBlind
	}
	defer t.holds(session)()
	t.mu.Lock()
	list, err := t.read()
	t.mu.Unlock()
	problems, gone := []error{err}, []string{}
	for _, temp := range list[session].In {
		if err := clearTemp(temp, session, look, t.step); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", filepath.Join(temp, tempsName(), session), err))
		} else {
			gone = append(gone, temp)
		}
	}
	if len(gone) > 0 {
		problems = append(problems, t.forget(session, gone))
	}
	err = errors.Join(problems...)
	if err != nil && t.log != nil {
		t.log("the temporary folder of session " + session + " stays: " + err.Error())
	}
	return err
}

// clearTemp removes the one in this temporary folder, which comes from the list.
func clearTemp(temp, session string, look func(dir string) error, step tempStep) error {
	all, real, err := openTemps(temp, false, step)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // also the one that holds them all is gone
	} else if err != nil {
		return err
	}
	defer all.Close()
	if real != temp { // it was the real place when the folder was made
		return errTempAway
	}
	step.at("open", all, session)
	in, err := openFolder(all, session, isOwn)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return orInUse(err)
	}
	defer in.Close()
	dir := filepath.Join(real, tempsName(), session)
	if at, err := mountIn(dir); err != nil {
		return err
	} else if at != "" {
		return fmt.Errorf("%w: %s", errTempMount, at)
	}
	if err := isStill(all, in); err != nil { // else look is at something else
		return err
	}
	if err := look(dir); err != nil {
		return err
	}
	if err := dropOwn(all, in, session, step); err != nil { // what was looked at, and not what has its name by now
		return orInUse(err)
	}
	if !isGone(all, session) {
		return errTempInUse // a program made it again, or Windows waits until one lets go of it
	}
	return nil
}

// openTemps opens the folder with those of all sessions, in a temporary folder of the person, and
// says where that really is. That folder can be behind a link: it is the one that the person
// has. The one in it has to be a folder itself, of this user.
func openTemps(temp string, made bool, step tempStep) (all *os.File, real string, err error) {
	if !onDrive(temp) {
		return nil, "", errTempAway
	}
	base, err := openBase(temp)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", errTempAway, err) // with %v it is not "gone": its disk can come back
	}
	defer base.Close()
	if real, err = placeOf(base); err != nil {
		return nil, "", err
	} else if !onDrive(real) {
		return nil, "", errTempAway
	}
	if made {
		step.at("make", base, tempsName())
		if err := isStill(base); err != nil {
			return nil, "", err
		}
		if err := makeOwn(base, tempsName()); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	step.at("open", base, tempsName())
	if all, err = openFolder(base, tempsName(), isOwn); err != nil {
		return nil, "", err
	}
	if made {
		step.at("rights", base, tempsName())
		if err := shutOwn(all); err != nil {
			all.Close()
			return nil, "", err
		}
	}
	return all, real, nil
}

// onDrive reports whether a path is a whole one on a drive of this computer, as the list has them.
func onDrive(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(filepath.VolumeName(path), `\\`)
}

// isOwn reports whether something that is open is of this user.
func isOwn(f *os.File) error {
	me, err := tempUser()
	if err != nil {
		return err
	}
	owner, err := ownerOf(f)
	if err != nil {
		return err
	} else if owner != me {
		return errTempOwner
	}
	return nil
}

func orInUse(err error) error {
	if tempInUse(err) {
		return fmt.Errorf("%w: %w", errTempInUse, err)
	}
	return err
}

// holds waits until nobody makes or clears the folder of this session.
func (t *ownTemps) holds(session string) (done func()) {
	x, _ := t.busy.LoadOrStore(session, &sync.Mutex{})
	x.(*sync.Mutex).Lock()
	return x.(*sync.Mutex).Unlock
}

// read gives the list. If only one thing in it is not as Workmate writes it, somebody or something
// else wrote there, and then none of it counts. The caller holds the lock.
func (t *ownTemps) read() (list map[string]tempsOf, err error) {
	b, err := os.ReadFile(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]tempsOf{}, nil
	} else if err != nil {
		return nil, err
	}
	if json.Unmarshal(b, &list) != nil || list == nil {
		return nil, errTempList
	}
	for id, x := range list {
		if !wholeID.MatchString(id) || len(x.In) == 0 || slices.ContainsFunc(x.In, func(in string) bool { return !onDrive(in) || filepath.Clean(in) != in }) {
			return nil, errTempList
		}
	}
	return list, nil
}

func (t *ownTemps) write(list map[string]tempsOf) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFile(t.path, b)
}

// setAside keeps a damaged list under another name, so that a person can still see what it held.
// What is only in there is never cleared.
func (t *ownTemps) setAside() error {
	to := strings.TrimSuffix(t.path, ".json") + "-damaged-" + store.NewID()[:8] + ".json"
	if err := renameNew(t.path, to); err != nil {
		return err
	}
	if t.log != nil {
		t.log("the list of temporary folders was damaged. It is kept as " + filepath.Base(to) + ", and the folders in it stay")
	}
	return nil
}

// forget takes folders that are gone off the list.
func (t *ownTemps) forget(session string, gone []string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	list, err := t.read()
	if err != nil {
		return err
	}
	x := list[session]
	x.In = slices.DeleteFunc(x.In, func(in string) bool { return slices.Contains(gone, in) })
	if list[session] = x; len(x.In) == 0 {
		delete(list, session)
	}
	return t.write(list)
}
