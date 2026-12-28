package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/tui"
)

// This file is `tm namespace`: the commands for namespaces.

// namespaceRow is a namespace as `tm namespace list --json` writes it.
type namespaceRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default,omitempty"`
	Shared  bool   `json:"shared,omitempty"`
	// Host is the machine a namespace connected from another one lives on.
	Host string `json:"host,omitempty"`
	// State is how a shared or connected namespace is doing, when there is
	// something to say (see proto.Namespace.State).
	State    string `json:"state,omitempty"`
	Sessions int    `json:"sessions"`
}

// notes is what a list says of a namespace beside its name.
func (r namespaceRow) notes() string {
	var out []string

	if r.Default {
		out = append(out, "default")
	}

	if r.Shared {
		out = append(out, "shared")
	}

	if r.Host != "" {
		out = append(out, "of "+r.Host)
	}

	if r.State != "" {
		out = append(out, r.State)
	}

	return strings.Join(out, ", ")
}

// NamespaceList is `tm namespace list`: every namespace, this machine's and
// those connected from others. One of another machine is not connected to
// count its sessions: its count is what the server last heard.
func NamespaceList(asJSON bool) error {
	return command(func(c *client.Client) error {
		list, err := c.Namespaces()
		if err != nil {
			return err
		}

		_, _ = c.Reap()

		sessions, err := c.Sessions(proto.AllNamespaces)
		if err != nil {
			return err
		}

		local := map[string]int{}
		for _, s := range sessions {
			local[s.Namespace]++
		}

		rows := make([]namespaceRow, 0, len(list))

		for _, ns := range list {
			r := namespaceRow{
				ID: ns.ID, Name: ns.Name, Default: ns.Default, Shared: ns.Shared,
				State: ns.State, Sessions: local[ns.ID],
			}

			if ns.IsRemote() {
				r.Host, r.Sessions = ns.Remote.Host, ns.Sessions
			}

			rows = append(rows, r)
		}

		if asJSON {
			return printJSON(stdout, rows)
		}

		cells := make([][]string, 0, len(rows))
		for _, r := range rows {
			cells = append(cells, []string{r.ID[:min(shortID, len(r.ID))], r.Name, strconv.Itoa(r.Sessions), r.notes()})
		}

		return printTable(stdout, []string{"ID", headName, "SESSIONS", ""}, cells)
	})
}

// NamespaceNew is `tm namespace new`: it makes a namespace and prints its id.
func NamespaceNew(name string) error {
	return command(func(c *client.Client) error {
		ns, err := c.CreateNamespace(name)
		if err != nil {
			return err
		}

		_, err = io.WriteString(stdout, ns.ID+"\n")

		return err
	})
}

// NamespaceRename is `tm namespace rename`. One connected from another machine
// is renamed there, as the menu renames it.
func NamespaceRename(val, name string) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		if err := reach(c, ns); err != nil {
			return err
		}

		return c.RenameNamespace(ns.ID, name)
	})
}

// NamespaceInspect is `tm namespace inspect`: what /inspect-namespace pages,
// drawn or plain as `tm status` is, or with asJSON as JSON. A namespace of
// another machine is connected first; that it can't be reached is an answer,
// not an error.
func NamespaceInspect(val string, asJSON bool) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		n, err := client.Inspect(c, ns.ID)
		if err != nil {
			return err
		}

		if asJSON {
			return printJSON(stdout, n)
		}

		return printPage(func(width int) (string, error) {
			return tui.NamespacePage(c, n, os.Getenv(config.EnvSession), width), nil
		})
	})
}

// pingRow is a namespace that was pinged, as `tm namespace ping --json` writes it:
// how its machine is reached, or why it isn't.
type pingRow struct {
	proto.Link

	ID    string `json:"id"`
	Name  string `json:"name"`
	Host  string `json:"host"`
	Error string `json:"error,omitempty"`
}

