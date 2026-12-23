//go:build unix

package app_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gopty "github.com/aymanbagabas/go-pty"
)

// What a user's terminal does to a tm attached to a session — it is closed,
// resized, its keys typed — and what reaches the session of it.

// shows waits until the terminal's last row with anything on it is want: a
// shell's prompt, say, with nothing typed after it.
func (tm *term) shows(want string) {
	tm.Helper()

	screen := tm.waitScreen(func(v *vt) bool {
		return strings.TrimSpace(lastNonEmptyLine(v.visible())) == strings.TrimSpace(want)
	}).visible()

	tm.Desc("%s", screen).Eq(strings.TrimSpace(lastNonEmptyLine(screen)), strings.TrimSpace(want))
}

// hangUp closes the terminal, as closing its window does, and waits for the tm in
// it to leave.
func (tm *term) hangUp() {
	tm.Helper()

	pty, ok := tm.pty.(gopty.UnixPty)
	tm.True(ok)
	tm.E(pty.Master().Close())

	// The goroutine draining the terminal may be in a read, which keeps it open
	// until something is drawn. An error is a terminal closed already.
	_, _ = pty.Slave().WriteString(" ")

	tm.waitExit()
}

// Closing the terminal's window ends the tm in it and nothing else: the
// session runs on, what runs in it too, and another terminal picks it up.
func TestTerminalClosedKeepsSession(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.write("tail -f /dev/null" + keyEnter)
	e.Desc("tail never ran").True(e.runsChild(sessA, "tail"))

	tm.hangUp()

	sess, err := e.client().Session(e.ns, sessA)
	e.E(err)
	e.Eq(sess.Stopped, "")
	e.Desc("the worker must survive the terminal").True(alive(sess.PID))
	e.Desc("tail must survive the terminal").True(e.runsChild(sessA, "tail"))

	again := e.start()
	again.enter(sessA)
	again.must("tail -f /dev/null")
	again.write(keyCtrlC)
	again.run("STILL-HERE")

	again.detach()
	again.waitExit()
}

// The same with the menu open over the session.
func TestTerminalClosedOverMenu(t *testing.T) {
	e := setupTM(t)
	pid := e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.run("BEFORE")
	tm.menu()

	tm.hangUp()

	e.True(alive(pid))

	again := e.attachRelay(sessA)
	again.must("BEFORE-42")
	again.run("AFTER")

	again.detach()
	again.waitExit()
}

// size waits until the session's shell has the terminal as want large, rows by
// columns, asking it again and again under a name of its own: a resize takes a
// moment to get there, and nothing drawn says it has.
func (tm *term) size(name, want string) {
	tm.Helper()
	tm.quiet()

	mark := tm.mark()

	for deadline := time.Now().Add(waitTimeout); time.Now().Before(deadline); {
		tm.write("echo " + name + "=$(stty size | tr ' ' x)" + keyEnter)

		if tm.waitFor(mark, name+"="+want, time.Second) {
			tm.quiet()

			return
		}
	}

	tm.Errorf("the session's terminal never was %s; output: %q", want, tm.since(mark))
}

// resize makes the terminal cols wide and rows tall, as dragging its window
// does.
func (tm *term) resize(cols, rows int) {
	tm.Helper()
	tm.E(tm.pty.Resize(cols, rows))
}

// A session is as large as the terminal attached to it, and follows it: its
// program is told of each resize.
func TestResizeReachesSession(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.size("FIRST", "40x120")

	mark := tm.mark()
	tm.write("trap 'echo GOT_$((40+2))_WINCH' WINCH" + keyEnter)
	tm.mustFrom(mark, testPrompt)
	tm.quiet()

	mark = tm.mark()
	tm.resize(90, 25)
	tm.size("SMALLER", "25x90")
	// Some shells run the trap only once a command after the signal is over.
	tm.run("TRAPPED")
	tm.mustFrom(mark, "GOT_42_WINCH")

	tm.resize(200, 60)
	tm.size("LARGER", "60x200")

	tm.detach()
	tm.waitExit()
}

