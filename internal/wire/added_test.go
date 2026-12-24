package wire

import "testing"

func TestImageType(t *testing.T) {
	for head, want := range map[string]string{"\x89PNG\r\n\x1a\n": "image/png", "\xff\xd8\xff\xe0": "image/jpeg", "GIF89a": "image/gif", "RIFF\x00\x00\x00\x00WEBPVP8 ": "image/webp",
		"<svg xmlns='http://www.w3.org/2000/svg'>": "", "<html><script>": "", "%PDF-1.7": "", "": "", "BM": ""} {
		if got := ImageType([]byte(head)); got != want {
			t.Errorf("%q: %q", head, got)
		}
	}
}