// NamespacePing is `tm namespace ping`: it pings the machine of each namespace
// vals names, or of every one connected from another machine for "*" or none
// named, all at the same time, as /ping does. That one doesn't answer is an error,
// once it is said how each is reached.
func NamespacePing(vals []string, asJSON bool) error {
	return command(func(c *client.Client) error {
		list, err := c.Namespaces()
		if err != nil {
			return err
		}

		if slices.Contains(vals, proto.AllNamespaces) {
			vals = nil
		}

		remotes, err := remoteNamespaces(c, list, vals, "there is no other to ping")
		if err != nil {
			return err
		}

		pinged := make([]client.Pinged, len(remotes))
		each(len(remotes), func(i int) {
			l, err := c.Ping(remotes[i].ID)
			pinged[i] = client.Pinged{NS: remotes[i], Link: l, Err: err}
		})

		names := client.DisplayNames(list)

		if err := printPinged(pinged, names, asJSON); err != nil {
			return err
		}

		failed := 0

		for _, p := range pinged {
			if p.Err != nil {
				failed++
			}
		}

		if failed > 0 {
			return fmt.Errorf("%d of %d didn't answer", failed, len(pinged))
		}

		return nil
	})
}

// printPinged writes what was pinged, each called what names has for it.
func printPinged(list []client.Pinged, names map[string]string, asJSON bool) error {
	if !asJSON {
		return printTable(stdout, []string{headName, "HOST", "ROUND TRIP", "REACHED"},
			tui.PingCells(list, func(id string) string { return names[id] }))
	}

	rows := make([]pingRow, 0, len(list))

	for _, p := range list {
		r := pingRow{ID: p.NS.ID, Name: p.NS.Name, Host: p.NS.Remote.Host, Link: p.Link}
		if p.Err != nil {
			r.Error = p.Err.Error()
		}

		rows = append(rows, r)
	}

	return printJSON(stdout, rows)
}

// NamespaceDrop is `tm namespace drop`. It asks nothing, since it ends
// nothing: the sessions of a namespace of this machine move, still running,
// to the default one, and one connected from another machine is only
// forgotten here.
func NamespaceDrop(val string) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		return c.DropNamespace(ns.ID)
	})
}

// A shared namespace's address lets a machine use the namespace's shells as
// the user, so the commands here keep it as private as the menu does: it is
// shown on a page of its own, which leaves nothing in the scrollback, written
// to stdout only when asked, and never taken as an argument, which the
// shell's history and ps would both keep.

// NamespaceShare is `tm namespace share`: it shares the namespace val names and
// shows an address of it, a new one each time, which lets in one machine, for a
// few minutes, as in the menu.
//
// The address is shown on the page /share-namespace shows it on, on a
// terminal, and written to stdout alone when toStdout asks. With neither it is
// an error, before anything is shared: stdout is a pipe for whatever an agent
// runs, so a pipe alone is no sign that anyone asked for the address.
func NamespaceShare(val string, toStdout bool) error {
	onTerminal := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	if !toStdout && !onTerminal {
		return usagef("the address is shown on a terminal, and this is none: --print writes it to stdout instead")
	}

	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		addr, err := c.ShareNamespace(ns.ID)
		if err != nil {
			return err
		}

		if toStdout {
			_, err = io.WriteString(stdout, addr+"\n")

			return err
		}

		return tui.ShowAddress(c, ns.ID, ns.Name, addr, os.Stdin, os.Stdout)
	})
}

// NamespaceMachines is `tm namespace machines`: the machines let into the shared
// namespace val names.
func NamespaceMachines(val string, asJSON bool) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		list, err := c.LetInMachines(ns.ID)
		if err != nil {
			return err
		}

		if asJSON {
			return printJSON(stdout, list)
		}

		names := client.MachineNames(list)
		cells := make([][]string, 0, len(list))

		for _, m := range list {
			at, note := "", ""
			if !m.At.IsZero() {
				at = m.At.Format(time.DateTime)
			}

			if m.Connected {
				note = "connected"
			}

			by := names[m.By]
			if by == "" && m.By != "" {
				by = m.By[:min(shortID, len(m.By))] // removed since
			}

			cells = append(cells, []string{m.ID[:min(shortID, len(m.ID))], names[m.ID], at, by, note})
		}

		return printTable(stdout, []string{"ID", headName, "LET IN", "BY", ""}, cells)
	})
}

