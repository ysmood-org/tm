package worker

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ysmood/tm/pkg/proto"
)

// This file is the worker's end of driving a session (see proto.Drive): a
// request to type into it that attaches no terminal. Nothing here makes anyone
// the session's last typist or the one whose size it takes (see serveInput),
// so the terminals attached to it are left as they were.

// driveTimeout is how long a drive that names no time is given.
const driveTimeout = 30 * time.Second

// The markers a terminal puts around what it pastes, for a program that
// switched bracketed paste on (see termModes.paste).
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// serveDrive serves a drive request: it says whether the request can be
// typed, types it, and says what came of it.
func (w *Worker) serveDrive(c *proto.Conn, payload []byte) {
	var d proto.Drive
	if err := json.Unmarshal(payload, &d); err != nil {
		_ = c.WriteString(proto.MsgError, "not a drive request: "+err.Error())

		return
	}

	input, err := w.driveInput(d)
	if err != nil {
		_ = c.WriteString(proto.MsgError, err.Error())

		return
	}

	if c.Write(proto.MsgOK, nil) != nil {
		return
	}

	if data, err := json.Marshal(w.drive(d, input)); err == nil {
		_ = c.Write(proto.MsgReply, data)
	}
}

// driveInput is what d types, as the bytes a terminal would send for it now:
// they depend on the modes the session's program has set.
func (w *Worker) driveInput(d proto.Drive) ([]byte, error) {
	paste, appCursor := w.sb.InputModes()
	input := pasteBytes(d.Text, paste)

	for _, k := range d.Keys {
		seq, err := encodeKey(k, appCursor)
		if err != nil {
			return nil, err
		}

		input = append(input, seq...)
	}

	if d.Enter {
		input = append(input, '\r')
	}

	return input, nil
}

// pasteBytes is text as a terminal pastes it: its line ends as the Enter key
// sends them, and, for a program that takes them (bracketed), between the
// paste markers — which is what keeps a shell from running the lines as they
// arrive, and has an editor take them as one insertion. The marker that ends
// a paste is taken out of the text first, as a terminal takes it out: text
// that held it would end the paste there, and what followed would be typed,
// its line ends running whatever they end.
func pasteBytes(text string, bracketed bool) []byte {
	for strings.Contains(text, pasteEnd) {
		text = strings.ReplaceAll(text, pasteEnd, "")
	}

	text = strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(text)

	if text == "" || !bracketed {
		return []byte(text)
	}

	return []byte(pasteStart + text + pasteEnd)
}

// drive types input and reports what came of it.
func (w *Worker) drive(d proto.Drive, input []byte) proto.Driven {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = driveTimeout
	}

	select {
	case <-w.typeIn(input):
		return proto.Driven{Outcome: proto.DriveTyped}
	case <-w.done:
		return proto.Driven{Outcome: proto.DriveExited}
	case <-time.After(timeout):
		return proto.Driven{Outcome: proto.DriveTimeout}
	}
}

// typeIn writes input to the session's terminal, as typed, and closes the
// channel it returns once it is all written.
//
// The write is made without w.mu, as serveInput makes its own: ptyLoop takes
// w.mu for every chunk the session prints, so while a write under it waited
// for the program to read, nothing would read what the program printed, and a
// program that prints in answer to what it reads — a line editor, a REPL, cat
// — would never read on. A lock of its own keeps what one drive types whole
// against another's. A program that doesn't read leaves the write waiting,
// which is why it has a goroutine to wait in: it ends with the session.
func (w *Worker) typeIn(input []byte) <-chan struct{} {
	typed := make(chan struct{})

	go func() {
		defer close(typed)

		w.typing.Lock()
		defer w.typing.Unlock()

		_, _ = w.pty.Write(input)
	}()

	return typed
}
