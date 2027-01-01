package desk

import (
	"strings"
	"testing"
)

// TestNeeds goes through each key and each word for which a person has to say yes, as DeskDive
// 0.4.2 asks for them. The lists here are written out once more, so that a word that falls out of
// the other one shows.
func TestNeeds(t *testing.T) {
	keys := func(want bool, list ...string) {
		t.Helper()
		if Needs(Step{Do: Key, Keys: list}) != want {
			t.Errorf("keys %v: not %v", list, want)
		}
	}
	text := func(want bool, list ...string) {
		t.Helper()
		for _, s := range list {
			if Needs(Step{Do: Type, Text: s}) != want {
				t.Errorf("text %q: not %v", s, want)
			}
		}
	}
	for _, k := range []string{"enter", "return", "kp_enter", "delete", "del", "backspace", "Enter", "DELETE", "BackSpace"} {
		keys(true, k)
		for _, with := range []string{"ctrl", "shift", "alt", "Control"} {
			keys(true, with, k)
			keys(true, k, with)
		}
		keys(true, "ctrl", "shift", k)
	}
	for _, with := range []string{"ctrl", "control", "Ctrl", "cmd", "command", "meta", "super", "win"} {
		for _, k := range []string{"w", "q", "W", "Q"} {
			keys(true, with, k)
			keys(true, with, "shift", k)
			keys(true, k, with)
		}
		keys(false, with, "s")
		keys(false, with)
	}
	keys(true, "alt", "f4")
	keys(true, "Alt", "F4")
	keys(true, "shift", "alt", "f4")
	for _, k := range []string{"w", "q", "Q", "f4", "alt", "a", "tab", "space", "home", "f5", "esc", "left"} {
		keys(false, k)
	}
	keys(false, "shift", "w")
	keys(false, "ctrl", "s")
	keys(false)

	for _, s := range []string{"\n", "\r", "\r\n", "\v", "\f", "\b", "\x7f", "\u0085", "\u2028", "\u2029"} {
		text(true, s, "one"+s, s+"one", "one"+s+"two")
	}
	list := "rm rmdir del erase shred unlink mkfs dd wipefs truncate chmod chown chgrp setfacl remove-item diskpart icacls revoke grant " +
		"delete remove wipe format send submit transfer pay purchase buy confirm password overwrite uninstall shutdown unknown payment checkout authorize discard destroy publish trash reset " +
		"удалить отправить оплатить очистить купить подтвердить разрешить перевести опубликовать перезаписать"
	for _, w := range strings.Fields(list) {
		text(true, w, strings.ToUpper(w), string(append([]rune(strings.ToUpper(string([]rune(w)[:1]))), []rune(w)[1:]...)), "one "+w+" two", w+".", "("+w+")", "\""+w+"\"", "a/"+w+";b", "a\t"+w, "x_"+w+"_y", w+"=1", "é "+w+" é", "«"+w+"»")
		if !strings.Contains(w, "-") {
			text(false, "x"+w+"x", w+"x1")
		}
	}
	text(true, "Remove-Item x", "x|remove-item", "rm-rf", "please-send-it")
	for _, w := range strings.Fields("删除 清空 支付 转账 发送 确认 提交 覆盖") {
		text(true, w, "请"+w+"它", "a"+w+"b")
	}
	text(false, "", " ", "hello", "a name and an address", "resend", "sender", "formatted", "granted", "payday", "Tab\there", "确 认", "12.50")
	for _, do := range []string{Click, Move, Drag, Scroll} {
		if Needs(Step{Do: do, Text: "send\n", Keys: []string{"enter"}}) {
			t.Errorf("%s: it has no keys and no text", do)
		}
	}
	for _, w := range strings.Fields(list) { // no word stands twice in the wrong list
		if !commands[w] && !deeds[w] {
			t.Errorf("%s is in no list", w)
		}
	}
	if n := len(commands) + len(deeds); n != len(strings.Fields(list))+3 { // del, erase and rm are in both
		t.Errorf("%d words, and the test has %d", n, len(strings.Fields(list)))
	}
}
