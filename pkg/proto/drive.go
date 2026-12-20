package proto

import (
	"bytes"
	"encoding/json"
	"regexp"
	"time"
)

// Driving a session is typing into it, and waiting on what it prints, without
// attaching to it (see MsgDrive): what `tm session send`, `tm session key`
// and `tm session wait` do. A terminal attached to the session sees what was
// typed arrive as it would from another terminal, and is otherwise left
// alone: the session keeps its size, and nothing is repainted.
//
// The session's worker does the waiting, since it has the session's screen:
// it sees everything the session prints, so nothing is missed between two
// looks, and a session on another machine is waited on as one here is.

// Drive is the payload of a MsgDrive frame, in JSON: what to type into a
// session, and what to wait for then. The text goes first, then the keys,
// then Enter; it may type nothing and only wait.
type Drive struct {
	// Text is typed as a paste: its line ends become Enter, and it is put
	// between the paste markers when the session's program takes them, so a
	// shell runs nothing of it by itself and an editor takes it whole.
	Text string `json:"text,omitempty"`
	// Keys are pressed, each named as `tm session key` names it: "enter",
	// "ctrl-c", "up" (see the worker's key table).
	Keys []string `json:"keys,omitempty"`
	// Enter presses Enter after the rest.
	Enter bool `json:"enter,omitempty"`

	// For, Idle and Done are what to wait for, whichever comes first; with
	// none of them the drive is over once it has typed.
	//
	// For is a regular expression (see Pattern) for the session to print.
	For string `json:"for,omitempty"`
	// Idle is how long the session is to print nothing.
	Idle time.Duration `json:"idle,omitempty"`
	// Done waits until the session's shell has its terminal back: the command
	// typed is over.
	Done bool `json:"done,omitempty"`

	// Timeout is how long all of it is given.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// Types reports whether d types anything.
func (d Drive) Types() bool { return d.Text != "" || len(d.Keys) > 0 || d.Enter }

// Waits reports whether d waits for anything once it has typed.
func (d Drive) Waits() bool { return d.For != "" || d.Idle > 0 || d.Done }

// Pattern compiles what Drive.For holds. It is matched against what the
// session printed as plain text, a line a line, so ^ and $ are the start and
// the end of each line.
func Pattern(expr string) (*regexp.Regexp, error) {
	// Alone first, so an error quotes what was given.
	if _, err := regexp.Compile(expr); err != nil {
		return nil, err
	}

	return regexp.Compile("(?m)" + expr)
}

// MaxDriveText is the most text a Drive carries, and MaxDrivenText the most
// a Driven does. Each is one frame, of MaxPayload, wrapped in another on its
// way. JSON makes a control character six bytes, which what is typed may
// hold; of what a session printed, taken as plain text, it at most doubles a
// quote or a backslash (see Marshal).
const (
	MaxDriveText  = 128 << 10
	MaxDrivenText = 256 << 10
)

// Driven is the payload of the MsgReply that answers a Drive, in JSON: what
// came of it.
type Driven struct {
	// Outcome is one of the Drive* outcomes.
	Outcome string `json:"outcome"`
	// Text is what the session printed since the drive began, for one that
	// waits: plain text, a logical line a line. With Cut it is only the end of
	// that, from a line's start.
	Text string `json:"text,omitempty"`
	Cut  bool   `json:"cut,omitempty"`
}

// Outcomes of a Drive (see Driven.Outcome).
const (
	// DriveTyped: it was all typed, by a drive that waits for nothing.
	DriveTyped = "typed"
	// DriveMatched: the session printed what matches Drive.For.
	DriveMatched = "matched"
	// DriveQuiet: the session printed nothing for Drive.Idle.
	DriveQuiet = "quiet"
	// DriveDone: the command is over (see Drive.Done).
	DriveDone = "done"
	// DriveTimeout: Drive.Timeout passed first.
	DriveTimeout = "timeout"
	// DriveExited: the session ended first.
	DriveExited = "exited"
)

// Marshal is json.Marshal without the escapes that keep JSON safe inside
// HTML, which nothing here is put in: they make a "<" six bytes, and what is
// sent has to fit a frame.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer

	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
