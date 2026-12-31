package main

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// On Linux check/build.sh names the methods that other programs may call, in the place of the
// lookup that the library for D-Bus does. These have to be the same ones, also after an update
// of that library. The one of Wails for a second start cannot be reached from here:
// TestWhatOthersCall in check calls that in the real app.
func TestTheNamesForDBus(t *testing.T) {
	b, err := os.ReadFile("../../check/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	named := map[string][]string{}
	for _, table := range regexp.MustCompile(`\$table\{([^}]*)\}`).FindAllStringSubmatch(string(b), -1) {
		for _, m := range regexp.MustCompile(`\\"(\w+)\\": (\S+?)\.(\w+)(?:,|$)`).FindAllStringSubmatch(table[1], -1) {
			if m[1] != m[3] {
				t.Errorf("%s gets the method %s", m[1], m[3])
			}
			named[m[2]] = append(named[m[2]], m[1])
		}
	}
	for what, v := range map[string]any{"p": &prop.Properties{}, "$new": introspect.Introspectable("")} {
		found := calledByName(v)
		slices.Sort(named[what])
		if len(found) == 0 || !slices.Equal(named[what], found) {
			t.Errorf("check/build.sh names %q for %T, and the library finds %q", named[what], v, found)
		}
	}
	if !slices.Equal(named["f"], []string{"SendMessage"}) || len(named) != 3 {
		t.Errorf("check/build.sh names %q", named)
	}
}

// calledByName does what the library does: a method counts if its last answer is an error of D-Bus.
func calledByName(v any) (names []string) {
	t := reflect.TypeOf(v)
	for i := range t.NumMethod() {
		m := t.Method(i)
		if n := m.Type.NumOut(); n > 0 && m.Type.Out(n-1) == reflect.TypeFor[*dbus.Error]() {
			names = append(names, m.Name)
		}
	}
	return names
}
