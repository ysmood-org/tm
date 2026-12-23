package app

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/dirs"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/tui"
)

// This file is `tm session`: the commands for sessions.

// shortID is how much of a session's id a list shows: enough to name the
// session by (see client.ResolveSession), and to tell it from the others.
const shortID = 8

// sessionRow is a session as `tm session list --json` writes it.
type sessionRow struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Namespace   string         `json:"namespace"`
	NamespaceID string         `json:"namespaceId"`
	Cwd         string         `json:"cwd,omitempty"`
	CreatedAt   time.Time      `json:"createdAt"`
	Stopped     string         `json:"stopped,omitempty"`
	OlderTM     bool           `json:"olderTm,omitempty"`
	Forward     *proto.Forward `json:"forward,omitempty"`
	// Peer is the machine that runs a session it said forwards a port through
	// this one (see proto.Session.Peer).
	Peer string `json:"peer,omitempty"`
}

// state is what a list says of a session that is not simply running a shell.
func (r sessionRow) state() string {
	switch {
	case r.Peer != "":
		return "forwarded by " + r.Peer + ", which runs it"
	case r.Stopped != "":
		return "stopped"
	case r.OlderTM:
		return "started by an older tm"
	case r.Forward != nil && r.Forward.Remote:
		return "forwards " + r.Forward.Listen + " there to " + r.Forward.Target
	case r.Forward != nil:
		return "forwards " + r.Forward.Listen + " to " + r.Forward.Target + " there"
	}

	return ""
}

// SessionList is `tm session list`: the sessions of the namespace nsVal names
// — every one for "*", and with none named the one the menu would open in.
func SessionList(nsVal string, asJSON bool) error {
	return command(func(c *client.Client) error {
		scope, err := listScope(c, nsVal)
		if err != nil {
			return err
		}

		_, _ = c.Reap()

		list, err := c.Sessions(scope)
		if err != nil {
			return err
		}

		all, err := c.Namespaces()
		if err != nil {
			return err
		}

		names := client.DisplayNames(all)
		rows := make([]sessionRow, 0, len(list))

		for _, s := range list {
			rows = append(rows, sessionRow{
				ID: s.ID, Name: s.Name, Namespace: names[s.Namespace], NamespaceID: s.Namespace,
				Cwd: s.Cwd, CreatedAt: s.CreatedAt, Stopped: s.Stopped, OlderTM: s.Incompatible, Forward: s.Forward,
				Peer: s.Peer,
			})
		}

		if asJSON {
			return printJSON(stdout, rows)
		}

		cells := make([][]string, 0, len(rows))
		for _, r := range rows {
			cells = append(cells, []string{r.ID[:min(shortID, len(r.ID))], r.Name, r.Namespace, r.Cwd, r.state()})
		}

		return printTable(stdout, []string{"ID", "NAME", "NAMESPACE", "DIRECTORY", ""}, cells)
	})
}

// listScope is the namespace a list is of, as the server names it: nsVal's,
// which may be every one, or the one the menu would open in.
func listScope(c *client.Client, nsVal string) (string, error) {
	if nsVal == proto.AllNamespaces {
		return nsVal, nil
	}

	ns, err := namespaceOr(c, nsVal)
	if err != nil {
		return "", err
	}

	return ns.ID, reach(c, ns)
}

// namespaceOr is the namespace nsVal names, or the one a command works in
// when it names none (see homeNamespace).
func namespaceOr(c *client.Client, nsVal string) (proto.Namespace, error) {
	if nsVal == "" {
		return homeNamespace(c)
	}

	return namespaceNamed(c, nsVal)
}

// NewSession is what `tm session new` was asked for.
type NewSession struct {
	// NS names the namespace, Name the session and Cwd where its shell starts;
	// each may be empty.
	NS, Name, Cwd string
}

// SessionNew is `tm session new`: it starts a session as the menu's
// /new-session does — from where this tm runs, with its environment and
// shell, under the name tm proposes for the directory when none is given —
// and prints its id.
func SessionNew(o NewSession) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceOr(c, o.NS)
		if err != nil {
			return err
		}

		if err := reach(c, ns); err != nil {
			return err
		}

		from := origin()
		req := proto.CreateSession{NS: ns.ID, Name: o.Name, Env: from.Env, Shell: from.Shell}

		if req.Cwd, err = startDir(o.Cwd, from.Cwd, ns.IsRemote()); err != nil {
			return err
		}

		if strings.TrimSpace(req.Name) == "" {
			if req.Name, err = c.ProposeName(ns.ID, req.Cwd); err != nil {
				return err
			}
		}

		sess, err := c.CreateSession(req)
		if err != nil {
			return err
		}

		_, err = io.WriteString(stdout, sess.ID+"\n")

		return err
	})
}

// startDir is the directory a session asked to start in dir starts in, as the
// server takes it: one that starts nowhere is from cwd, where this tm runs, not
// from where the server does. With none asked for it is cwd. A directory of
// this machine means nothing on another: there one that starts nowhere is from
// the home directory, as `tm copy` has it, and with none asked for the session
// starts where that machine puts it.
func startDir(dir, cwd string, far bool) (string, error) {
	switch {
	case dir == "" && far:
		return "", nil
	case dir == "" && cwd == "":
		return "", errors.New("the directory tm is run in is gone: say where to start with --cwd")
	case dir == "":
		return cwd, nil
	case far:
		return farAbs(dir), nil
	case dir == "~", strings.HasPrefix(dir, "~/"):
		return dirs.Expand(dir)
	}

	return filepath.Abs(dir)
}

