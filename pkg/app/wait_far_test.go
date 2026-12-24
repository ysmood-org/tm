//go:build unix

package app_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
)

// moves waits until the dots after text, on the screen, have been seen at two
// of their frames: sooner than the server gives up on the machine, 10 seconds,
// until when a menu that waits for it itself would be stuck.
func (tm *term) moves(text string) {
	tm.Helper()

	seen, from := map[string]bool{}, time.Now()

	screen := tm.waitScreen(func(v *vt) bool {
		if _, after, ok := strings.Cut(v.visible(), text); ok {
			seen[after[:min(3, len(after))]] = true
		}

		return len(seen) > 1
	})
	tm.Desc("the dots after %q must move: %v, in %s", text, seen, screen.visible()).Gt(len(seen), 1)
	tm.Desc("the menu must not wait for the machine itself").Lt(time.Since(from), 8*time.Second)
}

// While another machine takes its time to answer, the menu says what it waits
// for with moving dots rather than freeze, and esc gives it up; once the
// machine answers, the menu goes on. A history says that it is loading.
func TestSlowMachine(t *testing.T) {
	a, b, addr := sharedPair(t)
	connect(a, b, addr)

	b.env = append(b.env, config.EnvNamespace+"="+a.ns)

	tm := b.start()
	tm.must("aaa")

	thaw := a.freezeServer()

	tm.write("\t") // Ctrl-I, as most terminals send it
	tm.moves("asking about aaa")

	tm.write(keyEsc)
	screen := tm.waitScreen(func(v *vt) bool { return !strings.Contains(v.visible(), "asking about") })
	b.Desc("esc gives it up, not the menu: %s", screen.visible()).Has(screen.visible(), renameRow)
	b.False(strings.Contains(screen.visible(), "asking about"))

	mark := tm.mark()
	tm.write("\t")
	tm.moves("asking about aaa")
	thaw()
	tm.mustFromRemote(mark, "Session aaa")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, renameRow)
	tm.quiet()

	mark = tm.mark()
	tm.write("/history" + keyEnter)
	tm.mustFrom(mark, "Show history of:")

	thaw = a.freezeServer()

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "q: go back")
	tm.moves(": loading")
	thaw()
	tm.mustFromRemote(mark, "/: search")

	tm.quitPage("Show history of: ")
	tm.write(keyEsc)
	tm.waitExit()
}
