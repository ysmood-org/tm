package worker

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file turns the names `tm session key` takes into what a terminal sends
// for those keys, in the encoding terminals have always used. The kitty
// keyboard protocol is not spoken, even to a program that asked for it: the
// keys named here reach such a program in the old encoding, which it reads
// too, and the worker has the names, so it can learn the new one without a
// change to the protocol.

// Modifiers of a key, as xterm numbers them: a modified key carries one more
// than their sum.
const (
	modShift = 1 << iota
	modAlt
	modCtrl
)

// keySeq is how a named key is sent: after CSI, either a letter, which a
// modifier is put before as "1;m", or a number and "~".
type keySeq struct {
	final byte // 'A' for up; '~' for a numbered key
	num   int  // the number of a '~' key
	ss3   bool // sent after SS3 when unmodified: F1 to F4, always
	// cursor marks the keys DECCKM moves from CSI to SS3 (see termModes.appCursor).
	cursor bool
}

// namedKeys is the keys with a sequence of their own.
var namedKeys = map[string]keySeq{
	"up": {final: 'A', cursor: true}, "down": {final: 'B', cursor: true},
	"right": {final: 'C', cursor: true}, "left": {final: 'D', cursor: true},
	"home": {final: 'H', cursor: true}, "end": {final: 'F', cursor: true},
	"insert": {final: '~', num: 2}, "delete": {final: '~', num: 3},
	"pageup": {final: '~', num: 5}, "pagedown": {final: '~', num: 6},
	"f1": {final: 'P', ss3: true}, "f2": {final: 'Q', ss3: true},
	"f3": {final: 'R', ss3: true}, "f4": {final: 'S', ss3: true},
	"f5": {final: '~', num: 15}, "f6": {final: '~', num: 17}, "f7": {final: '~', num: 18},
	"f8": {final: '~', num: 19}, "f9": {final: '~', num: 20}, "f10": {final: '~', num: 21},
	"f11": {final: '~', num: 23}, "f12": {final: '~', num: 24},
}

// plainKeys is the keys that are one character, and keyAliases the other
// names a key goes by.
var (
	plainKeys = map[string]byte{
		"enter": '\r', "esc": 0x1b, "tab": '\t', "space": ' ', "backspace": 0x7f,
	}
	keyAliases = map[string]string{
		"return": "enter", "escape": "esc", "del": "delete", "ins": "insert",
		"pgup": "pageup", "pgdn": "pagedown", "bs": "backspace",
	}
)

// CheckKeys reports the first of keys that names no key, so a command can
// refuse it before anything is typed.
func CheckKeys(keys []string) error {
	for _, k := range keys {
		if _, err := encodeKey(k, false); err != nil {
			return err
		}
	}

	return nil
}

// encodeKey is what a terminal sends for the key name names: a key's name or
// a single character, after any of "ctrl-", "alt-" and "shift-". appCursor
// says the session's program switched the cursor keys to their application
// sequences.
func encodeKey(name string, appCursor bool) ([]byte, error) {
	bad := errors.New("not a key: " + name + " (a key is named as in enter, esc, tab, up, f5, ctrl-c, alt-x)")

	key, mods := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), "+", "-")), 0

	// A lone "-" or "+" is that character, and "ctrl--" is Ctrl with it.
	if strings.TrimSpace(name) == "+" {
		key = "+"
	}

	for {
		rest, mod := "", 0

		for prefix, m := range map[string]int{"ctrl-": modCtrl, "alt-": modAlt, "shift-": modShift} {
			if r, ok := strings.CutPrefix(key, prefix); ok && r != "" {
				rest, mod = r, m
			}
		}

		if mod == 0 {
			break
		}

		key, mods = rest, mods|mod
	}

	if alias, ok := keyAliases[key]; ok {
		key = alias
	}

	if seq, ok := namedKeys[key]; ok {
		return seq.encode(mods, appCursor), nil
	}

	if b, ok := plainKeys[key]; ok {
		return encodePlain(b, mods, bad)
	}

	if r, size := utf8.DecodeRuneInString(key); size == len(key) && r != utf8.RuneError && !unicode.IsControl(r) {
		// The case typed is the case meant, which lowering the name lost.
		orig, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(name))
		if unicode.ToLower(orig) == r {
			r = orig
		}

		return encodeRune(r, mods, bad)
	}

	return nil, bad
}

// encode is the sequence of a named key with modifiers mods.
func (k keySeq) encode(mods int, appCursor bool) []byte {
	if mods == 0 {
		switch {
		case k.final == '~':
			return []byte("\x1b[" + strconv.Itoa(k.num) + "~")
		case k.ss3, k.cursor && appCursor:
			return []byte{0x1b, 'O', k.final}
		}

		return []byte{0x1b, '[', k.final}
	}

	m := strconv.Itoa(mods + 1)

	if k.final == '~' {
		return []byte("\x1b[" + strconv.Itoa(k.num) + ";" + m + "~")
	}

	return []byte("\x1b[1;" + m + string(k.final))
}

// encodePlain is a one-character key with modifiers mods: Alt leads it with
// an escape, and the others exist only where the old encoding has them.
func encodePlain(b byte, mods int, bad error) ([]byte, error) {
	switch {
	case mods&^modAlt == 0:
	case b == '\t' && mods&^modAlt == modShift:
		return altered([]byte("\x1b[Z"), mods), nil
	case b == ' ' && mods&^modAlt == modCtrl:
		b = 0
	case b == 0x7f && mods&^modAlt == modCtrl:
		b = 0x08
	default:
		return nil, bad
	}

	return altered([]byte{b}, mods), nil
}

// encodeRune is the character r with modifiers mods: Shift makes a letter a
// capital, Ctrl makes a letter (or one of @ [ \ ] ^ _ ?) its control
// character, and Alt leads it with an escape.
func encodeRune(r rune, mods int, bad error) ([]byte, error) {
	if mods&modShift != 0 {
		if !unicode.IsLetter(r) {
			return nil, bad
		}

		r = unicode.ToUpper(r)
	}

	if mods&modCtrl != 0 {
		switch c := unicode.ToUpper(r); {
		case c >= '@' && c <= '_':
			r = c & 0x1f //nolint:mnd // the control character of a letter
		case c == '?':
			r = 0x7f
		default:
			return nil, bad
		}
	}

	return altered([]byte(string(r)), mods), nil
}

// altered is seq as Alt sends it, when mods has Alt: after an escape.
func altered(seq []byte, mods int) []byte {
	if mods&modAlt != 0 {
		return append([]byte{0x1b}, seq...)
	}

	return seq
}
