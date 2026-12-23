//go:build !windows

package app

import (
	"os"
	"runtime"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

// keyHold keeps what is typed at the terminal for tm, for as long as tm owns
// the terminal. The menu and the relay each read the keys raw, but between them
// tm asks the server things, which takes a while when the session is on another
// machine. Were the terminal back in its own mode then, it would echo what is
// typed over the session's screen, and take a second Ctrl-\ for its quit key,
// ending tm with a stack trace. Held, the keys wait for whichever of the two
// reads next, which finds this mode and leaves it as it was.
//
// Only the keys are held: output still has its line breaks translated, which
// the notices written between the menu and the relay count on.
//
// The zero value, for no terminal, holds nothing.
type keyHold struct {
	tty  *os.File
	held term.State // the mode the keys are held in
	lent term.State // the mode the terminal is lent in (see lend)
	orig term.State // the mode the terminal was found in
}

// holdKeys holds the terminal's keys until release.
func holdKeys() *keyHold {
	// The controlling terminal, as in the relay: stdin may be something else.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return &keyHold{}
	}

	st, err := term.GetState(tty.Fd())
	if err != nil {
		_ = tty.Close()

		return &keyHold{}
	}

	k := &keyHold{tty: tty, held: *st, lent: *st, orig: *st}

	// As term.MakeRaw does, but for the output. ICRNL would make Enter a Ctrl-J.
	k.held.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	k.held.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	k.held.Cc[unix.VMIN] = 1
	k.held.Cc[unix.VTIME] = 0

	k.lent.Cc[unix.VQUIT] = noKey()

	k.set(&k.held)

	return k
}

// lend gives the terminal to run in the mode it was found in, for a question to
// be answered in, or for Ctrl-C to stop a copy. Only Ctrl-\ is not its quit key:
// that would end tm, and it is the key one presses for tm's menu.
func (k *keyHold) lend(run func()) {
	k.set(&k.lent)
	defer k.set(&k.held)

	run()
}

// release puts the terminal back in the mode it was found in, for good.
func (k *keyHold) release() {
	k.set(&k.orig)

	if k.tty != nil {
		_ = k.tty.Close()
		k.tty = nil
	}
}

func (k *keyHold) set(st *term.State) {
	if k.tty != nil {
		_ = term.SetState(k.tty.Fd(), st)
	}
}

// noKey is what stands for no key at all in a terminal's special characters
// (_POSIX_VDISABLE).
func noKey() uint8 {
	if runtime.GOOS == "linux" || runtime.GOOS == "android" {
		return 0
	}

	return 0xff
}
