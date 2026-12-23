package app

import (
	"io"
	"strconv"
	"strings"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/proto"
)

// This file is `tm port`: what the menu's /forward-port does.

// PortList is `tm port list`: the ports something listens on at the machine
// of the namespace nsVal names — this machine with none named — which is
// what there is to forward to.
func PortList(nsVal string, asJSON bool) error {
	return command(func(c *client.Client) error {
		at := ""

		if nsVal != "" {
			ns, err := namespaceNamed(c, nsVal)
			if err != nil {
				return err
			}

			if err := reach(c, ns); err != nil {
				return err
			}

			// One of this machine's is this machine, which has no name to ask by.
			if ns.IsRemote() {
				at = ns.ID
			}
		}

		ports, err := c.Ports(at)
		if err != nil {
			return err
		}

		if asJSON {
			if ports == nil {
				ports = []proto.Port{}
			}

			return printJSON(stdout, ports)
		}

		cells := make([][]string, 0, len(ports))

		for _, p := range ports {
			pid := ""
			if p.PID > 0 {
				pid = strconv.Itoa(p.PID)
			}

			cells = append(cells, []string{p.Host + ":" + strconv.Itoa(p.Port), portKinds(p), pid, p.Args})
		}

		return printTable(stdout, []string{"ADDRESS", "TAKES", "PID", "COMMAND"}, cells)
	})
}

// portKinds says which of TCP and UDP port p takes.
func portKinds(p proto.Port) string {
	var kinds []string

	if p.TCP {
		kinds = append(kinds, "tcp")
	}

	if p.UDP {
		kinds = append(kinds, "udp")
	}

	return strings.Join(kinds, ",")
}

// ForwardArgs is what `tm port forward` was asked for.
type ForwardArgs struct {
	// NS names the namespace whose machine is the other end.
	NS string
	// Target is the port the forwarded one goes to, or a host and a port, and
	// Listen where to listen: a port, or an address and a port. With no Listen
	// it is Target's port.
	Target, Listen string
	// Reverse has the other machine listen, and this one reach the target.
	Reverse bool
	// Name names the session that forwards the port.
	Name string
}

// PortForward is `tm port forward`: it starts the session that forwards a
// port to or from the machine of a namespace connected from it, as the
// menu's /forward-port does, and prints its id. What forwards is a session
// of this machine: it is listed, read and killed as one.
func PortForward(o ForwardArgs) error {
	f, err := forwardOf(o)
	if err != nil {
		return UsageError{err}
	}

	return command(func(c *client.Client) error {
		ns, err := namespaceNamed(c, o.NS)
		if err != nil {
			return err
		}

		if !ns.IsRemote() {
			return usagef("namespace %s is this machine's: a port is forwarded to or from another", ns.Name)
		}

		if err := reach(c, ns); err != nil {
			return err
		}

		name := o.Name
		if name == "" {
			name = forwardName(f, ns.Name)
		}

		sess, err := c.CreateSession(proto.CreateSession{NS: ns.ID, Name: name, Forward: &f})
		if err != nil {
			return err
		}

		_, err = io.WriteString(stdout, sess.ID+"\n")

		return err
	})
}

// forwardName is what a session that forwards f is called when it is given no
// name, as the menu proposes it: the two ports, the other machine's led by
// what that machine is called.
func forwardName(f proto.Forward, peer string) string {
	from, to := forward.Port(f.Listen), forward.Port(f.Target)

	if f.Remote {
		return peer + ":" + from + " -> " + to
	}

	return from + " -> " + peer + ":" + to
}

// forwardOf is the port o asks to forward, its addresses completed as the
// menu completes what is typed there (see forward.Check). With nowhere to
// listen named it is the target's port, as the menu proposes.
func forwardOf(o ForwardArgs) (proto.Forward, error) {
	f := proto.Forward{Remote: o.Reverse, Listen: o.Listen, Target: o.Target}

	if f.Listen == "" {
		target, err := forward.TargetAddr(o.Target)
		if err != nil {
			return f, err
		}

		f.Listen = forward.Port(target)
	}

	return forward.Check(f)
}
