package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// This file is what tm's commands share: the ones that do without the menu
// what a person does in it (see main.go), each of which connects to the
// server, does one thing and leaves. They keep nothing between runs.

// UsageError is an error in what tm was asked — an argument it doesn't know, a
// session there is none of — rather than in what it did: tm leaves with
// status 2 for it.
type UsageError struct{ Err error }

func (e UsageError) Error() string { return e.Err.Error() }

// Unwrap is the error the usage error is about.
func (e UsageError) Unwrap() error { return e.Err }

// StatusError is an error tm leaves with a status of its own for: Code.
type StatusError struct {
	Err  error
	Code int
}

func (e StatusError) Error() string { return e.Err.Error() }

// Unwrap is the error the status is for.
func (e StatusError) Unwrap() error { return e.Err }

// ExitTimeout is the status tm leaves with when what it waited for didn't
// come in time, as timeout(1) leaves with.
const ExitTimeout = 124

// usagef is a UsageError saying format.
func usagef(format string, args ...any) error {
	return UsageError{fmt.Errorf(format, args...)}
}

// command runs one command against the server, started first when it isn't
// running.
func command(run func(c *client.Client) error) error {
	c, err := connect()
	if err != nil {
		return err
	}

	defer func() { _ = c.Close() }()

	return run(c)
}

// namespaceNamed is the namespace val names: its name, or the start of its
// id. None of that name is an error, never a namespace made: a mistyped -n
// must not leave one behind.
func namespaceNamed(c *client.Client, val string) (proto.Namespace, error) {
	list, err := c.Namespaces()
	if err != nil {
		return proto.Namespace{}, err
	}

	ns, found, err := client.ResolveNamespace(list, val)
	if err != nil {
		return proto.Namespace{}, UsageError{err}
	}

	if !found {
		return proto.Namespace{}, usagef("no namespace %q (see tm namespace list)", val)
	}

	return ns, nil
}

// homeNamespace is the namespace a command works in when it names none: the
// one the menu would open in (see startNamespace), and the default one where
// that is every namespace, or one that is gone.
func homeNamespace(c *client.Client) (proto.Namespace, error) {
	id, status := startNamespace(c)
	if status != "" {
		return proto.Namespace{}, errors.New(status)
	}

	list, err := c.Namespaces()
	if err != nil {
		return proto.Namespace{}, err
	}

	for _, ns := range list {
		if ns.ID == id {
			return ns, nil
		}
	}

	if ns, ok := client.DefaultNamespace(list); ok {
		return ns, nil
	}

	return proto.Namespace{}, errors.New("no default namespace")
}

// reach waits until namespace ns can be asked: at once for one of this
// machine, and once it is connected for one of another, which the server
// connects when something needs it and lets go of when nothing has for a
// while. The server is told this command shows the namespace, as a menu
// would, so it stays connected for as long as the command runs.
func reach(c *client.Client, ns proto.Namespace) error {
	if !ns.IsRemote() {
		return nil
	}

	c.Watch(ns.ID)

	now, err := client.Settle(c, ns.ID)
	if err != nil {
		return fmt.Errorf("namespace %s: %w", ns.Name, err)
	}

	if now.State != "" {
		return fmt.Errorf("namespace %s is %s", ns.Name, now.State)
	}

	return nil
}

// sessionNamed is the session sel names (see client.ResolveSession): among
// the sessions of the namespace nsVal names, or, with none named, among those
// of this machine and of every namespace connected right now.
func sessionNamed(c *client.Client, nsVal, sel string) (proto.Session, error) {
	scope := proto.AllNamespaces

	if nsVal != "" {
		ns, err := namespaceNamed(c, nsVal)
		if err != nil {
			return proto.Session{}, err
		}

		if err := reach(c, ns); err != nil {
			return proto.Session{}, err
		}

		scope = ns.ID
	}

	_, _ = c.Reap()

	list, err := c.Sessions(scope)
	if err != nil {
		return proto.Session{}, err
	}

	sess, found, err := client.ResolveSession(list, sel)
	if err != nil {
		return proto.Session{}, UsageError{err}
	}

	if !found {
		hint := "see tm session list"
		if nsVal == "" {
			hint += "; one in a namespace of another machine is found with -n"
		}

		return proto.Session{}, usagef("no session %q (%s)", sel, hint)
	}

	return sess, nil
}

// printJSON writes v to w as indented JSON.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	return enc.Encode(v)
}

// headName is the head of the column of names in a list.
const headName = "NAME"

// printTable writes rows to w in columns under head, each as wide as its
// widest cell. With no rows it writes nothing: an empty list is no output, as
// ls gives for an empty directory.
func printTable(w io.Writer, head []string, rows [][]string) error {
	if len(rows) == 0 {
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	for _, r := range append([][]string{head}, rows...) {
		// A cell is padded to its column only when another follows it: without
		// its empty last cells a row ends where its text does.
		if _, err := fmt.Fprintln(tw, strings.TrimRight(strings.Join(r, "\t"), "\t")); err != nil {
			return err
		}
	}

	return tw.Flush()
}

// stdout is where the commands write what they were asked for.
var stdout io.Writer = os.Stdout
