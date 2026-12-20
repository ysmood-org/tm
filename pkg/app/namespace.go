package app

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/tui"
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

		return printTable(stdout, []string{"ID", "NAME", "SESSIONS", ""}, cells)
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

// NamespaceShare is `tm namespace share`, and with rotate `tm namespace
// rotate`: it shares the namespace val names — or gives it a new address,
// which cuts off every machine let in — and shows the address. Showing it
// lets in the next machine to connect, for a few minutes, as in the menu.
//
// The address is shown on the page /share-namespace shows it on, on a
// terminal, and written to stdout alone when toStdout asks. With neither it is
// an error, before anything is shared: stdout is a pipe for whatever an agent
// runs, so a pipe alone is no sign that anyone asked for the address.
func NamespaceShare(val string, rotate, toStdout bool) error {
	onTerminal := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	if !toStdout && !onTerminal {
		return usagef("the address is shown on a terminal, and this is none: --print writes it to stdout instead")
	}

	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return err
		}

		share := c.ShareNamespace
		if rotate {
			share = c.RotateNamespace
		}

		addr, err := share(ns.ID)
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
