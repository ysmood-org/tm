//go:build unix

package app_test

import (
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
)

// What is done to a session from elsewhere — a script, an agent, another
// terminal — while a terminal is attached to it.

// A session killed from elsewhere takes the terminals attached to it back to
// their menus, where its row is gone and the others can be picked.
func TestKillAttachedSession(t *testing.T) {
	e := setupTM(t)
	pid := e.spawn(sessA)
	e.spawn(sessB)

	first, second := e.attachRelay(sessA), e.attachRelay(sessA)
	marks := []int{first.mark(), second.mark()}

	e.tmRun(cliSession, "kill", sessA)
	e.True(e.recordGone(sessA))
	e.True(pidGone(pid))

	for i, tm := range []*term{first, second} {
		tm.mustFrom(marks[i], exitedSess)
		tm.mustFrom(marks[i], menuRow)
		tm.mustMenu(func(menu string) bool {
			return strings.Contains(menu, sessB) && !strings.Contains(menu, sessA)
		}, "list bbb alone")

		tm.enter(sessB)
		tm.must(testPrompt)
		tm.detach()
		tm.waitExit()
	}
}

// The shell's exit typed in one terminal ends the session in the other too.
func TestExitWithTwoTerminals(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	first, second := e.attachRelay(sessA), e.attachRelay(sessA)
	mark := second.mark()

	first.write("exit" + keyEnter)
	second.mustFrom(mark, exitedSess)
	second.mustFrom(mark, menuRow)

	for _, tm := range []*term{first, second} {
		tm.must(menuRow)
		tm.write(keyEsc)
		tm.waitExit()
	}
}

// A session killed from elsewhere while the menu is open over it: leaving the
// menu goes to the top-level one, not to a session that is gone.
func TestKillSessionUnderMenu(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.menu()
	tm.quiet()

	e.tmRun(cliSession, "kill", sessA)
	e.True(e.recordGone(sessA))

	mark := tm.mark()
	tm.write(keyEsc)
	tm.mustFrom(mark, menuRow)
	tm.quiet()

	screen := tm.screen().visible()
	e.Desc("%s", screen).Has(screen, "namespace:")
	e.Desc("%s", screen).False(strings.Contains(screen, sessionHint))

	tm.write(keyEsc)
	tm.waitExit()
}

// A session renamed from elsewhere keeps its terminal, and the menu opened over
// it says its new name.
func TestRenameAttachedSession(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	e.tmRun(cliSession, "rename", sessA, "new name")
	tm.run("RENAMED")

	mark := tm.menu()
	tm.mustFrom(mark, sessionHint+" new name |")
	tm.detachFromMenu()
	tm.waitExit()
}

// A namespace dropped from elsewhere leaves its session's terminal be: the
// session moved to the default namespace, still running, and is picked there.
func TestDropNamespaceOfAttachedSession(t *testing.T) {
	e := setupTM(t)
	work := e.namespace(nsWork)

	_, err := e.client().CreateSession(proto.CreateSession{ID: sessA, NS: work, Name: sessA, Shell: testShell})
	e.E(err)

	tm := e.startCmd(e.bin, cliSession, "attach", sessA)
	tm.must(testPrompt)
	tm.run("BEFORE")

	e.tmRun(cliNamespace, "drop", nsWork)
	tm.run("AFTER")

	tm.detach()
	tm.waitExit()

	e.Has(e.tmRun(cliSession, cliList, cliNS, e.ns), sessA)

	tm = e.attachRelay(sessA)
	tm.must("AFTER-42")
	tm.detach()
	tm.waitExit()
}

// A session's history cleared from elsewhere leaves the session running, and
// what it prints next is its history.
func TestClearAttachedSession(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.run("BEFORE")

	e.tmRun(cliSession, "clear", sessA)
	tm.run("AFTER")

	out := e.tmRun(cliSession, "read", "--lines", "0", sessA)
	e.Has(out, "AFTER-42\n")
	e.False(strings.Contains(out, "BEFORE"))

	tm.detach()
	tm.waitExit()
}

// A tm run in a session whose namespace was dropped works where the session is
// now, in the default namespace, though the shell still has the id of the one it
// was started in: it makes no namespace called that. One renamed is still it.
func TestCommandsInDroppedNamespace(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	work := e.namespace(nsWork)
	e.spawn(sessB)

	_, err := c.CreateSession(proto.CreateSession{ID: sessA, NS: work, Name: sessA, Shell: testShell})
	e.E(err)

	inside := func(args string) string {
		e.Helper()

		return e.tmRun(cliSession, cliSend, sessA, cliEnter, e.bin+" "+args, cliDone)
	}

	e.tmRun(cliNamespace, "rename", nsWork, "job")
	e.Has(strings.Fields(inside("session list")), "job")

	e.tmRun(cliNamespace, "drop", "job")

	out := inside("session list")
	e.Has(out, sessA)
	e.Has(out, sessB)
	inside("session new --name made-inside")
	inside("status")

	sessions, err := c.Sessions(e.ns)
	e.E(err)
	e.Len(sessions, 3)

	// The menu, too, and it switches the terminal to a session there.
	tm := e.attachRelay(sessA)
	mark := tm.innerTM()
	tm.mustFrom(mark, sessionHint+" "+sessA)
	tm.switchTo(sessB)
	tm.quiet()
	tm.detach()
	tm.waitExit()

	list, err := c.Namespaces()
	e.E(err)
	e.Len(list, 1)
}
