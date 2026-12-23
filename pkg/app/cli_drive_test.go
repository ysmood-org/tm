//go:build unix

package app_test

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
)

// The commands that type into a session.
const (
	cliSend  = "send"
	cliKey   = "key"
	cliEnter = "--enter"
)

// tmStdin is tmRun with input for tm to read from stdin.
func (e *tmEnv) tmStdin(input string, args ...string) string {
	e.Helper()

	cmd := exec.Command(e.bin, args...)
	cmd.Env = e.env
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	e.Desc("%s", out).E(err)

	return string(out)
}

// runsChild reports whether the shell of session id comes to run a program
// called name.
func (e *tmEnv) runsChild(id, name string) bool {
	e.Helper()

	sess, err := e.client().Session(e.ns, id)
	e.E(err)
	e.Gt(sess.ShellPID, 0)

	return waitLong(func() bool {
		return exec.Command("pgrep", "-P", strconv.Itoa(sess.ShellPID), "-x", name).Run() == nil
	})
}

// `tm session send` types into a session, and `tm session key` presses keys in
// it, without attaching: a terminal attached to the session sees it typed.
func TestSessionSendAndKey(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)

	mark := tm.mark()

	e.Eq(e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo", "WHO=$TM_SESSION"), "")
	tm.mustFrom(mark, "WHO="+sessA)

	// Text from stdin, less its last line end: nothing runs until Enter.
	mark = tm.mark()

	e.tmStdin("echo STD$((40+2))IN\n", cliSession, cliSend, sessA)
	tm.mustFrom(mark, "echo STD$((40+2))IN")
	e.False(tm.waitFor(mark, "STD42IN", grace))

	e.tmRun(cliSession, cliKey, sessA, "enter")
	tm.mustFrom(mark, "STD42IN")

	// Text that starts with a dash, after --.
	mark = tm.mark()

	e.tmRun(cliSession, cliSend, sessA, "echo", "--", "-n", "DASH$((40+2))ED;", "echo")
	e.tmRun(cliSession, cliKey, sessA, "enter")
	tm.mustFrom(mark, "DASH42ED")

	// Keys: a program that waits is interrupted, and one that reads is ended.
	mark = tm.mark()

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "sleep 300; echo NOT$((40+2))RUN")
	tm.mustFrom(mark, "sleep 300")
	// Not before sleep runs: the line echoed back says nothing of that, and a
	// Ctrl-C the shell takes while it starts sleep doesn't end the line.
	e.Desc("sleep never ran").True(e.runsChild(sessA, "sleep"))
	e.tmRun(cliSession, cliKey, sessA, "ctrl-c")
	tm.mustFrom(mark, "^C")

	mark = tm.mark()

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "cat; echo CAT$((40+2))DONE")
	e.tmRun(cliSession, cliKey, sessA, "h", "i", "enter", "ctrl-d")
	tm.mustFrom(mark, "CAT42DONE")
	e.False(strings.Contains(tm.since(mark), "NOT42RUN"))

	tm.detach()
	tm.waitExit()
}

// Typing into a session leaves the terminals attached to it as they were: the
// one that typed last is still the one a tm inside the session moves, the
// session keeps its size, and its program is told of no resize.
func TestSendLeavesTerminalsAlone(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA, sessB)

	first := e.attachRelay(sessA)
	second := e.attachRelay(sessA)

	second.write("trap 'echo GOT_WINCH' WINCH; echo TRAP$((40+2))SET" + keyEnter)
	second.must("TRAP42SET")
	second.quiet()

	mark := second.mark()

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo SIZE=$(stty size | tr ' ' x)")
	second.mustFrom(mark, "SIZE=40x120")
	e.False(second.waitFor(mark, "GOT_WINCH", grace))

	// The second terminal typed last, not the command: a switch moves it.
	firstMark := first.mark()
	mark = second.mark()

	e.E(e.client().SwitchSession(sessA, proto.SwitchTarget{NS: e.ns, ID: sessB, Name: sessB}))
	second.mustFrom(mark, switchedMsg)
	e.False(first.waitFor(firstMark, switchedMsg, grace))
}

// Text of several lines reaches a program that takes pastes as one paste,
// between the markers, and never with the marker that would end it early.
func TestSendPastes(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)

	// cat -v shows the markers it is sent, once the program asked for them.
	mark := tm.mark()

	e.tmRun(cliSession, cliSend, sessA, cliEnter, `printf '\033[?2004h'; cat -v`)
	tm.mustFrom(mark, "cat -v")
	tm.quiet()

	mark = tm.mark()

	e.tmStdin("one\ntwo\x1b[201~three\n", cliSession, cliSend, sessA, cliEnter)
	tm.mustFrom(mark, "^[[200~one")
	tm.mustFrom(mark, "twothree^[[201~")

	e.tmRun(cliSession, cliKey, sessA, "ctrl-c")
}

