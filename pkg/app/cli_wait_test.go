//go:build unix

package app_test

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The command that waits, and the flags that say for what.
const (
	cliWait    = "wait"
	cliFor     = "--for"
	cliIdle    = "--idle"
	cliDone    = "--done"
	cliTimeout = "--timeout"
)

// A send waits for what the command prints, not for the command it typed,
// which holds what is waited for too; and it gives back what was printed.
func TestSendWaitsForOutput(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)

	start := time.Now()
	out := e.tmRun(cliSession, cliSend, sessA, cliEnter, "sleep 1; echo done", cliFor, "done")
	e.Gt(time.Since(start), 900*time.Millisecond)
	e.Has(out, "sleep 1; echo done\n")
	tm.must("done\r\n")

	// By the line: ^ is the start of any of them.
	out = e.tmRun(cliSession, cliSend, sessA, cliEnter, `printf 'first\nok  pkg/a\n'`, cliFor, "^ok")
	e.Has(out, "first\nok  pkg/a\n")

	// Printed before the wait began, it is not what the wait is for.
	said, code := e.tmFails(cliSession, cliWait, sessA, cliFor, "pkg/a", cliTimeout, "1s")
	e.Eq(code, 124)
	e.Has(said, "timed out after 1s: what was waited for didn't come")

	// What was printed by the time it gave up is still given.
	said, code = e.tmFails(cliSession, cliSend, sessA, cliEnter, "echo SO$((40+2))FAR; sleep 300",
		cliFor, "never", cliTimeout, "1s")
	e.Eq(code, 124)
	e.Has(said, "SO42FAR\n")

	e.tmRun(cliSession, cliKey, sessA, "ctrl-c", cliDone)

	// A wait of its own sees what another command types.
	wait := exec.Command(e.bin, cliSession, cliWait, sessA, cliFor, "^LATER")
	wait.Env = e.env

	var got strings.Builder

	wait.Stdout = &got
	e.E(wait.Start())

	waited := make(chan error, 1)
	go func() { waited <- wait.Wait() }()

	for over := false; !over; {
		e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo LATER")

		select {
		case err := <-waited:
			e.E(err)

			over = true
		case <-time.After(settle):
		}
	}

	// The wait may have begun on the very line that was printed.
	e.Has("\n"+got.String(), "\nLATER\n")
}

// A wait is over when the session goes quiet, when its command is over though
// it printed nothing, or when the session ends.
func TestSendWaitsForQuietAndDone(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	out := e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo a; sleep 2; echo b", cliIdle, "500ms")
	e.Has(out, "\na\n")
	e.False(strings.Contains(out, "\nb\n"))

	e.tmRun(cliSession, cliWait, sessA, cliFor, "^b$")

	start := time.Now()
	out = e.tmRun(cliSession, cliSend, sessA, cliEnter, "sleep 1", cliDone)
	e.Gt(time.Since(start), 900*time.Millisecond)
	e.Has(out, "sleep 1\n"+strings.TrimSpace(testPrompt))

	// A builtin never takes the terminal from the shell.
	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "cd /", cliDone), "cd /\n")

	said, code := e.tmFails(cliSession, cliSend, sessA, cliEnter, "exit", cliFor, "never")
	e.Eq(code, 1)
	e.Has(said, "the session ended")
}

// What is matched is logical lines: one the terminal wrapped is matched
// whole. In a full-screen app it is the screen, once it changed: what it
// showed before the wait doesn't end it.
func TestWaitMatchesLinesAndScreens(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	// Nobody is attached: the session is 80 columns wide, and this line is 87.
	out := e.tmRun(cliSession, cliSend, sessA, cliEnter, `printf '%070d BUILD OK\n' 0; echo end`, cliFor, "0 BUILD OK$")
	e.Has(out, strings.Repeat("0", 70)+" BUILD OK\n")

	app := `printf '\033[?1049h\033[HREADY\n'; read x; printf '\033[2J\033[HREADY again\n'; read y; printf '\033[?1049l'`
	e.Eq(e.tmRun(cliSession, cliSend, sessA, cliEnter, app, cliFor, "^READY"), "READY\n")

	_, code := e.tmFails(cliSession, cliWait, sessA, cliFor, "READY", cliTimeout, "1s")
	e.Eq(code, 124)

	e.Eq(e.tmRun(cliSession, cliKey, sessA, "enter", cliFor, "READY again"), "READY again\n")
	e.tmRun(cliSession, cliKey, sessA, "enter", cliDone)
}

