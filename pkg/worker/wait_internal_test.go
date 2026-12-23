package worker

// When a command is over turns on moments too short to stage with a real shell
// (see wait.over), so it is tested here with times made up.

import (
	"testing"
	"time"

	"github.com/ysmood/got"
)

// A command is over once the shell has had its terminal back for doneQuiet with
// nothing printed, however long the command itself had printed nothing: its
// prompt is still to come.
func TestWaitOver(t *testing.T) {
	g := got.T(t)

	const ms = time.Millisecond

	start := time.Now()
	wt := &wait{back: start}

	// check is one look, at a time since the wait began, at a session that
	// printed last at printed.
	check := func(at, printed time.Duration, has, over bool) {
		g.Helper()
		g.Eq(wt.over(has, at-printed, start.Add(at)), over)
	}

	// The shell is starting what was typed, which then runs, printing nothing.
	check(20*ms, 0, true, false)
	check(40*ms, 0, false, false)
	check(1000*ms, 0, false, false)

	// It has its terminal back, and is yet to print its prompt; then it did.
	check(1020*ms, 0, true, false)
	check(1180*ms, 0, true, false)
	check(1200*ms, 1190*ms, true, false)
	check(1380*ms, 1190*ms, true, false)
	check(1390*ms, 1190*ms, true, true)

	// A command that never takes the terminal, a builtin, is over once quiet; so
	// is one after which the shell prints nothing.
	wt = &wait{back: start}

	check(180*ms, 0, true, false)
	check(200*ms, 0, true, true)

	wt = &wait{back: start}

	check(500*ms, 0, false, false)
	check(680*ms, 0, true, false)
	check(700*ms, 0, true, true)
}
