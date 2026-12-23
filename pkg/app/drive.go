package app

import (
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/worker"
)

// This file is `tm session send`, `tm session key` and `tm session wait`:
// typing into a session, and waiting on what it prints, without attaching to
// it (see proto.Drive).

// Typing is what `tm session send`, `tm session key` and `tm session wait`
// were asked for: what to type, and what to wait for then.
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

	// For, Idle and Done are what to wait for, whichever comes first: a
	// regular expression for the session to print, how long it is to print
	// nothing, and its command being over.
	For  string
	Idle time.Duration
	Done bool
	// Wait says this is `tm session wait`, which types nothing and so must
	// have something to wait for.
	Wait bool
	// Timeout is how long the session is given.
	Timeout time.Duration
}

// waits reports whether o waits for anything.
func (o Typing) waits() bool { return o.For != "" || o.Idle > 0 || o.Done }

// check refuses what can't be typed or waited for, before the server is asked.
func (o Typing) check() error {
	if err := worker.CheckKeys(o.Keys); err != nil {
		return UsageError{err}
	}

	if _, err := proto.Pattern(o.For); err != nil {
		return usagef("--for takes a regular expression: %v", err)
	}

	switch {
	case o.Timeout <= 0:
		return usagef("--timeout takes how long to wait, as in 30s")
	case o.Idle < 0:
		return usagef("--idle takes how long the session is to print nothing, as in 2s")
	case o.Wait && !o.waits():
		return usagef("nothing to wait for: give --for, --idle or --done")
	case !o.Wait && o.Text == "" && len(o.Keys) == 0 && !o.Enter:
		return usagef("nothing to type: give the text, or --enter")
	case len(o.Text) > proto.MaxDriveText:
		return usagef("too much text to type at once (more than 128 KiB): send a file with tm copy")
	}

	return nil
}

// SessionType is `tm session send`, `tm session key` and `tm session wait`.
// What the session printed while it was waited on goes to stdout.
func SessionType(o Typing) error {
	if o.Stdin {
		text, err := stdinText()
		if err != nil {
			return err
		}

		o.Text = text
	}

	if err := o.check(); err != nil {
		return err
	}

	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, o.NS, o.Session)
		if err != nil {
			return err
		}

		if !o.Wait && sess.ID == os.Getenv(config.EnvSession) {
			return usagef("session %s is the one this runs in: what it typed would go to the program that ran it", sess.Name)
		}

		out, err := c.Drive(sess.Namespace, sess.ID, proto.Drive{
			Text: o.Text, Keys: o.Keys, Enter: o.Enter,
			For: o.For, Idle: o.Idle, Done: o.Done, Timeout: o.Timeout,
		})
		if err != nil {
			return err
		}

		if err := printDriven(out); err != nil {
			return err
		}

		return driven(out, o)
	})
}

// printDriven writes what a session printed while it was waited on to stdout,
// and says so on stderr when that is only the end of it.
func printDriven(out proto.Driven) error {
	if out.Text != "" {
		text := out.Text
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}

		if _, err := io.WriteString(stdout, text); err != nil {
			return err
		}
	}

	if out.Cut {
		_, _ = io.WriteString(os.Stderr,
			"tm: this is the end of what the session printed, which is too much to pass on: tm session read has the rest\n")
	}

	return nil
}

// driven is the error, if any, that the outcome of a drive is.
func driven(out proto.Driven, o Typing) error {
	switch out.Outcome {
	case proto.DriveTimeout:
		why := "the session's program didn't take what was typed"
		if o.waits() {
			why = "what was waited for didn't come"
		}

		return StatusError{Err: errors.New("timed out after " + o.Timeout.String() + ": " + why), Code: ExitTimeout}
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