// Enter after a paste comes on its own, as from a terminal: a program that takes
// all there is to read for the paste, as Python's REPL does, would take the
// Enter for some of it, and run nothing.
func TestSendEnterAfterPaste(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	// It reads twice, whatever there is each time, and shows what it read.
	const read = `$(dd bs=1000 count=1 2>/dev/null | od -An -c | tr -d ' \n')`

	e.tmRun(cliSession, cliSend, sessA, cliEnter,
		`stty raw -echo; printf '\033[?2004hREADY%d' $((40+2)); a=`+read+`; b=`+read+
			`; printf '\033[?2004l'; stty sane; echo; printf 'FIRST=%s\nTHEN=%s\n' "$a" "$b"`,
		cliFor, "READY42")

	out := e.tmRun(cliSession, cliSend, sessA, cliEnter, "6*7", cliFor, "^THEN=.*")
	e.Has(out, `FIRST=033[200~6*7033[201~`+"\n"+`THEN=\r`+"\n")
}

// What can't be typed is refused before anything is; a program that doesn't
// take what is typed is given up on in time, with status 124.
func TestSendRefusals(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{cliSession, cliKey, sessA, "hyper-x"}, "not a key: hyper-x"},
		{[]string{cliSession, cliKey, sessA}, "tm session key takes <session> <key>..."},
		{[]string{cliSession, cliSend}, "tm session send takes <session> [text...]"},
		{[]string{cliSession, cliSend, sessA}, "nothing to type"},
		{[]string{cliSession, cliSend, sessA, "x", "--timeout", "0s"}, "--timeout takes how long to wait"},
		{[]string{cliSession, cliSend, "nope", "x"}, `no session "nope"`},
	} {
		said, code := e.tmFails(c.args...)
		e.Desc("%.80q: %s", c.args, said).Eq(code, 2)
		e.Has(said, c.says)
	}

	// More text than a request holds. From stdin: Linux takes no argument
	// that long.
	said, code := e.tmFailsWith(strings.Repeat("x", proto.MaxDriveText+1), cliSession, cliSend, sessA)
	e.Eq(code, 2)
	e.Has(said, "too much text to type at once")

	// Run in the session itself, it would type into the program that ran it.
	cmd := exec.Command(e.bin, cliSession, cliSend, sessA, "x")
	cmd.Env = append(append([]string{}, e.env...), config.EnvSession+"="+sessA)
	out, _ := cmd.CombinedOutput()
	e.Eq(cmd.ProcessState.ExitCode(), 2)
	e.Has(string(out), "is the one this runs in")

	// A program that reads nothing: the terminal takes only so much for it.
	e.tmRun(cliSession, cliSend, sessA, cliEnter, "sleep 300")

	start := time.Now()
	said, code = e.tmFailsWith(strings.Repeat(strings.Repeat("x", 63)+"\n", 1024),
		cliSession, cliSend, sessA, "--timeout", "1s")
	e.Eq(code, 124)
	e.Has(said, "timed out after 1s")
	e.Lt(time.Since(start), 10*time.Second)
}

// Text is typed as it is given: quotes, a variable, what isn't ASCII, and the
// lines of a script, however its lines end.
func TestSendText(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	send := func(text string) string {
		e.Helper()

		return e.tmStdin(text, cliSession, cliSend, sessA, cliEnter, cliDone)
	}

	e.Has(send(`echo "it's" 'a "b"' \\ $((40+2))`), "\nit's a \"b\" \\ 42\n")
	e.Has(send("echo é かな 🎉"), "\né かな 🎉\n")

	script := []string{"for i in 1 2; do", "echo LINE$((i+40))", "done"}

	for _, end := range []string{"\n", "\r\n"} {
		out := send(strings.Join(script, end) + end)
		// Some shells print the first line behind the prompts of those typed.
		e.Desc("%q", end).Has(out, "LINE41\nLINE42\n")
	}

	e.Has(send("cat <<X\nONE$((40+2))\nTWO$((40+2))\nX\n"), "ONE42\nTWO42\n")

	// Enter alone gives a prompt; nothing at all is refused.
	e.Has(e.tmRun(cliSession, cliSend, sessA, "", cliEnter, cliDone), strings.TrimSpace(testPrompt))

	for _, nothing := range []string{"", "\n", "\r\n"} {
		said, code := e.tmFailsWith(nothing, cliSession, cliSend, sessA)
		e.Desc("%q: %s", nothing, said).Eq(code, 2)
		e.Has(said, "nothing to type")
	}
}
