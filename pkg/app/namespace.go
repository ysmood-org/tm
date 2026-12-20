package app

import (
	"io"
	"strconv"
	"strings"

	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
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
