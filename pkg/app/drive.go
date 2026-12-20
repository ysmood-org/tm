package app

import (
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/config"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/worker"
)

// This file is `tm session send` and `tm session key`: typing into a session
// without attaching to it (see proto.Drive).

// Typing is what `tm session send` and `tm session key` were asked for.
type Typing struct {
	// NS names the namespace to look for the session in, and Session the
	// session.
	NS, Session string
	// Text is pasted, Keys are pressed, and Enter presses Enter after them.
	Text  string
	Keys  []string
	Enter bool
	// Stdin has the text read from stdin, which `tm session send` does when
	// it is given none.
	Stdin bool
	// Timeout is how long the session is given.
	Timeout time.Duration
}

// SessionType is `tm session send` and `tm session key`.
func SessionType(o Typing) error {
	if err := worker.CheckKeys(o.Keys); err != nil {
		return UsageError{err}
	}

	if o.Timeout <= 0 {
		return usagef("--timeout takes how long to wait, as in 30s")
	}

	if o.Stdin {
		text, err := stdinText()
		if err != nil {
			return err
		}

		o.Text = text
	}

	if o.Text == "" && len(o.Keys) == 0 && !o.Enter {
		return usagef("nothing to type: give the text, or --enter")
	}

	if len(o.Text) > proto.MaxDriveText {
		return usagef("too much text to type at once (more than 128 KiB): send a file with tm copy")
	}

	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, o.NS, o.Session)
		if err != nil {
			return err
		}

		if sess.ID == os.Getenv(config.EnvSession) {
			return usagef("session %s is the one this runs in: what it typed would go to the program that ran it", sess.Name)
		}

		out, err := c.Drive(sess.Namespace, sess.ID, proto.Drive{
			Text: o.Text, Keys: o.Keys, Enter: o.Enter, Timeout: o.Timeout,
		})
		if err != nil {
			return err
		}

		return driven(out, o.Timeout)
	})
}

// driven is the error, if any, that the outcome of a drive is.
func driven(out proto.Driven, timeout time.Duration) error {
	switch out.Outcome {
	case proto.DriveTimeout:
		return StatusError{
			Err:  errors.New("timed out after " + timeout.String() + ": the session's program didn't take it all"),
			Code: ExitTimeout,
		}
	case proto.DriveExited:
		return errors.New("the session ended")
	}

	return nil
}

// stdinText is the text `tm session send` types when it is given none: what
// stdin holds, less the line end it ends with, which an echo or a here
// document adds and --enter is there to ask for. A terminal is not read: with
// nothing piped in there is nothing to type.
func stdinText() (string, error) {
	if term.IsTerminal(os.Stdin.Fd()) {
		return "", nil
	}

	data, err := io.ReadAll(io.LimitReader(os.Stdin, proto.MaxDriveText+2)) //nolint:mnd // past the limit, to tell
	if err != nil {
		return "", err
	}

	text := strings.TrimSuffix(string(data), "\n")

	return strings.TrimSuffix(text, "\r"), nil
}