// A terminal resized while the menu is open over the session: the session is
// as large as the terminal once the menu is left.
func TestResizeOverMenu(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.size("FIRST", "40x120")

	tm.menu()
	tm.resize(100, 30)
	tm.quiet()
	tm.resume()
	tm.size("RESIZED", "30x100")

	tm.detach()
	tm.waitExit()
}

// A session left on a large terminal and picked up on a small one takes the
// small one's size.
func TestReattachOnSmallerTerminal(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.size("LARGE", "40x120")
	tm.detach()
	tm.waitExit()

	e.rows = 20

	tm = e.attachRelay(sessA)
	tm.size("SMALL", "20x120")
	tm.detach()
	tm.waitExit()
}

// What isn't ASCII is typed and shown whole: accents, wide characters, emoji.
func TestTypeUnicode(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	const text = "é-かな-🎉"

	file := e.shortDir() + "/" + text

	tm := e.attachRelay(sessA)
	tm.write("echo '" + text + "' > '" + file + "'; echo WROTE$((40+2))" + keyEnter)
	tm.must("WROTE42")
	e.Eq(e.read(file), text+"\n")

	mark := tm.mark()
	tm.write("cat '" + file + "'; echo READ$((40+2))" + keyEnter)
	tm.mustFrom(mark, "\n"+text+"\r\nREAD42")

	tm.detach()
	tm.waitExit()

	e.Has(e.tmRun(cliSession, "read", sessA), "\n"+text+"\nREAD42\n")
}

// The keys a shell takes for itself get to it: Ctrl-C drops the line typed,
// Ctrl-Z stops the program in front and fg has it back, and Ctrl-D on an empty
// line ends the shell, which goes back to the menu as exit does.
func TestShellKeysReachSession(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessB)

	tm := e.attachRelay(sessB)

	mark := tm.mark()
	tm.write("echo NOT$((40+2))RUN")
	tm.mustFrom(mark, "RUN")
	tm.write(keyCtrlC)
	tm.shows(testPrompt)
	e.False(strings.Contains(tm.since(mark), "NOT42RUN"))

	tm.write("sleep 300" + keyEnter)
	e.Desc("sleep never ran").True(e.runsChild(sessB, "sleep"))

	mark = tm.mark()
	tm.write("\x1a")
	tm.mustFrom(mark, "[1]") // the shell says which job it stopped, each in its own words
	tm.run("STOPPED-IT")

	mark = tm.mark()
	tm.write("fg" + keyEnter)
	tm.mustFrom(mark, "\nsleep 300")
	tm.write(keyCtrlC)
	tm.shows(testPrompt)

	mark = tm.mark()
	tm.write("\x04")
	tm.mustFrom(mark, exitedSess)
	tm.mustFrom(mark, menuRow)
	e.True(e.recordGone(sessB))

	tm.write(keyEsc)
	tm.waitExit()
}

// A tm told to end by SIGTERM, as a logout tells it, leaves the session it was
// attached to running.
func TestTerminatedKeepsSession(t *testing.T) {
	e := setupTM(t)
	pid := e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.run("BEFORE")

	e.E(tm.cmd.Process.Signal(syscall.SIGTERM))
	tm.waitExit()

	e.True(alive(pid))

	again := e.attachRelay(sessA)
	again.must("BEFORE-42")
	again.detach()
	again.waitExit()
}

// The menu works on a terminal too small for all of its rows: it shows the line
// typed on and the row the cursor is on, a session is found by typing and
// attached, and the menu opened over it leads back out.
func TestMenuOnSmallTerminals(t *testing.T) {
	small := func(cols, rows int) {
		t.Run(fmt.Sprintf("%dx%d", cols, rows), func(t *testing.T) {
			e := setupTM(t)
			e.spawn(sessA, sessB)

			tm := e.start()
			tm.resize(cols, rows)

			// menu waits for the menu to show the line typed on, with typed on it,
			// and the cursor on the row that starts with row.
			menu := func(typed, row string) {
				tm.Helper()

				line := strings.TrimSpace("tm: " + typed)

				shown := func() (string, bool) {
					v := newVT(rows, cols)
					v.feed([]byte(tm.out.String()))
					screen := v.screen()

					return screen, strings.Contains(screen, line) && strings.Contains(screen, "> "+row)
				}

				e.True(gone(func() bool {
					_, ok := shown()

					return ok
				}))
				tm.quiet()

				screen, ok := shown()
				tm.Desc("the menu must show %q typed, and the cursor on %s:\n%s", typed, row, screen).True(ok)
			}

			menu("", sessA)
			tm.write(sessB)
			menu(sessB, sessB)

			mark := tm.mark()
			tm.write(keyEnter)
			tm.mustFrom(mark, testPrompt)
			tm.size("SMALL", fmt.Sprintf("%dx%d", rows, cols))

			tm.write(keyMenu)
			menu("", sessA)

			mark = tm.mark()
			tm.write("detach" + keyEnter)
			tm.mustFrom(mark, detachedMsg)
			menu("", sessB) // the one used last
			tm.write(keyEsc)
			tm.waitExit()

			_, err := e.client().Session(e.ns, sessB)
			e.E(err)
		})
	}

	small(120, 5)
	small(120, 10)
	small(40, 12)
	small(24, 8)
}

