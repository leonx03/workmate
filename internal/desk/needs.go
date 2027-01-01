package desk

import (
	"slices"
	"strings"
	"unicode"
)

// Needs reports whether a person has to approve a step of their own, on a yes for one program.
// These are the keys and the texts for which DeskDive 0.4.2 shows its card at the computer. The
// list is one of Workmate, and in doubt it says yes: a step that waits in vain costs a person one
// press, and the other way round costs more.
func Needs(s Step) bool {
	switch s.Do {
	case Key:
		return needsKeys(s.Keys)
	case Type:
		return needsText(s.Text)
	}
	return false
}

func needsKeys(list []string) bool {
	down := map[string]bool{}
	for _, k := range list {
		down[strings.ToLower(k)] = true
	}
	any := func(names ...string) bool {
		return slices.ContainsFunc(names, func(k string) bool { return down[k] })
	}
	return any("enter", "return", "kp_enter", "delete", "del", "backspace") ||
		any("ctrl", "control", "cmd", "command", "meta", "super", "win") && any("w", "q") ||
		any("alt") && any("f4")
}

// breaksLine are the signs that work as Enter, Backspace or Delete in a text, or as a new line.
const breaksLine = "\n\r\v\f\b\x7f\u0085\u2028\u2029"

// Words that say what somebody has to look at first. The commands can have a dash in them.
var (
	commands = words("rm rmdir del erase shred unlink mkfs dd wipefs truncate chmod chown chgrp setfacl remove-item diskpart icacls revoke grant")
	deeds    = words("delete del erase remove wipe format send submit transfer pay purchase buy confirm password overwrite uninstall shutdown unknown rm payment checkout authorize discard destroy publish trash reset " +
		"удалить отправить оплатить очистить купить подтвердить разрешить перевести опубликовать перезаписать")
	parts = strings.Fields("删除 清空 支付 转账 发送 确认 提交 覆盖") // of a text without spaces
)

func words(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

func needsText(text string) bool {
	if strings.ContainsAny(text, breaksLine) {
		return true
	}
	text = strings.ToLower(text)
	has := func(list map[string]bool, inWord func(rune) bool) bool {
		return slices.ContainsFunc(strings.FieldsFunc(text, func(r rune) bool { return !inWord(r) }), func(w string) bool { return list[w] })
	}
	return has(commands, func(r rune) bool {
		return r == '-' || r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
	}) ||
		has(deeds, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) ||
		slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(text, p) })
}
