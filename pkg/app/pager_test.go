//go:build unix

package app_test

import (
	"strings"
	"testing"
)

// styledEnv has tm draw colors and what a search found in reverse: with no TERM,
// which the test environment may have none of, it draws plain text.
const styledEnv = "TERM=xterm-256color"

// The pager opens over a session on a screen of its own, with no less to find:
// the start of /help is on a terminal too short for it, a search goes to the
// rest, and leaving it gives back the menu, and the session's screen and keys.
func TestPagerOverSession(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa")
	e.env = append(e.env, styledEnv, "PATH="+t.TempDir())
	e.rows = 20

	tm := e.attachRelay("aaa")
	tm.run("BEFORE")
	tm.menu()

	mark := tm.mark()
	tm.write("help" + keyEnter)
	tm.mustFrom(mark, "tm - help")
	tm.mustFrom(mark, "fuzzy-filter the list") // the first section, Keys
	tm.mustFrom(mark, "/: search | q: go back")
	tm.False(strings.Contains(tm.since(mark), "github.com")) // the last one, About

	mark = tm.mark()
	tm.write("/GITHUB.com" + keyEnter)
	tm.mustFrom(mark, "not found further down: GITHUB.com | N: search up")

	mark = tm.mark()
	tm.write("/github.com" + keyEnter)
	tm.mustFrom(mark, "\x1b[7mgithub.com")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, sessionHint)
	tm.Has(tm.since(mark), "\x1b[?1049l")
	tm.quiet()

	tm.resume()
	tm.run("AFTER")

	tm.detach()
	tm.waitExit()
}

// The history of a session that has none, as one just cleared, is a page with
// nothing on it, which a search and every move leave as it is.
func TestPagerEmptyHistory(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)
	e.env = append(e.env, styledEnv)
	e.tmRun(cliSession, "clear", sessA)

	tm := e.start()
	tm.must(menuRow)

	chooser := tm.mark()
	tm.write("/hi" + keyEnter)
	tm.mustFrom(chooser, sessA)

	mark := tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "q: go back")

	mark = tm.mark()
	tm.write("G j k g/x" + keyEnter)
	tm.mustFrom(mark, "not found further down: x")

	tm.quitPage("Show history of: ")
	tm.write(keyEsc)
	tm.waitExit()
}

// A terminal resized while a page is open wraps it anew, and the session the
// page was opened over is as large as the terminal once it is back.
func TestPagerResized(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)
	e.env = append(e.env, styledEnv)

	tm := e.attachRelay(sessA)
	tm.run("BEFORE")
	tm.menu()

	mark := tm.mark()
	tm.write("help" + keyEnter)
	tm.mustFrom(mark, "q: go back")

	for _, size := range [][2]int{{60, 12}, {30, 6}, {140, 30}} {
		mark = tm.mark()
		tm.resize(size[0], size[1])
		tm.mustFrom(mark, "\x1b[") // it draws
		tm.quiet()

		v := newVT(size[1], size[0])
		v.feed([]byte(tm.since(mark)))
		tm.Desc("%v: %s", size, v.screen()).Has(v.screen(), "tm - help")
		tm.Desc("%v: %s", size, v.screen()).Has(strings.Join(strings.Fields(v.screen()), " "), "go back")
	}

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, sessionHint)
	tm.quiet()
	tm.resume()
	tm.size("AFTER", "30x140")

	tm.detach()
	tm.waitExit()
}

// A session that ends while its history is paged, over it, is still paged; the
// page leads back to a menu that is over no session.
func TestPagerSessionEnds(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)
	e.env = append(e.env, styledEnv)

	tm := e.attachRelay(sessA)
	tm.run("BEFORE")
	tm.menu()

	chooser := tm.mark()
	tm.write("/hi" + keyEnter)
	tm.mustFrom(chooser, currentHint)

	mark := tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "q: go back")

	e.tmRun(cliSession, "kill", sessA)
	e.True(e.recordGone(sessA))

	mark = tm.mark()
	tm.write("/before-42" + keyEnter)
	tm.mustFrom(mark, "\x1b[7mBEFORE-42")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, menuRow)
	tm.quiet()

	mark = tm.mark()
	tm.write(keyEsc)
	tm.mustFrom(mark, menuRow)
	tm.quiet()

	screen := tm.screen().screen()
	e.Desc("%s", screen).False(strings.Contains(screen, sessionHint))

	tm.write(keyEsc)
	tm.waitExit()
}

// Closing the terminal with a page open ends that tm, and nothing else.
func TestTerminalClosedInPager(t *testing.T) {
	e := setupTM(t)
	pid := e.spawn(sessA)
	e.env = append(e.env, styledEnv)

	tm := e.attachRelay(sessA)
	tm.menu()

	mark := tm.mark()
	tm.write("help" + keyEnter)
	tm.mustFrom(mark, "q: go back")
	tm.hangUp()

	e.True(alive(pid))

	again := e.attachRelay(sessA)
	again.run("STILL-HERE")
	again.detach()
	again.waitExit()
}