// NamespaceRemove is `tm namespace remove`: it removes the machines vals names
// from those let into the shared namespace val names, and with theirs those that
// they let in, too. Without, it says on stderr which of those stay.
func NamespaceRemove(val string, vals []string, theirs bool) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		list, err := c.LetInMachines(ns.ID)
		if err != nil {
			return err
		}

		ids := make([]string, 0, len(vals))

		for _, v := range vals {
			m, found, err := client.ResolveMachine(list, v)
			if err != nil {
				return UsageError{err}
			}

			if !found {
				return usagef("no machine %q was let in (see tm namespace machines)", v)
			}

			ids = append(ids, m.ID)
		}

		names := client.MachineNames(list)
		stay := make([]string, 0, len(list))

		for _, m := range client.LetInBy(list, ids) {
			if theirs {
				ids = append(ids, m.ID)
			} else {
				stay = append(stay, names[m.ID])
			}
		}

		if err := c.RemoveMachines(ns.ID, ids); err != nil {
			return err
		}

		if len(stay) > 0 {
			_, _ = io.WriteString(os.Stderr, "still let in, by those removed: "+strings.Join(stay, ", ")+"\n")
		}

		return nil
	})
}

// NamespaceUnshare is `tm namespace unshare`: every machine let in is cut off.
func NamespaceUnshare(val string) error {
	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		return c.UnshareNamespace(ns.ID)
	})
}

// NamespaceConnect is `tm namespace connect`: it adds the namespace another
// machine shares, whose address it reads from stdin — typed without echo,
// when that is a terminal — and prints the namespace's id.
func NamespaceConnect() error {
	addr, err := readAddress()
	if err != nil {
		return err
	}

	if addr == "" {
		return usagef("no address: it is read from stdin")
	}

	return command(func(c *client.Client) error {
		ns, err := c.Connect(addr)
		if err != nil {
			return err
		}

		_, err = io.WriteString(stdout, ns.ID+"\n")

		return err
	})
}

// readAddress reads a namespace's address from stdin: its first line.
func readAddress() (string, error) {
	if term.IsTerminal(os.Stdin.Fd()) {
		_, _ = io.WriteString(os.Stderr, "Address (it is not shown): ")

		line, err := term.ReadPassword(os.Stdin.Fd())

		_, _ = io.WriteString(os.Stderr, "\n")

		return strings.TrimSpace(string(line)), err
	}

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}

	return strings.TrimSpace(line), nil
}

// reachRow is a machine as `tm namespace reach --json` writes it.
type reachRow struct {
	// Machine names the machine by the namespaces it is reached through, as
	// `tm namespace pass --to` takes it: "." is this one.
	Machine string `json:"machine"`
	ID      string `json:"id"`
	Host    string `json:"host"`
	// Connected is the namespaces it has connected from other machines.
	Connected []reachNamespace `json:"connected"`
}

// reachNamespace is a namespace a machine in reach has connected.
type reachNamespace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host,omitempty"`
	Offline bool   `json:"offline,omitempty"`
}

// machinePath names machine mc by the namespaces it is reached through.
func machinePath(r *client.Reach, mc client.ReachMachine) string {
	if len(mc.Via) == 0 {
		return "."
	}

	return r.Path(mc.Via, "/")
}

// NamespaceReach is `tm namespace reach`: the machines in reach of this one —
// those of the namespaces it has connected, those of the namespaces they
// have, and so on, as far as /pass-namespaces looks — and what each has
// connected. It is what there is to pass, and to whom.
func NamespaceReach(asJSON bool) error {
	return command(func(c *client.Client) error {
		r, err := client.Walk(c)
		if err != nil {
			return err
		}

		rows := make([]reachRow, 0, len(r.Machines))

		for _, mc := range r.Machines {
			row := reachRow{Machine: machinePath(r, mc), ID: mc.ID, Host: mc.Host, Connected: []reachNamespace{}}

			// In the order they were found, which is the order they are listed in.
			for _, src := range r.Sources {
				if !mc.Connected[src.NS.ID] {
					continue
				}

				ns := reachNamespace{ID: src.NS.ID, Name: r.Name(src.NS), Offline: src.Offline}
				if src.NS.Remote != nil {
					ns.Host = src.NS.Remote.Host
				}

				row.Connected = append(row.Connected, ns)
			}

			rows = append(rows, row)
		}

		if asJSON {
			return printJSON(stdout, rows)
		}

		cells := make([][]string, 0, len(rows))

		for _, row := range rows {
			names := make([]string, 0, len(row.Connected))

			for _, ns := range row.Connected {
				name := ns.Name
				if ns.Offline {
					name += " (offline)"
				}

				names = append(names, name)
			}

			cells = append(cells, []string{row.Machine, row.Host, strings.Join(names, ", ")})
		}

		return printTable(stdout, []string{"MACHINE", "HOST", "HAS CONNECTED"}, cells)
	})
}

