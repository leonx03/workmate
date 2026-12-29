package keeper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
)

// A card is a small file about one service: its site, how to sign in, and the requests to list
// keys, to read the rights of one, to make, try and revoke one. It has no secret in it. Beside
// that stand the pages of the documentation that it was made from, the day on which they were
// read, and what it cannot do.
//
// The method of each request is not in the card but here: only make can add something and only
// revoke can take something away. Make cannot name the old key, so it cannot end it either.

//go:embed cards/*.json
var cardFiles embed.FS

// shipped gives the cards that come with Workmate. One that is not right is left out, and
// TestShippedCards looks that all of them are here.
func shipped() map[string]Card {
	all := map[string]Card{}
	files, _ := cardFiles.ReadDir("cards")
	for _, f := range files {
		b, _ := cardFiles.ReadFile("cards/" + f.Name())
		if card, err := readCard(b); err == nil {
			all[strings.TrimSuffix(f.Name(), ".json")] = card
		}
	}
	return all
}

type cardFile struct {
	Name          string   `json:"name"`
	Documentation []string `json:"documentation"`
	Read          string   `json:"read"`    // the day
	Manager       string   `json:"manager"` // which key may make keys
	Cannot        []string `json:"cannot"`

	Site    string            `json:"site"`
	Hand    bool              `json:"hand"` // only a person can make and revoke keys there. Then it only has try
	Sign    string            `json:"sign"` // a header with {key} in it
	Headers map[string]string `json:"headers"`
	Good    map[string]bool   `json:"good"` // what every answer with something in it has
	Most    int               `json:"most"` // so many keys can there be

	List   *listing  `json:"list"`
	Rights *rights   `json:"rights"`
	Make   *making   `json:"make"`
	Try    *trying   `json:"try"`
	Revoke *question `json:"revoke"`
}

// A question is a path at the site, and the status of the answer if it was done.
type question struct {
	Path   string `json:"path"`
	Status int    `json:"status"`
}

// The other fields say where something stands in an answer: names with a dot in between. An
// empty one is the whole answer.
type listing struct {
	question
	At     string `json:"at"`
	Number string `json:"number"`
	Name   string `json:"name"`
	Made   string `json:"made"`
	Used   string `json:"used"`
	Total  string `json:"total"` // of a list in pages: how many keys there are

	Want map[string]string `json:"want"` // what a key has that is switched on, if the list says it

	// The number can be a part of the key itself. Then it stays in the keeper, and stand takes
	// its place.
	InKey bool `json:"inKey"`
}

type rights struct {
	question
	At     []string `json:"at"` // the first place that has this key counts
	Number string   `json:"number"`
	Shape  any      `json:"shape"` // see copied
}

type making struct {
	question
	At     string `json:"at"`
	Name   string `json:"name"` // in the request. The rights stand beside it
	Number string `json:"number"`
	Value  string `json:"value"`
}

type trying struct {
	question
	At     string            `json:"at"`
	Number string            `json:"number"` // of the key that was tried. So the manager key is known in the list
	Want   map[string]string `json:"want"`
}

var errCard = errors.New("this card is not right")

