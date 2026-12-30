package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// What is in a file never goes in the message, whatever its size. Only an image that fits does, for
// an agent that cannot open it by its path.
func TestALargeFileOnlyGoesByItsPath(t *testing.T) {
	at := filepath.Join(t.TempDir(), "i.png")
	if err := os.WriteFile(at, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	image := func(size int64) File { return File{Path: "/x/i.png", Local: at, Size: size, Type: "image/png"} }
	j := Job{Account: Account{Kind: wire.OpenAI}, Added: []File{image(wire.MaxSeen), image(wire.MaxSeen + 1), {Path: "/x/plants.json", Local: "/not/there", Size: 5 << 30}}}
	text, images, err := j.withFiles("look")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image, also shown here, 10485760 bytes", "image, too large to show here, 10485761 bytes", "- /x/plants.json (5368709120 bytes)", "look only at the parts that you need"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in %q", want, text)
		}
	}
	if len(images) != 1 {
		t.Errorf("%d images", len(images))
	}
	j.Added = nil
	for range 6 { // together they are more than a message holds
		j.Added = append(j.Added, image(wire.MaxSeen))
	}
	if text, images, err = j.withFiles(""); err != nil || len(images) != 4 || strings.Count(text, "too large to show here") != 2 || strings.Contains(text, "only at the parts") {
		t.Errorf("%d images, %v, %q", len(images), err, text)
	}
	j.Account.Kind = wire.Claude
	if _, images, _ := j.withFiles(""); len(images) != 0 {
		t.Errorf("%d images", len(images))
	}
}
