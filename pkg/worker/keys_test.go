package worker

import (
	"testing"

	"github.com/ysmood/got"
)

// A key's name becomes what a terminal sends for it.
func TestEncodeKey(t *testing.T) {
	g := got.T(t)

	for name, want := range map[string]string{
		"enter": "\r", "Return": "\r", "esc": "\x1b", "tab": "\t", "space": " ", "backspace": "\x7f",
		"up": "\x1b[A", "left": "\x1b[D", "home": "\x1b[H", "end": "\x1b[F",
		"delete": "\x1b[3~", "pgup": "\x1b[5~", "pagedown": "\x1b[6~",
		"f1": "\x1bOP", "f5": "\x1b[15~", "F12": "\x1b[24~",
		"ctrl-c": "\x03", "Ctrl+D": "\x04", "ctrl-[": "\x1b", "ctrl-\\": "\x1c", "ctrl-space": "\x00",
		"ctrl-?": "\x7f", "ctrl-backspace": "\x08",
		"alt-x": "\x1bx", "alt-enter": "\x1b\r", "alt-ctrl-c": "\x1b\x03", "ctrl-alt-c": "\x1b\x03",
		"shift-tab": "\x1b[Z", "shift-a": "A", "shift-up": "\x1b[1;2A", "ctrl-right": "\x1b[1;5C",
		"alt-f5": "\x1b[15;3~", "ctrl-shift-f1": "\x1b[1;6P", "ctrl-delete": "\x1b[3;5~",
		"a": "a", "A": "A", "/": "/", "é": "é", "-": "-", "+": "+", "ctrl--": "", "alt--": "\x1b-",
	} {
		seq, err := encodeKey(name, false)
		if want == "" {
			g.Desc("%q", name).Err(err)

			continue
		}

		g.Desc("%q", name).E(err)
		g.Desc("%q", name).Eq(string(seq), want)
	}

	// The cursor keys follow the mode the session's program put them in.
	for name, want := range map[string]string{
		"up": "\x1bOA", "home": "\x1bOH", "ctrl-up": "\x1b[1;5A", "delete": "\x1b[3~", "f1": "\x1bOP",
	} {
		seq, err := encodeKey(name, true)
		g.E(err)
		g.Desc("%q", name).Eq(string(seq), want)
	}

	for _, name := range []string{"", "nope", "ctrl-", "ctrl-enter", "shift-1", "ctrl-1", "f13", "ab", "\x01"} {
		_, err := encodeKey(name, false)
		g.Desc("%q", name).Err(err)
	}

	g.E(CheckKeys([]string{"tab", "ctrl-c"}))
	g.Has(CheckKeys([]string{"up", "hyper-x"}).Error(), "not a key: hyper-x")
}

// Text is typed as a terminal pastes it: between the markers when the program
// takes them, its line ends as Enter sends them, and without the marker that
// would end the paste early.
func TestPasteBytes(t *testing.T) {
	g := got.T(t)

	g.Eq(string(pasteBytes("a\nb\r\nc", false)), "a\rb\rc")
	g.Eq(string(pasteBytes("a\nb", true)), pasteStart+"a\rb"+pasteEnd)
	g.Eq(string(pasteBytes("", true)), "")
	g.Eq(string(pasteBytes("one"+pasteEnd+"\nrm -rf x", true)), pasteStart+"one\rrm -rf x"+pasteEnd)
	// Taking one out must not leave another.
	g.Eq(string(pasteBytes("\x1b[20"+pasteEnd+"1~x", false)), "x")
}
