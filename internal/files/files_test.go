package files

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"photo.png": "photo.png", "My notes (2).txt": "My notes (2).txt", "café.pdf": "café.pdf", ".env": ".env",
		"../../etc/passwd": "passwd", `..\..\Startup\run.bat`: "run.bat", "/abs/x": "x", `C:\x\y.txt`: "y.txt", "C:evil": "C_evil",
		"": "file", ".": "file", "..": "file", "/": "file", "...": "file", "a/..": "file", " . ": "file",
		"CON": "_CON", "nul.txt": "_nul.txt", "com1 .log": "_com1 .log", "x.txt:stream": "x.txt_stream", "x.txt. .": "x.txt",
		"a\x00b\nc.txt": "abc.txt", "gpj\u202e.exe": "gpj.exe", "bad\xff.txt": "bad.txt",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for _, long := range []string{strings.Repeat("é", 300) + ".jpeg", strings.Repeat("a", 300), "x." + strings.Repeat("b", 300), strings.Repeat(" .", 99) + "z"} {
		got := CleanName(long)
		if len(got) > maxName || !utf8.ValidString(got) || !filepath.IsLocal(got) || CleanName(got) != got {
			t.Errorf("%q", got)
		}
	}
	if got := CleanName(strings.Repeat("a", 300) + ".jpeg"); !strings.HasSuffix(got, "a.jpeg") {
		t.Errorf("without its ending: %q", got)
	}
}

func TestImageType(t *testing.T) {
	for head, want := range map[string]string{"\x89PNG\r\n\x1a\n": "image/png", "\xff\xd8\xff\xe0": "image/jpeg", "GIF89a": "image/gif", "RIFF\x00\x00\x00\x00WEBPVP8 ": "image/webp",
		"<svg xmlns='http://www.w3.org/2000/svg'>": "", "<html><script>": "", "%PDF-1.7": "", "": "", "BM": ""} {
		if got := ImageType([]byte(head)); got != want {
			t.Errorf("%q: %q", head, got)
		}
	}
}
