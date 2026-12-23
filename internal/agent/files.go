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
// for every place it works in, so it gets the images themselves too.
func (j Job) withFiles(text string) (string, []string, error) {
	if len(j.Files) == 0 {
		return text, nil, nil
	}
	codex := j.Account.Kind == wire.OpenAI
	var b strings.Builder
	var images []string
	b.WriteString(text)
	if strings.TrimSpace(text) != "" {
		b.WriteString("\n\n---\n\n")
	}
	b.WriteString("The user added these files to this message. Read them before you answer:")
	for _, f := range j.Files {
		note := ""
		if f.Type != "" {
			note = f.Type + ", "
			if codex {
				note = "image, also shown here, "
				data, err := os.ReadFile(f.Local)
				if err != nil {
					return "", nil, fmt.Errorf("an added image could not be read: %w", err)
				}
				images = append(images, "data:"+f.Type+";base64,"+base64.StdEncoding.EncodeToString(data))
			}
		}
		fmt.Fprintf(&b, "\n- %s (%s%d bytes)", f.Path, note, f.Size)
	}
	return b.String(), images, nil
}
