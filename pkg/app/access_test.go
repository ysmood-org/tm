//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/config"
)

// askAccess is the question tm puts to the user of a Mac whose server lacks
// Full Disk Access.
const askAccess = "Full Disk Access? [y/N]"

// withoutDiskAccess starts the test's server as one macOS gave no Full Disk
// Access.
func (e *tmEnv) withoutDiskAccess() {
	e.Helper()

	e.env = append(e.env, config.EnvDiskAccess+"=no")
	e.startServer()
}

// A server without Full Disk Access has tm ask for it before the menu, saying
// why: a program in a session may hang. It asks once: answered no, the menu
// opens, and the next tm goes straight to it.
func TestAsksForDiskAccessOnce(t *testing.T) {
	e := setupTM(t)
	e.withoutDiskAccess()

	tm := e.start()
	tm.must(askAccess)
	e.Has(tm.out.String(), "macOS may hang a program in a session")

	mark := tm.mark()
	tm.write("n" + keyEnter)
	tm.mustFrom(mark, "won't ask again")
	tm.mustFrom(mark, menuRow)
	tm.write(keyCtrlC)
	tm.waitExit()

	again := e.start()
	again.must(menuRow)
	e.False(strings.Contains(again.out.String(), askAccess))
	again.write(keyCtrlC)
	again.waitExit()
}

// settingsOpened stands a script in for macOS's open, ahead of it on PATH,
// and has the test's server say what the file it returns says of its Full Disk
// Access: "no", until the test writes otherwise. opened is where the script
// notes what it was asked to open.
func (e *tmEnv) settingsOpened(t *testing.T) (access, opened string) {
	e.Helper()

	bin := t.TempDir()
	access, opened = filepath.Join(bin, "access"), filepath.Join(bin, "opened")

	script := "#!/bin/sh\necho \"$@\" >>'" + opened + "'\n"
	e.E(os.WriteFile(filepath.Join(bin, "open"), []byte(script), 0o755))
	e.E(os.WriteFile(access, []byte("no"), 0o644))

	e.env = append(e.env,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		config.EnvDiskAccess+"="+access,
	)
	e.startServer()

	return access, opened
}

// Answered yes, tm opens the Full Disk Access list in System Settings, and
// the Finder on the server's binary to drag into it, and waits: once the
// server has the access, it says so and opens the menu, with nothing typed
// and nothing restarted.
func TestDiskAccessWaitsUntilGiven(t *testing.T) {
	e := setupTM(t)
	access, opened := e.settingsOpened(t)
	server := e.serverPID()

	exe, err := filepath.EvalSymlinks(e.bin)
	e.E(err)

	tm := e.start()
	tm.must(askAccess)

	mark := tm.mark()
	tm.write("y" + keyEnter)
	tm.mustFrom(mark, "tm goes on once it is")

	asked, err := os.ReadFile(opened)
	e.E(err)
	e.Has(string(asked), "Privacy_AllFiles")
	e.Has(string(asked), "-R "+exe)

	// Still waiting: no menu while the server lacks it.
	tm.quiet()
	e.False(strings.Contains(tm.since(mark), menuRow))

	e.E(os.WriteFile(access, []byte("yes"), 0o644))
	tm.mustFrom(mark, "[tm has Full Disk Access]")
	tm.mustFrom(mark, menuRow)
	e.Eq(e.serverPID(), server)

	// The menu has the keys typed from here on.
	mark = tm.mark()
	tm.write("status")
	tm.mustFrom(mark, "/status")

	tm.write(keyCtrlC)
	tm.waitExit()
}

// Enter cuts the wait short: tm goes on to the menu without the access.
func TestDiskAccessWaitCutShort(t *testing.T) {
	e := setupTM(t)
	e.settingsOpened(t)

	tm := e.start()
	tm.must(askAccess)

	mark := tm.mark()
	tm.write("y" + keyEnter)
	tm.mustFrom(mark, "tm goes on once it is")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "won't ask again")
	tm.mustFrom(mark, menuRow)

	tm.write(keyCtrlC)
	tm.waitExit()
}

// A server that has Full Disk Access, or needs none, has tm ask nothing.
func TestDiskAccessNotAsked(t *testing.T) {
	e := setupTM(t)

	tm := e.start()
	tm.must(menuRow)
	e.False(strings.Contains(tm.out.String(), askAccess))
	tm.write(keyCtrlC)
	tm.waitExit()
}
