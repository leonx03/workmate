package wire

import "testing"

func TestReadable(t *testing.T) {
	for _, name := range []string{"shop", "a", "7", "_", "+", "été", "e\u0301", "店", "가게", "متجر", "می\u200cخواهم", "👩\u200d💻", "❤\ufe0f", "a\u200bb"} {
		if !Readable(name) {
			t.Errorf("%q is refused", name)
		}
	}
	for _, name := range []string{"", " ", "\u200b", "\u200b\u200d", "\u3164", "\u115f\u1160", "\u2800", "\uffa0", "\u00ad", "\ufeff", "\ufe0f", "\u0301", "\u00a0", "\U000e0041",
		"a\u202eb", "\u202dshop", "shop\u2066", "a\u200fb", "a\u061cb"} {
		if Readable(name) {
			t.Errorf("%q is taken", name)
		}
	}
}