// readCard reads a card and checks it.
func readCard(b []byte) (Card, error) {
	var f cardFile
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields() // also a second site, or a request that nobody knows
	if err := d.Decode(&f); err != nil {
		return Card{}, fmt.Errorf("%w: %w", errCard, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return Card{}, fmt.Errorf("%w: there is more behind it", errCard)
	}
	if err := f.check(); err != nil {
		return Card{}, fmt.Errorf("%w: %w", errCard, err)
	}
	return Card{Site: f.Site, Hand: f.Hand, Open: func(c *http.Client) Service {
		return &carded{file: f, client: c, numbers: map[string]string{}}
	}}, nil
}

var (
	signs    = regexp.MustCompile(`^Authorization: ([A-Za-z]+ )?\{key\}$`)
	headers  = regexp.MustCompile(`^[a-z]+(-[a-z]+)+$`)
	paths    = regexp.MustCompile(`^(/[A-Za-z0-9_-]+|/\{number\})+(\?[a-z_]+=([a-z0-9_]+|\{page\})(&[a-z_]+=([a-z0-9_]+|\{page\}))*)?$`)
	numbers  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	values   = regexp.MustCompile(`^[!-~]{20,500}$`)
	sendable = regexp.MustCompile(`^[!-~]+$`)
)

func (f cardFile) check() error {
	if _, err := reach(f.Site); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateOnly, f.Read); err != nil || f.Name == "" || len(f.Documentation) == 0 {
		return errors.New("it does not say what it was made from")
	}
	for _, page := range f.Documentation {
		if !strings.HasPrefix(page, "https://") {
			return errSite
		}
	}
	if !signs.MatchString(f.Sign) {
		return errors.New("it does not say how to sign in")
	}
	for name, value := range f.Headers {
		if !headers.MatchString(name) || !sendable.MatchString(value) || strings.HasPrefix(name, "proxy-") {
			return errors.New("a header is not right")
		}
	}
	// What each request has to have in its path, and no other has it.
	type part struct {
		q    *question
		want string
	}
	var parts []part
	switch {
	case f.Try == nil:
		return errors.New("it cannot try a key")
	case f.Hand && (f.List != nil || f.Rights != nil || f.Make != nil || f.Revoke != nil):
		return errors.New("a person makes the keys there, so it can only try one")
	case !f.Hand && (f.List == nil || f.Rights == nil || f.Make == nil || f.Revoke == nil):
		return errors.New("a request is missing")
	case !f.Hand:
		page := ""
		if f.List.Total != "" {
			page = "{page}"
		}
		parts = []part{{&f.List.question, page}, {&f.Rights.question, "{number}"}, {&f.Make.question, ""}, {f.Revoke, "{number}"}}
		if f.List.Number == "" || f.List.Name == "" || f.Rights.Number == "" || len(f.Rights.At) == 0 || f.Make.Name == "" || f.Make.Number == "" || f.Make.Value == "" {
			return errors.New("it does not say where something stands")
		}
		if !f.List.InKey && f.Try.Number == "" {
			return errors.New("it does not say which key in the list is the manager key")
		}
		for where, want := range f.List.Want {
			if where == "" || want == "" {
				return errors.New("it does not say when a key is switched on")
			}
		}
		shape, _ := f.Rights.Shape.(map[string]any)
		if right, err := checkShape(shape); err != nil || !right || shape[f.Make.Name] != leave {
			return errors.New("it does not say what the rights are")
		}
	}
	for _, p := range append(parts, part{&f.Try.question, ""}) {
		if !paths.MatchString(p.q.Path) || p.q.Status/100 != 2 {
			return errors.New("a path or a status is not right")
		}
		if got := strings.Count(p.q.Path, "{"); p.want == "" && got != 0 || p.want != "" && (got != 1 || !strings.Contains(p.q.Path, p.want)) {
			return errors.New("a request names something that it may not, or not what it has to")
		}
	}
	return nil
}

// carded is a service as its card says.
type carded struct {
	file   cardFile
	client *http.Client

	mu      sync.Mutex
	numbers map[string]string // the real one behind each stand
}

// status is an answer that says that it was not done.
type status int

func (s status) Error() string { return fmt.Sprintf("the service answered with %d", int(s)) }

func (s status) Is(kind error) bool {
	switch {
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		return kind == ErrRefuses
	case s == http.StatusTooManyRequests || s/100 == 5:
		return kind == ErrAway
	}
	return kind == errShape
}

