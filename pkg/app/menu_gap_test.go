//go:build unix

package app_test

import (
	"strings"
	"syscall"
	"testing"
)

// freezeServer stops the server's process where it is, so that what tm asks it
// goes unanswered, as over a slow link to another machine, until thaw.
func (e *tmEnv) freezeServer() (thaw func()) {
	e.Helper()

	pid := e.serverPID()
	thaw = func() { _ = syscall.Kill(pid, syscall.SIGCONT) }

	e.E(syscall.Kill(pid, syscall.SIGSTOP))
	e.Cleanup(thaw) // before the harness asks it to stop

	return thaw
}

// Ctrl-\ pressed again before the menu the first one opens is up, which takes
// a while over a slow link, is the menu's, like one pressed after: the terminal
// must not take it for its own quit key, which would end tm with a stack trace.
func TestMenuKeyAgainBeforeMenuIsUp(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa")

	tm := e.attachRelay("aaa")
	thaw := e.freezeServer()

	mark := tm.mark()
	tm.send(keyMenu)
	tm.send(keyMenu)
	thaw()

	// In the menu over a session it is /detach-session.
	tm.mustFrom(mark, detachedMsg)
	tm.mustFrom(mark, menuRow)

	tm.Desc("the key must not be echoed over the session's screen: %q", tm.since(mark)).
		False(strings.Contains(tm.since(mark), `^\`))

	tm.write(keyEsc)
	tm.waitExit()
	tm.mustFrom(mark, exitedMsg)
}

// What is typed before the menu is up is typed into the menu, Enter included.
func TestTypeBeforeMenuIsUp(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa", "bbb")

	tm := e.attachRelay("aaa")
	thaw := e.freezeServer()

	mark := tm.mark()
	tm.send(keyMenu)
	tm.send("bbb" + keyEnter)
	thaw()

	tm.mustFrom(mark, switchedMsg)

	tm.write("echo WHO=$TM_SESSION" + keyEnter)
	tm.must("WHO=bbb")

	tm.detach()
	tm.waitExit()
}

// Ctrl-\ in the pager is not the terminal's quit key either.
func TestMenuKeyInPager(t *testing.T) {
	e := setupTM(t)
	e.env = append(e.env, pagerEnv)
	e.rows = 20 // the help's list of commands, which the menu has too, is below

	tm := e.start()
	tm.must(renameRow)

	mark := tm.mark()
	tm.write("help" + keyEnter)
	tm.mustFrom(mark, "tm - help")
	tm.quiet()

	tm.send(keyMenu)

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, renameRow)

	tm.write(keyEsc)
	tm.waitExit()
}

// tm leaves the terminal as it found it.
func TestTerminalModesRestored(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa")

	tm := e.startCmd(testShell, "-c", `echo "BEFORE=$(stty -g)."; `+e.bin+`; echo "AFTER=$(stty -g)."`)
	tm.enter("aaa")
	tm.must(testPrompt)
	tm.detach()
	tm.waitExit()

	modes := func(name string) string {
		_, after, _ := strings.Cut(tm.out.String(), name+"=")
		val, _, _ := strings.Cut(after, ".")

		return val
	}

	tm.must("AFTER=")
	tm.Neq(modes("BEFORE"), "")
	tm.Eq(modes("AFTER"), modes("BEFORE"))
}
