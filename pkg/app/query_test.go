//go:build unix

package app_test

import (
	"strings"
	"testing"
)

// Terminal.app prints the last character of a query for a mode ("\x1b[?2048$p")
// it doesn't know. Programs know to spare it the query by its TERM_PROGRAM, but a
// session's says tm, so lazygit, which asks about four as it starts, left a
// "pppp" at the prompt. tm keeps them from that terminal, and from no other.
func TestModeQueriesKeptFromTerminalApp(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa")

	const (
		query = "\x1b[?2048$p"
		ask   = `printf 'Q1\033[?2048$p\033[?1000$pQ2\n'`
	)

	attach := func(program string) *term {
		tm := e.startIn("", []string{"TERM_PROGRAM=" + program}, e.bin)
		tm.enter("aaa")
		tm.must(testPrompt)

		return tm
	}

	mac, other := attach("Apple_Terminal"), attach("ghostty")

	mac.write(ask + keyEnter)
	mac.must("Q1Q2")
	other.must("Q1" + query + "\x1b[?1000$pQ2")

	e.False(strings.Contains(mac.out.String(), query))
}