// ask does one request of the card. Of an answer that says no it only looks at the status:
// what is in it can have a key in it.
func (c *carded) ask(ctx context.Context, method string, q question, path string, key talk.Secret, body any) (any, error) {
	if !sendable.MatchString(key.Reveal()) {
		return nil, fmt.Errorf("this cannot be a key: %w", ErrRefuses)
	}
	var send io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		send = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.file.Site+path, send)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Accept", "application/json")
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for name, value := range c.file.Headers {
		r.Header.Set(name, value)
	}
	name, value, _ := strings.Cut(c.file.Sign, ": ")
	r.Header.Set(name, strings.Replace(value, "{key}", key.Reveal(), 1))
	answer, err := c.client.Do(r)
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	if answer.StatusCode != q.Status {
		return nil, status(answer.StatusCode)
	}
	if q.Status == http.StatusNoContent {
		return nil, nil
	}
	b, err := io.ReadAll(answer.Body)
	if err != nil {
		return nil, err
	}
	var got any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&got) != nil {
		return nil, errShape
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errShape
	}
	for where, want := range c.file.Good {
		if at(got, where) != want {
			return nil, errShape
		}
	}
	return got, nil
}

// at gives what stands somewhere in an answer, or nil.
func at(answer any, where string) any {
	if where == "" {
		return answer
	}
	for name := range strings.SplitSeq(where, ".") {
		object, _ := answer.(map[string]any)
		answer = object[name]
	}
	return answer
}

func textAt(answer any, where string) string {
	s, _ := at(answer, where).(string)
	return s
}

// stand takes the place of a number that can be a part of a key. Nobody can get that number
// back from it.
func stand(number string) string {
	sum := sha256.Sum256([]byte(number))
	return "id-" + hex.EncodeToString(sum[:16])
}

