//go:build unix

package app_test

import "testing"

// Ctrl-Z, Ctrl-Y and Ctrl-_, as a terminal sends them, undo and redo what is
// typed in the menu's filter and in a prompt: the first doesn't suspend tm.
func TestUndoKeysInMenu(t *testing.T) {
	const undo, redo, shellUndo = "\x1a", "\x19", "\x1f"

	e := setupTM(t)
	e.spawn("aaa")

	tm := e.start()
	tm.must(renameRow)

	for _, key := range []string{undo, shellUndo} {
		mark := tm.mark()
		tm.write("qqqq")
		tm.mustFrom(mark, "No matches.")

		mark = tm.mark()
		tm.write(key)
		tm.mustFrom(mark, renameRow)
	}

	mark := tm.mark()
	tm.write(redo)
	tm.mustFrom(mark, "No matches.")
	tm.write(undo)

	// The name proposed comes back, and replaces what was typed over it.
	tm.quiet()
	chooser := tm.mark()
	tm.write("rs" + keyEnter)
	tm.mustFrom(chooser, renamePick)

	prompt := tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(prompt, renameTo)

	tm.write("\x15" + "gone" + undo + undo) // Ctrl-U first
	tm.quiet()

	mark = tm.mark()
	tm.write("-b" + keyEnter)
	tm.mustFrom(mark, "aaa -> aaa-b")

	tm.write(keyEsc)
	tm.waitExit()
}
