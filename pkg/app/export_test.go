//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// /export-history saves a session's history to a file: what scrolled off its
// screen and what the screen shows, as plain text or with its colors, in the
// directory picked, under the name proposed from the session's or one typed,
// readable by the user alone. What came of it stays in the scrollback, and a
// file of that name there already is replaced only when asked.
func TestExportHistory(t *testing.T) {
	e := setupTM(t)
	e.spawn("exp")

	// In color, and still on the screen: the echo of the input can't match.
	first := e.attachRelay("exp")
	first.write(`printf '\033[31mEXPORTED-%d\033[0m\n' $((1+1))` + keyEnter)
	first.must("EXPORTED-2")
	first.detach()
	first.waitExit()

	dir := e.shortDir()

	tm := e.start()
	tm.must(menuRow)

	// export saves the history to file, a name typed unless it is the one
	// proposed, with its colors or without.
	export := func(file string, colors, typed, replace bool) {
		tm.Helper()

		mark := tm.mark()
		tm.write("/export" + keyEnter)
		tm.mustFrom(mark, "history of:")

		mark = tm.mark()
		tm.write(keyEnter) // the session
		tm.mustFrom(mark, "as:")

		if colors {
			tm.send(keyDown)
		}

		mark = tm.mark()
		tm.write(keyEnter)
		tm.mustFrom(mark, "to:")

		tm.send(dir + "/")

		mark = tm.mark()
		tm.write(keyEnter)
		tm.mustFrom(mark, "File name:")

		if typed {
			tm.send(filepath.Base(file))
		}

		mark = tm.mark()
		tm.write(keyEnter)

		if replace {
			tm.mustFrom(mark, filepath.Ext(file)+"?") // the end of "Replace <file>?"
			tm.send(keyDown)
			tm.write(keyEnter)
		}

		tm.mustFrom(mark, "tm exported history of")
		tm.mustFrom(mark, ") to "+file)
		tm.mustFrom(mark, menuRow)
	}

	plain := filepath.Join(dir, "exp.txt")
	export(plain, false, false, false)

	text := e.read(plain)
	e.Has(text, "EXPORTED-2\n")
	e.False(strings.Contains(text, "\x1b"))

	info, err := os.Stat(plain)
	e.E(err)
	e.Eq(info.Mode().Perm(), os.FileMode(0o600))

	e.put(plain, "old")
	export(plain, false, false, true)
	e.Has(e.read(plain), "EXPORTED-2\n")

	// With its colors, under the name that says so, and under one typed.
	colored := filepath.Join(dir, "exp.log")
	export(colored, true, false, false)
	e.Has(e.read(colored), "\x1b[31mEXPORTED-2")

	named := filepath.Join(dir, "mine.out")
	export(named, false, true, false)
	e.Has(e.read(named), "EXPORTED-2\n")

	// Nothing temporary is left beside them.
	entries, err := os.ReadDir(dir)
	e.E(err)
	e.Len(entries, 3)

	tm.write(keyEsc)
	tm.waitExit()
}
