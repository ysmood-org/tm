package proto

import "time"

// Driving a session is typing into it without attaching to it (see MsgDrive):
// what `tm session send` and `tm session key` do. A terminal attached to the
// session sees what was typed arrive as it would from another terminal, and
// is otherwise left alone: the session keeps its size, and nothing is
// repainted.

// Drive is the payload of a MsgDrive frame, in JSON: what to type into a
// session. The text goes first, then the keys, then Enter.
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
	// Timeout is how long the session's program is given to take it all.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// MaxDriveText is the most text a Drive carries. A request is one frame, of
// MaxPayload, and JSON makes a control character six bytes.
const MaxDriveText = 128 << 10

// Driven is the payload of the MsgReply that answers a Drive, in JSON: what
// came of it.
type Driven struct {
	// Outcome is one of the Drive* outcomes.
	Outcome string `json:"outcome"`
}

// Outcomes of a Drive (see Driven.Outcome).
const (
	// DriveTyped: it was all typed.
	DriveTyped = "typed"
	// DriveTimeout: Drive.Timeout passed first.
	DriveTimeout = "timeout"
	// DriveExited: the session ended first.
	DriveExited = "exited"
)