// PassArgs is what `tm namespace pass` was asked for.
type PassArgs struct {
	// Namespaces names the namespaces to pass, and To the machine that is to
	// connect them, as `tm namespace reach` names it.
	Namespaces []string
	To         string
	// Own lets one of this machine's own namespaces be passed, which shares
	// it.
	Own bool
}

// NamespacePass is `tm namespace pass`: it has a machine in reach connect
// namespaces another has, as /pass-namespaces does, so that it reaches them
// without the machines in between. How it went is said for each namespace.
func NamespacePass(o PassArgs) error {
	return command(func(c *client.Client) error {
		r, err := client.Walk(c)
		if err != nil {
			return err
		}

		dest, err := reachMachine(r, o.To)
		if err != nil {
			return err
		}

		srcs := make([]client.ReachSource, 0, len(o.Namespaces))

		for _, val := range o.Namespaces {
			src, err := reachSource(r, val)
			if err != nil {
				return err
			}

			if src.Local && !o.Own && src.Host != dest.ID {
				return usagef("namespace %s is this machine's own, and passing it shares it: say so with --own", r.Name(src.NS))
			}

			srcs = append(srcs, src)
		}

		failed := 0

		for _, src := range srcs {
			name := client.PassedName(src)

			switch already, err := passOne(c, src, dest); {
			case err != nil:
				failed++

				_, _ = io.WriteString(stdout, name+": not passed to "+dest.Label+": "+err.Error()+"\n")
			case already:
				_, _ = io.WriteString(stdout, name+": "+dest.Label+" has it already\n")
			default:
				_, _ = io.WriteString(stdout, name+": passed to "+dest.Label+"\n")
			}
		}

		if failed > 0 {
			return errors.New(strconv.Itoa(failed) + " not passed")
		}

		return nil
	})
}

// passOne has machine dest connect namespace src, unless it has it: as its
// own, which is an error, or connected already.
func passOne(c *client.Client, src client.ReachSource, dest client.ReachMachine) (already bool, err error) {
	switch {
	case src.Host == dest.ID:
		return false, errors.New("it is that machine's own")
	case dest.Connected[src.NS.ID]:
		return true, nil
	}

	return c.PassNamespace(client.PassOf(src, dest))
}

// reachMachine is the machine to names, among those r found: by the
// namespaces it is reached through, "." being this one.
func reachMachine(r *client.Reach, to string) (client.ReachMachine, error) {
	paths := make([]string, 0, len(r.Machines))

	for _, mc := range r.Machines {
		path := machinePath(r, mc)
		if path == strings.Trim(to, "/") || (to == "" && path == ".") {
			return mc, nil
		}

		paths = append(paths, path)
	}

	return client.ReachMachine{}, usagef("no machine %q in reach: there is %s (see tm namespace reach)",
		to, strings.Join(paths, ", "))
}

// reachSource is the namespace val names, among those r found: by what it
// is called here, by its name where it lives, or by the start of its id.
func reachSource(r *client.Reach, val string) (client.ReachSource, error) {
	var hits []client.ReachSource

	for _, src := range r.Sources {
		if r.Name(src.NS) == val || src.NS.Name == val || (val != "" && strings.HasPrefix(src.NS.ID, val)) {
			hits = append(hits, src)
		}
	}

	switch len(hits) {
	case 0:
		return client.ReachSource{}, usagef("no namespace %q in reach (see tm namespace reach)", val)
	case 1:
		return hits[0], nil
	}

	cands := make([]string, 0, len(hits))
	for _, src := range hits {
		cands = append(cands, client.PassedName(src)+" ("+src.NS.ID[:min(shortID, len(src.NS.ID))]+")")
	}

	return client.ReachSource{}, usagef("namespace %s is ambiguous: %s", val, strings.Join(cands, ", "))
}