// Much text typed into a program that prints what it reads all arrives, and
// the session still answers; much text printed during a wait is given by its
// end, which the command says.
func TestSendAndWaitLargeText(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "cat", cliIdle, "300ms")
	e.tmStdin(strings.Repeat(strings.Repeat("x", 63)+"\n", 1600), cliSession, cliSend, sessA, cliEnter)
	e.tmRun(cliSession, cliKey, sessA, "ctrl-d", cliDone)

	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo ALIVE$((40+2))", cliFor, "ALIVE42"), "ALIVE42\n")

	// seq prints near 600 KiB.
	out := e.tmRun(cliSession, cliSend, sessA, cliEnter, "seq 1 100000", cliDone)
	e.Has(out, "this is the end of what the session printed")
	e.Has(out, "\n99999\n100000\n")
	e.False(strings.Contains(out, "\n1\n2\n3\n"))
	e.Lt(len(out), 300<<10)
}

// A session of another machine is typed into and waited on as one here is.
func TestSendToRemoteSession(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err := b.client().Connect(addr)
	b.E(err)

	out := b.tmRun(cliSession, cliSend, cliNS, lab, theirs, cliEnter, "echo REM$((40+2))OTE", cliFor, "REM42OTE")
	b.Has(out, "\nREM42OTE\n")
	b.Has(b.tmRun(cliSession, "read", cliNS, lab, theirs), "\nREM42OTE\n")

	b.Has(b.tmRun(cliSession, cliSend, cliNS, lab, theirs, cliEnter, "sleep 1", cliDone), "sleep 1\n")
}

// What can't be waited for is refused before anything is typed.
func TestWaitUsage(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{cliSession, cliWait, sessA}, "nothing to wait for: give --for, --idle or --done"},
		{
			[]string{cliSession, cliWait, sessA, cliFor, "("},
			"--for takes a regular expression: error parsing regexp: missing closing ): `(`",
		},
		{[]string{cliSession, cliSend, sessA, "x", cliFor, "["}, "--for takes a regular expression"},
		{[]string{cliSession, cliWait, sessA, cliIdle, "-1s"}, "--idle takes how long"},
		{[]string{cliSession, cliWait, sessA, cliDone, cliTimeout, "0"}, "--timeout takes how long"},
		{[]string{cliSession, cliWait}, "tm session wait takes <session>"},
		{[]string{cliSession, cliWait, sessA, "x", cliDone}, "tm session wait takes <session>"},
	} {
		said, code := e.tmFails(c.args...)
		e.Desc("%q: %s", c.args, said).Eq(code, 2)
		e.Has(said, c.says)
	}

	// Nothing was typed.
	e.False(strings.Contains(e.tmRun(cliSession, "read", sessA), "x"))
}

// `tm session read --screen` prints what the session's screen shows now: a
// full-screen app's screen, which no history has, and no more lines than the
// screen is tall.
func TestSessionReadScreen(t *testing.T) {
	e := setupTM(t)
	e.rows = 10
	e.spawn(sessA)

	// On a terminal ten rows tall, which is then how tall the session is.
	tm := e.startCmd(e.bin, cliSession, "attach", sessA)
	tm.must(testPrompt)
	tm.quiet()

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "seq 1 30", cliDone)

	out := e.tmRun(cliSession, "read", sessA, "--screen")
	e.Has(out, "\n30\n"+strings.TrimSpace(testPrompt)+"\n")
	e.False(strings.Contains(out, "\n20\n"))
	e.Eq(strings.Count(out, "\n"), 10)

	app := `printf '\033[?1049h\033[H\033[31mALT SCREEN UP\033[0m\n'; read x; printf '\033[?1049l'`
	e.tmRun(cliSession, cliSend, sessA, cliEnter, app, cliFor, "ALT SCREEN UP")

	e.Eq(e.tmRun(cliSession, "read", sessA, "--screen"), "ALT SCREEN UP\n")
	e.Has(e.tmRun(cliSession, "read", sessA, "--screen", "--color"), "\x1b[31mALT SCREEN UP")
	// The history has the command that drew it, not what it drew.
	e.False(strings.Contains(e.tmRun(cliSession, "read", sessA), "\nALT SCREEN UP\n"))

	e.tmRun(cliSession, cliKey, sessA, "enter", cliDone)
	e.Has(e.tmRun(cliSession, "read", sessA, "--screen"), "\n30\n")
}

