package toolbox

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
)

const hidden = "[hidden]"

// Secret is a token, a code or a key. However somebody prints or encodes it, or what it is in,
// there is only [hidden]. The value is behind a pointer because fmt does not ask a field with a
// small letter how it wants to be printed, and does not follow a pointer either.
type Secret struct{ v *string }

func secret(v string) Secret {
	if v == "" {
		return Secret{}
	}
	return Secret{&v}
}

// Set says whether there is one.
func (s Secret) Set() bool { return s.v != nil }

// show gives the value. Only what sends it to the service, or locks it, calls this.
func (s Secret) show() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

func (s Secret) String() string               { return hidden }
func (s Secret) GoString() string             { return hidden }
func (s Secret) Format(f fmt.State, _ rune)   { io.WriteString(f, hidden) }
func (s Secret) LogValue() slog.Value         { return slog.StringValue(hidden) }
func (s Secret) MarshalText() ([]byte, error) { return []byte(hidden), nil }
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + hidden + `"`), nil }

// hide takes the values out of a text that comes from a service, in every form in which JSON or
// an address would have them.
func hide(text string, values []Secret) string {
	for _, s := range values {
		v := s.show()
		if len(v) < 6 { // it would take pieces out of any text, and nobody signs in with it
			continue
		}
		inJSON, _ := json.Marshal(v)
		for _, form := range []string{v, strings.Trim(string(inJSON), `"`), url.QueryEscape(v), url.PathEscape(v)} {
			text = strings.ReplaceAll(text, form, hidden)
		}
	}
	return text
}
