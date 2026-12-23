package app

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/muesli/cancelreader"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/store"
	"golang.org/x/term"
)

// diskAccessPane is the Full Disk Access list in macOS's System Settings.
const diskAccessPane = "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles"

// accessPoll is how often tm looks whether it was given Full Disk Access while
// it waits for it.
const accessPoll = time.Second

// askDiskAccess asks the user of a Mac whose server lacks Full Disk Access to
// give it, saying why; when they agree it opens the list to add tm to, and
// waits until tm is on it. macOS has no question of its own for it, the way it
// has for a single folder, so this is as near as tm gets to asking. It asks
// once per home, on a terminal, before the first menu: the question stays
// above the menu, out of its way.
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
	if exec.Command("open", diskAccessPane).Run() == nil {
		_ = exec.Command("open", "-R", acc.Exe).Run()

		_, _ = out.Write(attach.DiskAccessHowNotice(acc.Exe))
	} else {
		_, _ = out.Write(attach.DiskAccessManualNotice(acc.Exe))
	}

	if awaitDiskAccess(c, os.Stdin) {
		_, _ = out.Write(attach.DiskAccessGivenNotice())
	} else {
		_, _ = out.Write(attach.DiskAccessSkippedNotice())
	}
}

// awaitDiskAccess waits until the server has Full Disk Access, which it
// reports, or a line is typed at in — Enter, to go on without. Nothing has to
// be restarted for the access to count: macOS lets in the programs started
// once it was given, and the server looks with a new one each time.
func awaitDiskAccess(c *client.Client, in *os.File) bool {
	// Cancelable, so the wait's end leaves no read behind to take a key meant
	// for the menu.
	r, err := cancelreader.NewReader(in)
	if err != nil {
		return false
	}

	defer func() { _ = r.Close() }()

	typed := make(chan struct{})

	go func() {
		defer close(typed)

		readLine(r)
	}()

	tick := time.NewTicker(accessPoll)
	defer tick.Stop()

	for {
		select {
		case <-typed:
			return false
		case <-tick.C:
			if acc, err := c.Access(); err == nil && !acc.NoFullDisk {
				r.Cancel()
				<-typed

				return true
			}
		}
	}
}

// readLine reads a line typed at r, without its line break and the space
// around it. It reads no further than the line, a byte at a time: what is typed
// after it is the menu's.
func readLine(r io.Reader) string {
	var line []byte

	for b := make([]byte, 1); ; {
		if n, err := r.Read(b); n == 0 || err != nil || b[0] == '\n' {
			break
		}

		line = append(line, b[0])
	}

	return strings.TrimSpace(string(line))
}
