//go:build unix

package app_test

import (
	"strconv"
	"strings"
	"testing"
)

// TestStatusShowsSessions opens /status in the real binary over a live session:
// it opens in the pager, where the overview counts the session as running and its
// row carries the pid its worker recorded. Leaving the pager returns to the menu.
func TestStatusShowsSessions(t *testing.T) {
	e := setupTM(t)
	pid := strconv.Itoa(e.spawn("alpha"))

	tm := e.start()
	tm.must("alpha")

	mark := tm.mark()
	tm.write("status" + keyEnter) // fuzzy-filter to /status and run it
	tm.mustFrom(mark, "tm - status")

	row := func(v *vt) string {
		for ln := range strings.SplitSeq(v.visible(), "\n") {
			if strings.Contains(ln, "alpha") && strings.Contains(ln, pid) {
				return ln
			}
		}

		return ""
	}

	// The default namespace is named after the machine.
	def, err := e.st.GetNamespace(e.ns)
	e.E(err)

	running := "1 running, 1 in " + def.Name

	screen := tm.waitScreen(func(v *vt) bool {
		return strings.Contains(v.visible(), running) && row(v) != ""
	})
	e.Desc("status page: %s", screen.visible()).Has(screen.visible(), running)
	e.Desc("status page: %s", screen.visible()).Has(row(screen), " B") // a disk usage column

	mark = tm.mark()
	tm.write("q") // back to the menu
	tm.mustFrom(mark, renameRow)

	tm.write(keyCtrlC)
	tm.waitExit()
}

// TestHelpOnShortTerminal opens /help on a terminal shorter than the help. The
// menu renders inline, and an inline view taller than the terminal loses its top
// rows, so /help opens in the pager instead: its title and first section are on
// screen, the rest a scroll away.
func TestHelpOnShortTerminal(t *testing.T) {
	e := setupTM(t)
	e.rows = 20 // the menu fits; the help, near 40 rows, does not

	tm := e.start()
	tm.must(renameRow)

	mark := tm.mark()
	tm.write("help" + keyEnter)
	tm.mustFrom(mark, "tm - help")
	tm.mustFrom(mark, "fuzzy-filter the list") // the first section, Keys

	mark = tm.mark()
	tm.write("G") // to the end
	tm.mustFrom(mark, "version")

	mark = tm.mark()
	tm.write("q") // back to the menu
	tm.mustFrom(mark, renameRow)

	tm.write(keyEsc)
	tm.waitExit()
}
