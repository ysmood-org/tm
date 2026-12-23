package worker

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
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
// carried out, types what it has to type, waits for what it has to wait for,
// and says what came of it.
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

	wait, err := w.newWait(d)
	if err != nil {
		_ = c.WriteString(proto.MsgError, err.Error())

		return
	}

	if c.Write(proto.MsgOK, nil) != nil {
		return
	}

	if data, err := proto.Marshal(w.drive(d, input, wait)); err == nil {
		_ = c.Write(proto.MsgReply, data)
	}
}

// strokes is what a drive types: text, then keys.
type strokes struct {
	text, keys []byte
	// pasted says text goes between the paste markers, and keys so after a pause
	// (see pastePause).
	pasted bool
}

// empty reports whether there is nothing to type.
func (s strokes) empty() bool { return len(s.text)+len(s.keys) == 0 }

// pastePause is how long after a paste the keys that follow it are pressed: the
// time a program takes to read the paste. A terminal never sends the two at
// once, and a program may count on that: Python's REPL takes all there is to
// read when it finds the end of a paste for the paste, the Enter after it too,
// which then runs nothing.
const pastePause = 50 * time.Millisecond

// driveInput is what d types, as the bytes a terminal would send for it now:
// they depend on the modes the session's program has set.
func (w *Worker) driveInput(d proto.Drive) (strokes, error) {
	paste, appCursor := w.sb.InputModes()
	in := strokes{text: pasteBytes(d.Text, paste)}
	in.pasted = paste && len(in.text) > 0

	for _, k := range d.Keys {
		seq, err := encodeKey(k, appCursor)
		if err != nil {
			return strokes{}, err
		}

		in.keys = append(in.keys, seq...)
	}

	if d.Enter {
		in.keys = append(in.keys, '\r')
	}

	return in, nil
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

// drive types input, waits for what wait waits for — nothing, with none —
// and reports what came of it.
func (w *Worker) drive(d proto.Drive, input strokes, wait *wait) proto.Driven {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = driveTimeout
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	// The wait watches from before anything is typed, so nothing the session
	// prints in answer can slip past it.
	if wait != nil {
		w.watch(wait)
		defer w.unwatch(wait)
	}

	typed := make(<-chan struct{})
	if !input.empty() {
		typed = w.typeIn(input)
	}

	if !input.empty() || wait == nil {
		select {
		case <-typed:
		case <-w.done:
			return wait.result(w, proto.DriveExited)
		case <-deadline.C:
			return wait.result(w, proto.DriveTimeout)
		}
	}

	if wait == nil {
		return proto.Driven{Outcome: proto.DriveTyped}
	}

	return w.await(wait, !input.empty(), deadline.C)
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
func (w *Worker) typeIn(input strokes) <-chan struct{} {
	typed := make(chan struct{})

	go func() {
		defer close(typed)

		w.typing.Lock()
		defer w.typing.Unlock()

		if !input.pasted {
			_, _ = w.pty.Write(append(input.text, input.keys...))

			return
		}

		_, _ = w.pty.Write(input.text)

		if len(input.keys) > 0 {
			time.Sleep(pastePause)

			_, _ = w.pty.Write(input.keys)
		}
	}()

	return typed
}
