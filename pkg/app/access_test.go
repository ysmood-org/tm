//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysmood/tm/pkg/config"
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

// Answered yes, tm opens the Full Disk Access list in System Settings, and
// the Finder on the server's binary to drag into it, then says what to do.
func TestDiskAccessOpensSettings(t *testing.T) {
	e := setupTM(t)

	// A stand-in for macOS's open, ahead of it on PATH, that notes what it was
	// asked to open.
	bin := t.TempDir()
	opened := filepath.Join(bin, "opened")
	script := "#!/bin/sh\necho \"$@\" >>'" + opened + "'\n"
	e.E(os.WriteFile(filepath.Join(bin, "open"), []byte(script), 0o755))

	e.env = append(e.env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.withoutDiskAccess()

	exe, err := filepath.EvalSymlinks(e.bin)
	e.E(err)

	tm := e.start()
	tm.must(askAccess)

	mark := tm.mark()
	tm.write("y" + keyEnter)
	tm.mustFrom(mark, "into the Full Disk Access list")
	tm.mustFrom(mark, menuRow)

	asked, err := os.ReadFile(opened)
	e.E(err)
	e.Has(string(asked), "Privacy_AllFiles")
	e.Has(string(asked), "-R "+exe)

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