// SessionAttach is `tm session attach`: tm opened on a session, as picking
// it in the menu opens it. Run in a session's shell it hands the terminal
// over, as the menu does there (see runInSession).
func SessionAttach(nsVal, sel string) error {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return usagef("attach needs a terminal")
	}

	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		if host := os.Getenv(config.EnvSession); host != "" {
			return attachFromSession(c, host, sess)
		}

		askDiskAccess(c)

		keys := holdKeys()
		defer keys.release()

		return menuLoop(c, keys, menuState{}, sess.Namespace, sess.ID)
	})
}

// attachFromSession moves the terminal of the tm this session is attached
// from to sess — or, when that tm can't reach it, attaches it from here,
// nested.
func attachFromSession(c *client.Client, host string, sess proto.Session) error {
	if sess.ID == host {
		return usagef("this is session %s already", sess.Name)
	}

	tgt := proto.SwitchTarget{NS: sess.Namespace, ID: sess.ID, Name: sessionName(c, sess.Namespace, sess.ID)}

	err := c.SwitchSession(host, tgt)
	if proto.IsOutOfReach(err) {
		keys := holdKeys()
		defer keys.release()

		return runNested(c, keys, currentSession(c), sess.Namespace, sess.ID)
	}

	return err
}

// SessionRename is `tm session rename`.
func SessionRename(nsVal, sel, name string) error {
	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		return c.RenameSession(sess.Namespace, sess.ID, name)
	})
}

// SessionInspect is `tm session inspect`: what /inspect-session pages, drawn
// or plain as `tm status` is, or with asJSON as JSON.
func SessionInspect(nsVal, sel string, asJSON bool) error {
	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		s, err := client.InspectSession(c, sess.Namespace, sess.ID)
		if err != nil {
			return err
		}

		if asJSON {
			return printJSON(stdout, s)
		}

		return printPage(func(width int) (string, error) {
			return tui.SessionPage(c, s, os.Getenv(config.EnvSession), width), nil
		})
	})
}

// SessionClear is `tm session clear`: the session's history wiped.
func SessionClear(nsVal, sel string) error {
	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		return c.ClearHistory(sess.Namespace, sess.ID)
	})
}

// SessionKill is `tm session kill`.
func SessionKill(nsVal, sel string) error {
	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		return c.KillSession(sess.Namespace, sess.ID)
	})
}

// ReadSession is what `tm session read` was asked for.
type ReadSession struct {
	// Lines is how many lines to print, the last ones; 0 is all of them.
	Lines int
	// Color keeps the colors and links the session printed its text with.
	Color bool
	// Screen prints only what the session's screen shows now, which for a
	// session inside a full-screen app is that app's screen: no history has it.
	Screen bool
}

// lineBytes is how many bytes of history are fetched for each line asked
// for, and minTail the least fetched at all: generous, since a line dense
// with colors is long, and since more is fetched only when that fell short.
const (
	lineBytes = 2 << 10
	minTail   = 1 << 20
)

// SessionRead is `tm session read`: the session's history — what scrolled off
// its screen, then what the screen shows — or the end of it.
func SessionRead(nsVal, sel string, o ReadSession) error {
	if o.Lines < 0 {
		return usagef("--lines takes a number of lines, or 0 for all of them")
	}

	return command(func(c *client.Client) error {
		sess, err := sessionNamed(c, nsVal, sel)
		if err != nil {
			return err
		}

		out := bufio.NewWriter(stdout)

		if o.Screen {
			view, err := c.View(sess.Namespace, sess.ID)
			if err != nil {
				return err
			}

			if err := writeLines(out, []string{view}, o.Color); err != nil {
				return err
			}

			return out.Flush()
		}

		if err := readHistory(c, sess, o, out); err != nil {
			return err
		}

		return out.Flush()
	})
}

// readHistory writes sess's history to w as o asks. The end of a history is
// read from the end of it, so the last lines of a long one cost no more than
// those of a short one: all of it is read only when that end held fewer lines
// than were asked for.
func readHistory(c *client.Client, sess proto.Session, o ReadSession, w io.Writer) error {
	if o.Lines > 0 {
		hist, partial, err := c.HistoryTail(sess.Namespace, sess.ID, max(minTail, o.Lines*lineBytes))
		if err != nil {
			return err
		}

		lines, err := lastLines(hist, o.Lines)
		_ = hist.Close()

		if err != nil {
			return err
		}

		if !partial || len(lines) == o.Lines {
			return writeLines(w, lines, o.Color)
		}
	}

	hist, err := c.History(sess.Namespace, sess.ID)
	if err != nil {
		return err
	}

	defer func() { _ = hist.Close() }()

	if o.Lines == 0 {
		if o.Color {
			_, err = io.Copy(w, hist)

			return err
		}

		return writePlain(w, hist)
	}

	lines, err := lastLines(hist, o.Lines)
	if err != nil {
		return err
	}

	return writeLines(w, lines, o.Color)
}

// lastLines reads r to its end and returns its last n lines, each with its
// line end when it has one.
func lastLines(r io.Reader, n int) ([]string, error) {
	in := bufio.NewReader(r)
	ring := make([]string, 0, n)
	next := 0

	for {
		line, err := in.ReadString('\n')

		if line != "" {
			if len(ring) < n {
				ring = append(ring, line)
			} else {
				ring[next] = line
				next = (next + 1) % n
			}
		}

		if err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, err
			}

			return append(ring[next:], ring[:next]...), nil
		}
	}
}

// writeLines writes lines of history to w, with their colors or without.
func writeLines(w io.Writer, lines []string, color bool) error {
	for _, line := range lines {
		if !color {
			line = ansi.Strip(line)
		}

		if _, err := io.WriteString(w, line); err != nil {
			return err
		}
	}

	return nil
}