// The menu opened over a session on a short terminal leaves the prompt in view
// above it, and esc goes back to that prompt, with the cursor after it.
func TestMenuOverSessionOnShortTerminal(t *testing.T) {
	e := setupTM(t)
	e.rows = 10
	e.spawn(sessA)

	tm := e.attachRelay(sessA)

	// To the bottom of the screen, where the menu has to make itself room.
	tm.write("seq 1 30; echo FILLED$((40+2))" + keyEnter)
	tm.must("FILLED42\r\n" + testPrompt)
	tm.write("echo TYPED")
	tm.shows(testPrompt + "echo TYPED")

	tm.menu()
	tm.quiet()

	open := tm.screen().screen()
	tm.Desc("%s", open).Eq(strings.TrimSpace(strings.SplitN(open, "\n", 2)[0]), testPrompt+"echo TYPED")
	tm.Desc("%s", open).Has(open, sessionHint+" "+sessA)
	tm.Desc("%s", open).Has(open, "\ntm:")
	tm.Desc("%s", open).Has(open, "> /new-session")

	tm.resume()
	tm.shows(testPrompt + "echo TYPED")

	// What is typed goes on where it was.
	tm.write("$((40+2))" + keyEnter)
	tm.must("TYPED42")
	tm.shows(testPrompt)

	tm.detach()
	tm.waitExit()
}

// A binary file printed by mistake breaks neither the session nor what is read
// of it: the shell still runs what is typed, there and on another terminal.
func TestBinaryOutput(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	// Every byte there is, in an order that makes sequences of some of them, and
	// the same each time: "\033", "\233", "\220" and "\016" are among them.
	data := make([]byte, 100_000)
	for i := range data {
		data[i] = byte(i * i / 7)
	}

	file := filepath.Join(e.shortDir(), "data")
	e.put(file, string(data))

	tm := e.attachRelay(sessA)
	tm.write("cat " + file + "; printf '\\033\\\\\\033c'; echo SHOWN$((40+2))" + keyEnter)
	tm.must("SHOWN42")
	tm.run("AFTER")
	tm.detach()
	tm.waitExit()

	e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo SENT$((40+2))", cliDone), "SENT42\n")
	e.Has(e.tmRun(cliSession, "read", sessA, "--lines", "0"), "SHOWN42\n")

	again := e.start()
	again.enter(sessA)
	again.must("SENT42")
	again.run("AGAIN")
	again.detach()
	again.waitExit()
}

// Much text pasted into an attached session arrives whole, in order.
func TestPasteLargeText(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	file := filepath.Join(e.shortDir(), "pasted")

	tm := e.attachRelay(sessA)
	tm.write("cat > " + file + "; echo SAVED$((40+2))" + keyEnter)
	e.Desc("cat never ran").True(e.runsChild(sessA, "cat"))

	var text strings.Builder
	for i := range 4000 {
		fmt.Fprintf(&text, "%05d %s\n", i, strings.Repeat("x", 57))
	}

	// A terminal pastes a line end as Enter sends it.
	tm.write(strings.ReplaceAll(text.String(), "\n", "\r") + "\x04")
	tm.must("SAVED42")
	e.Desc("what was pasted is not what arrived").True(e.read(file) == text.String())

	tm.run("AFTER")
	tm.detach()
	tm.waitExit()
}