// Of several things waited for, the first to come ends the wait: a command that
// is over is not waited on for the output it never printed, and one that failed
// is over like any other.
func TestWaitForFirst(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo a", cliDone, cliFor, "never"), "\na\n")
	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo b; sleep 300", cliDone, cliFor, "^b$"), "\nb\n")

	// It is still under way, so it isn't over: a wait says so in time.
	said, code := e.tmFails(cliSession, cliWait, sessA, cliDone, cliTimeout, "500ms")
	e.Desc("%s", said).Eq(code, 124)

	e.tmRun(cliSession, cliKey, sessA, "ctrl-c", cliDone)
	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "false", cliDone), "false\n")

	// With nothing running there is nothing to wait for.
	e.tmRun(cliSession, cliWait, sessA, cliDone)
}

// What a program prints after it cleared the screen is waited for as any output
// is: one that watches files, as tsc --watch and vite do, clears it each time,
// some by a reset of the terminal.
func TestWaitAcrossClears(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	for _, clr := range []string{`\033c`, `\033[2J\033[3J\033[H`} {
		// It prints how many builds it did, with blank lines below, when it starts
		// and at each line it reads.
		watcher := `n=40; while n=$((n+1)); do printf '` + clr + `build %d ok\n\n\n' $n; read x || break; done`

		out := e.tmRun(cliSession, cliSend, sessA, cliEnter, watcher, cliFor, "^build 41 ok$")
		e.Desc("%s: %s", clr, out).Has(out, "build 41 ok\n")

		out = e.tmRun(cliSession, cliKey, sessA, "enter", cliFor, "^build 42 ok$")
		e.Desc("%s: %s", clr, out).Has(out, "build 42 ok\n")

		// What it showed before the wait doesn't end it.
		_, code := e.tmFails(cliSession, cliWait, sessA, cliFor, "build 42", cliTimeout, "300ms")
		e.Eq(code, 124)

		e.tmRun(cliSession, cliKey, sessA, "ctrl-c", cliDone)
	}

	e.Has(e.tmRun(cliSession, "read", sessA, "--lines", "0"), "build 41 ok\n")
}

// ended is how a tm that ran beside the test ended.
type ended struct {
	out  string
	code int
}

// tmBeside starts tm with args beside the test, and says how it ended once it
// has.
func (e *tmEnv) tmBeside(args ...string) chan ended {
	e.Helper()

	cmd := exec.Command(e.bin, args...)
	cmd.Env = e.env

	var out strings.Builder

	cmd.Stdout, cmd.Stderr = &out, &out
	e.E(cmd.Start())

	done := make(chan ended, 1)

	go func() {
		_ = cmd.Wait()
		done <- ended{out.String(), cmd.ProcessState.ExitCode()}
	}()

	return done
}

// Several waits on one session each see what they wait for, and a session
// killed under them ends them all with status 1.
func TestWaitsSideBySide(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	// begun starts a send that waits for re, and returns once its wait has
	// begun: it does before the text is typed, so what that prints says so.
	begun := func(name, re string) chan ended {
		e.Helper()

		done := e.tmBeside(cliSession, cliSend, sessA, cliEnter, "echo "+name+"$((40+2))", cliFor, re)
		e.True(gone(func() bool { return strings.Contains(e.tmRun(cliSession, "read", sessA), "\n"+name+"42\n") }))

		return done
	}

	first, second := begun("FIRST", "^PING42$"), begun("SECOND", "PING4.$")

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo PING$((40+2))")

	for _, w := range []chan ended{first, second} {
		got := <-w
		e.Desc("%s", got.out).Eq(got.code, 0)
		e.Has(got.out, "\nPING42\n")
	}

	first, second = begun("THIRD", "never"), begun("FOURTH", "never")

	e.tmRun(cliSession, "kill", sessA)

	for _, w := range []chan ended{first, second} {
		got := <-w
		e.Desc("%s", got.out).Eq(got.code, 1)
		e.Has(got.out, "the session ended")
	}
}
