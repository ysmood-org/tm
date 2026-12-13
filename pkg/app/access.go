package app

import (
	"os"
	"os/exec"
	"strings"

	"github.com/ysmood/tm/pkg/attach"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/config"
	"github.com/ysmood/tm/pkg/store"
	"golang.org/x/term"
)

// diskAccessPane is the Full Disk Access list in macOS's System Settings.
const diskAccessPane = "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles"

// askDiskAccess asks the user of a Mac whose server lacks Full Disk Access to
// give it, saying why, and opens the list to add tm to when they agree. macOS
// has no question of its own for it, the way it has for a single folder, so
// this is as near as tm gets to asking. It asks once per home, on a terminal,
// before the first menu: the question stays above the menu, out of its way.
func askDiskAccess(c *client.Client) {
	p, err := config.New()
	if err != nil {
		return
	}

	// Before the server is asked anything, so a tm that has asked costs no
	// round trip.
	if _, err := os.Stat(p.AskedDiskAccessFile()); err == nil {
		return
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return
	}

	acc, err := c.Access()
	if err != nil || !acc.NoFullDisk || !store.New(p).AskOnce(p.AskedDiskAccessFile()) {
		return
	}

	out := os.Stdout

	_, _ = out.Write(attach.DiskAccessNotice())
	_, _ = out.WriteString("Open System Settings to give tm Full Disk Access? [y/N] ")

	if answer := strings.ToLower(readLine(os.Stdin)); answer != "y" && answer != "yes" {
		_, _ = out.Write(attach.DiskAccessSkippedNotice())

		return
	}

	// The list takes what is dragged into it, and the Finder shows tm's binary
	// to drag: it is usually in a hidden folder, where the list's own file
	// chooser doesn't look.
	if exec.Command("open", diskAccessPane).Run() != nil {
		_, _ = out.Write(attach.DiskAccessManualNotice(acc.Exe))

		return
	}

	_ = exec.Command("open", "-R", acc.Exe).Run()

	_, _ = out.Write(attach.DiskAccessHowNotice(acc.Exe))
}

// readLine reads a line typed at f, without its line break and the space
// around it. It reads no further than the line, a byte at a time: what is typed
// after it is the menu's.
func readLine(f *os.File) string {
	var line []byte

	for b := make([]byte, 1); ; {
		if n, err := f.Read(b); n == 0 || err != nil || b[0] == '\n' {
			break
		}

		line = append(line, b[0])
	}

	return strings.TrimSpace(string(line))
}
