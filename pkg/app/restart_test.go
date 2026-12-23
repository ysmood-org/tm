//go:build unix

package app_test

// What a reboot leaves of tm's sessions: every process is gone, but the
// sessions' records are not, so the next tm restarts them.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A reboot kills every worker and shell, the server too. The next tm restarts
// each session in the directory its shell last worked in, with its history —
// what had scrolled off and what was still on its screen — kept above a note.
func TestRebootRestartsSession(t *testing.T) {
	e := setupTM(t)
	e.spawn("aaa")

	dir, err := filepath.EvalSymlinks(t.TempDir()) // the physical path the kernel reports
	e.E(err)

	tm := e.start()
	tm.enter("aaa")
	tm.write("cd " + dir + keyEnter)
	tm.run("before")

	// The worker saves the shell's directory and screen every few seconds.
	e.True(gone(func() bool {
		cwd, _ := os.ReadFile(e.paths.CwdFile("aaa"))
		screen, _ := os.ReadFile(e.paths.ScreenFile("aaa"))

		return string(cwd) == dir && strings.Contains(string(screen), "before-42")
	}))

	tm.detach()
	tm.waitExit()

	sess, err := e.st.GetSession("aaa")
	e.E(err)

	// The reboot: the server stops, and every process dies without a word.
	stop := exec.Command(e.bin, "server", "stop")
	stop.Env = e.env
	e.E(stop.Run())
	e.crash(sess.PID, sess.ShellPID)
	e.True(pidGone(sess.PID))

	tm = e.start()
	tm.enter("aaa")
	tm.must("before-42")
	tm.must("[tm restarted this session]")

	mark := tm.mark()
	tm.write("pwd" + keyEnter)
	tm.mustFrom(mark, dir)

	tm.detach()
	tm.waitExit()
}

// A session whose directory was deleted is restarted all the same after a
// reboot, with its history: in the directory it was started in, or, with that
// gone too, at home.
func TestRebootDirectoryGone(t *testing.T) {
	e := setupTM(t)

	home, err := filepath.EvalSymlinks(e.shortDir())
	e.E(err)

	// Before the server starts: it is what says where home is.
	e.env = append(e.env, "HOME="+home)

	first, err := filepath.EvalSymlinks(e.tempDir("tmfirst"))
	e.E(err)
	second, err := filepath.EvalSymlinks(e.tempDir("tmsecond"))
	e.E(err)

	id := strings.TrimSpace(e.tmRun(cliSession, cliNew, "--name", sessA, "--cwd", first))

	// restarted deletes dir, has every process of the session die, and checks
	// where it is restarted.
	restarted := func(dir, want string) {
		e.Helper()

		sess, err := e.st.GetSession(id)
		e.E(err)
		e.E(os.RemoveAll(dir))
		e.tmRun("server", "stop")
		e.crash(sess.PID, sess.ShellPID)
		e.True(pidGone(sess.PID))

		e.Has(e.tmRun(cliSession, cliSend, sessA, cliEnter, "pwd", cliFor, "^"+want+"$"), "\n"+want+"\n")
	}

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "cd "+second+"; echo BEFORE$((40+2))", cliDone)

	// The worker saves the shell's directory and screen every few seconds.
	e.True(gone(func() bool {
		cwd, _ := os.ReadFile(e.paths.CwdFile(id))
		screen, _ := os.ReadFile(e.paths.ScreenFile(id))

		return string(cwd) == second && strings.Contains(string(screen), "BEFORE42")
	}))

	restarted(second, first)
	e.Has(e.tmRun(cliSession, "read", sessA), "\nBEFORE42\n")

	restarted(first, home)
	e.Has(e.tmRun(cliSession, "read", sessA), "\nBEFORE42\n")
}
