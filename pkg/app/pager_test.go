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