// show gives the number of a key as it may leave the keeper, and real gives it back.
func (c *carded) show(number string) string {
	if !c.file.List.InKey {
		return number
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.numbers[stand(number)] = number
	return stand(number)
}

func (c *carded) real(number string) (string, error) {
	if c.file.List.InKey {
		c.mu.Lock()
		defer c.mu.Unlock()
		number = c.numbers[number] // the keeper always lists before it uses one
	}
	if !numbers.MatchString(number) {
		return "", errShape
	}
	return number, nil
}

func (q question) of(number string) string { return strings.Replace(q.Path, "{number}", number, 1) }

const mostPages = 100

// List passes on the number, the name and the dates of a key, and whether it is switched off,
// and nothing else that the service says of it: that can be a part of the key.
func (c *carded) List(ctx context.Context, manager talk.Secret) ([]talk.Key, error) {
	l := c.file.List
	var keys []talk.Key
	for page := range mostPages {
		answer, err := c.ask(ctx, http.MethodGet, l.question, strings.Replace(l.Path, "{page}", strconv.Itoa(page+1), 1), manager, nil)
		if err != nil {
			return nil, err
		}
		list, ok := at(answer, l.At).([]any)
		if !ok {
			return nil, errShape
		}
		for _, one := range list {
			number := textAt(one, l.Number)
			name, named := at(one, l.Name).(string)
			made, err1 := date(one, l.Made)
			used, err2 := date(one, l.Used)
			if !numbers.MatchString(number) || !named || err1 != nil || err2 != nil {
				return nil, errShape
			}
			off := false
			for where, want := range l.Want {
				off = off || textAt(one, where) != want
			}
			keys = append(keys, talk.Key{Number: c.show(number), Name: name, Made: made, Used: used, Off: off})
		}
		if l.Total == "" || len(list) == 0 {
			return keys, nil
		}
		// The total can also count keys that are not in the list. Then an empty page ends it.
		total, _ := at(answer, l.Total).(json.Number)
		if n, err := total.Int64(); err == nil && int64(len(keys)) >= n {
			return keys, nil
		}
	}
	return nil, errShape
}

// date gives a time in one form, whatever the service wrote, and nothing if there is none.
func date(answer any, where string) (string, error) {
	if where == "" || at(answer, where) == nil {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339, textAt(answer, where))
	if err != nil {
		return "", errShape
	}
	return t.UTC().Format(time.RFC3339), nil
}

// Make reads the rights of the old key, makes a key with those, and reads the rights of that
// one too. Services do not say what they do with a right that they do not know, or that the
// manager key may not give, so only what the new key turns out to have counts.
func (c *carded) Make(ctx context.Context, manager talk.Secret, name string, old talk.Key) (string, talk.Secret, error) {
	m, nothing := c.file.Make, talk.Secret{}
	number, err := c.real(old.Number)
	var body map[string]any
	if err == nil {
		body, err = c.rightsOf(ctx, manager, number)
	}
	if err != nil {
		return "", nothing, fmt.Errorf("%w: %w", errNotMade, err)
	}
	had := same(body)
	body[m.Name] = name
	answer, err := c.ask(ctx, http.MethodPost, m.question, m.Path, manager, body)
	if err != nil {
		return "", nothing, c.notMade(ctx, manager, err)
	}
	answer = at(answer, m.At)
	made, value := textAt(answer, m.Number), textAt(answer, m.Value)
	if !numbers.MatchString(made) {
		return "", nothing, errRights // nobody can look what it may do
	}
	shown := c.show(made)
	if !values.MatchString(value) {
		return shown, nothing, errShape
	}
	if made == number {
		return shown, talk.NewSecret(value), nil // the keeper sees that this is the old one
	}
	for i := range tries {
		if i > 0 {
			time.Sleep(pause)
		}
		var has map[string]any
		if has, err = c.rightsOf(ctx, manager, made); err == nil {
			if same(has) != had {
				break
			}
			return shown, talk.NewSecret(value), nil
		}
	}
	return shown, nothing, errRights
}

// notMade says what an error of make means. That there are too many keys is not in the
// documentation as an answer of its own, so it counts them.
func (c *carded) notMade(ctx context.Context, manager talk.Secret, err error) error {
	var s status
	if !errors.As(err, &s) || s/100 != 4 || s == http.StatusRequestTimeout {
		return err
	}
	if s != http.StatusUnauthorized && s != http.StatusTooManyRequests && c.file.Most > 0 {
		if keys, err := c.List(ctx, manager); err == nil && len(keys) >= c.file.Most {
			return ErrTooMany
		}
	}
	return fmt.Errorf("%w: %w", errNotMade, err)
}

// rightsOf gives the rights of a key as they go in the request to make one.
func (c *carded) rightsOf(ctx context.Context, manager talk.Secret, number string) (map[string]any, error) {
	r := c.file.Rights
	answer, err := c.ask(ctx, http.MethodGet, r.question, r.of(number), manager, nil)
	if err != nil {
		return nil, err
	}
	for _, where := range r.At {
		one := at(answer, where)
		if list, ok := one.([]any); ok && len(list) == 1 {
			one = list[0]
		}
		if textAt(one, r.Number) != number {
			continue
		}
		got, err := copied(r.Shape, one)
		all, ok := got.(map[string]any)
		if err != nil || !ok {
			return nil, errShape
		}
		return all, nil
	}
	return nil, errShape
}

// What a card says of each field of a key. A field that the card does not name could be a
// limit that nobody would copy, so with one of those the card stops.
const (
	copies    = "copy"  // a right, that has to be there
	copiesAny = "copy?" // a right or a limit, that can also be left out
	leave     = "leave" // not a right
	mustBe    = "="     // not a right, and the key has to have this value
)

// checkShape says whether there is a right in it that has to be there. Without one a key could
// be made without any, and some services then give all.
func checkShape(shape any) (right bool, err error) {
	switch s := shape.(type) {
	case string:
		if s == copies || s == copiesAny || s == leave || strings.HasPrefix(s, mustBe) && len(s) > 1 {
			return s == copies, nil
		}
	case []any:
		if len(s) == 1 {
			return checkShape(s[0])
		}
	case map[string]any:
		for _, field := range s {
			one, err := checkShape(field)
			if err != nil {
				return false, err
			}
			right = right || one
		}
		return right, nil
	}
	return false, errCard
}

// copied takes the rights out of what a service says of a key. It is nil for what is no right,
// or is not there.
func copied(shape, from any) (any, error) {
	switch s := shape.(type) {
	case string:
		switch {
		case s == leave:
			return nil, nil
		case strings.HasPrefix(s, mustBe):
			if from != s[len(mustBe):] {
				return nil, errShape
			}
			return nil, nil
		case !isEmpty(from):
			return from, nil
		case s == copiesAny:
			return nil, nil
		}
	case []any: // one shape for each in the list
		list, _ := from.([]any)
		var all []any
		for _, one := range list {
			got, err := copied(s[0], one)
			if err != nil || got == nil {
				return nil, errShape
			}
			all = append(all, got)
		}
		if len(all) > 0 {
			return all, nil
		}
	case map[string]any:
		object, ok := from.(map[string]any)
		if !ok {
			break
		}
		for name := range object {
			if _, known := s[name]; !known {
				return nil, errShape
			}
		}
		all := map[string]any{}
		for name, field := range s {
			got, err := copied(field, object[name])
			if err != nil {
				return nil, err
			}
			if got != nil {
				all[name] = got
			}
		}
		return all, nil
	}
	return nil, errShape
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// same is one text for the same rights. The order of a list says nothing, and neither does
// something that is in it twice.
func same(v any) string {
	switch v := v.(type) {
	case []any:
		all := make([]string, 0, len(v))
		for _, one := range v {
			all = append(all, same(one))
		}
		slices.Sort(all)
		return "[" + strings.Join(slices.Compact(all), ",") + "]"
	case map[string]any:
		var all []string
		for _, name := range slices.Sorted(maps.Keys(v)) {
			all = append(all, strconv.Quote(name)+":"+same(v[name]))
		}
		return "{" + strings.Join(all, ",") + "}"
	case string:
		return strconv.Quote(v)
	}
	return fmt.Sprintf("%v", v)
}

// Try only says that the service does not take a key if the service says just that. A person
// may revoke an old key by hand, and what this says of it then counts as proof.
func (c *carded) Try(ctx context.Context, key talk.Secret) error {
	t := c.file.Try
	answer, err := c.ask(ctx, http.MethodGet, t.question, t.Path, key, nil)
	if s := status(0); errors.As(err, &s) && s == http.StatusForbidden {
		return errShape // it knows the key, but not from here, or not for this
	}
	if err != nil {
		return err
	}
	if answer = at(answer, t.At); answer == nil {
		return errShape
	}
	for where, want := range t.Want {
		switch got := textAt(answer, where); got {
		case want:
		case "":
			return errShape
		default:
			return ErrRefuses
		}
	}
	return nil
}

func (c *carded) Revoke(ctx context.Context, manager talk.Secret, number string) error {
	number, err := c.real(number)
	if err != nil {
		return err
	}
	_, err = c.ask(ctx, http.MethodDelete, *c.file.Revoke, c.file.Revoke.of(number), manager, nil)
	return err
}

// Own finds the manager key in the list. At a service where the number is a part of the key it
// is the one with that part, and at another the service says it when the key is tried. SendGrid
// only shows that part in its examples. So if no key in the list has it, nobody can tell.
func (c *carded) Own(ctx context.Context, manager talk.Secret) (string, error) {
	if c.file.List.InKey {
		parts := strings.Split(manager.Reveal(), ".")
		c.mu.Lock()
		defer c.mu.Unlock()
		for shown, number := range c.numbers {
			if slices.Contains(parts, number) {
				return shown, nil
			}
		}
		return "", errShape
	}
	t := c.file.Try
	answer, err := c.ask(ctx, http.MethodGet, t.question, t.Path, manager, nil)
	if err != nil {
		return "", err
	}
	number := textAt(at(answer, t.At), t.Number)
	if !numbers.MatchString(number) {
		return "", errShape
	}
	return number, nil
}
