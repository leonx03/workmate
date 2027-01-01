package agent

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// File is a file that a person added to a message. The agent finds it at Path,
// which is in its sandbox if it has one. Workmate itself reads it at Local.
type File struct {
	Path, Local string
	Size        int64
	Type        string // of an image, such as image/png
}

// withFiles tells in a message which files came with it. Claude Code opens them
// with its own tool, which also makes a large image fit. Codex has no such tool
// for every place it works in, so it gets the images themselves too, as far as they fit.
// What is in any other file never goes in the message.
func (j Job) withFiles(text string) (string, []string, error) {
	if len(j.Added) == 0 {
		return text, nil, nil
	}
	codex := j.Account.Kind == wire.OpenAI
	var b strings.Builder
	var images []string
	seen, large := int64(0), false
	b.WriteString(text)
	if strings.TrimSpace(text) != "" {
		b.WriteString("\n\n---\n\n")
	}
	b.WriteString("The user added these files to this message. Read them before you answer:")
	for _, f := range j.Added {
		note := ""
		if f.Type != "" {
			note = f.Type + ", "
			if codex && (f.Size > wire.MaxSeen || seen+f.Size > wire.MostSeen) {
				note = "image, too large to show here, "
			} else if codex {
				seen += f.Size
				note = "image, also shown here, "
				data, err := os.ReadFile(f.Local)
				if err != nil {
					return "", nil, fmt.Errorf("an added image could not be read: %w", err)
				}
				images = append(images, "data:"+f.Type+";base64,"+base64.StdEncoding.EncodeToString(data))
			}
		}
		large = large || f.Size > wire.MaxAdded
		fmt.Fprintf(&b, "\n- %s (%s%d bytes)", f.Path, note, f.Size)
	}
	if large {
		b.WriteString("\nOf a large file, look only at the parts that you need.")
	}
	return b.String(), images, nil
}
