package app

import (
	"errors"
	"fmt"
	"slices"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/tui"
)

// This file is what the commands that have other machines do something share:
// those with --remote, `tm upgrade` and `tm config`, the machines of the connected
// namespaces, and `tm config copy` and `tm service install --on` any in reach. The
// menu does the same with a screen that says how far it is (see tui.fleetTask).

// machine is one to ask: what it is called and the path to it, or why it
// can't be asked.
type machine struct {
	client.MachineTarget

	err error
}

// connectedMachines is the machine of each namespace connected from another one
// — or of each that nsVals names — each once, however many of its namespaces
// are connected. One that couldn't be asked which it is comes first, once for
// each of its namespaces. A namespace of this machine is refused, own saying
// what does it here.
func connectedMachines(c *client.Client, nsVals []string, own string) ([]machine, error) {
	list, err := c.Namespaces()
	if err != nil {
		return nil, err
	}

	remotes, err := remoteNamespaces(c, list, nsVals, own)
	if err != nil {
		return nil, err
	}

	asks := make([]client.MachineAsk, len(remotes))
	each(len(remotes), func(i int) {
		asks[i].NS = remotes[i]
		asks[i].Machine, asks[i].Err = c.Machine([]string{remotes[i].ID})
	})

	names := client.DisplayNames(list)
	label := func(id string) string { return names[id] }

	var out []machine

	for _, ask := range asks {
		if ask.Err != nil {
			out = append(out, machine{client.MachineTarget{Label: ask.Label(label(ask.NS.ID))}, ask.Err})
		}
	}

	for _, mc := range client.Machines(asks, label) {
		out = append(out, machine{MachineTarget: mc})
	}

	return out, nil
}

// remoteNamespaces is the namespaces connected from other machines among
// list: those nsVals names, or every one when it names none.
func remoteNamespaces(
	c *client.Client, list []proto.Namespace, nsVals []string, own string,
) ([]proto.Namespace, error) {
	var out []proto.Namespace

	for _, val := range nsVals {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return nil, err
		}

		if !ns.IsRemote() {
			return nil, usagef("namespace %s is this machine's: %s", ns.Name, own)
		}

		out = append(out, ns)
	}

	if len(nsVals) > 0 {
		return out, nil
	}

	for _, ns := range list {
		if ns.IsRemote() {
			out = append(out, ns)
		}
	}

	if len(out) == 0 {
		return nil, errors.New(tui.NoFleet)
	}

	return out, nil
}

// onMachines runs do for the path to each of machines, all at the same time,
// and prints what it says of each, a line each. One it fails for is said to be
// failed, with why, and so is the count of them, as the error.
func onMachines(machines []machine, failed string, do func(via []string) (string, error)) error {
	said := make([]string, len(machines))

	each(len(machines), func(i int) {
		if machines[i].err == nil {
			said[i], machines[i].err = do(machines[i].Via)
		}
	})

	return tellMachines(machines, said, failed)
}

// tellMachines prints what is said of each of machines, as onMachines does.
func tellMachines(machines []machine, said []string, failed string) error {
	n := 0

	for i, mc := range machines {
		if mc.err != nil {
			n++

			said[i] = failed + ": " + mc.err.Error()
		}

		if _, err := fmt.Fprintf(stdout, "%s: %s\n", mc.Label, said[i]); err != nil {
			return err
		}
	}

	if n > 0 {
		return fmt.Errorf("%d %s", n, failed)
	}

	return nil
}

// otherMachines is the machines in reach that vals name, as `tm namespace reach`
// names them, each once; "*" is every one but from. That one is refused with own.
func otherMachines(r *client.Reach, from client.ReachMachine, vals []string, own error) ([]machine, error) {
	var out []machine

	add := func(mc client.ReachMachine, err error) {
		if !slices.ContainsFunc(out, func(m machine) bool { return slices.Equal(m.Via, mc.Via) }) {
			out = append(out, machine{client.MachineTarget{Label: reachLabel(r, mc), Via: mc.Via}, err})
		}
	}

	for _, val := range vals {
		if val == proto.AllNamespaces {
			for _, t := range r.Others(from) {
				if t.Offline {
					add(t.ReachMachine, errors.New("it is "+proto.StateOffline))
				} else {
					add(t.ReachMachine, nil)
				}
			}

			continue
		}

		mc, err := reachMachine(r, val)
		if err != nil {
			return nil, err
		}

		if mc.ID == from.ID {
			return nil, own
		}

		add(mc, nil)
	}

	if len(out) == 0 {
		return nil, errors.New("no other machine is in reach (see tm namespace reach)")
	}

	return out, nil
}

// reachLabel is what machine mc is called where how something went there is
// said: the way it is named, and its host.
func reachLabel(r *client.Reach, mc client.ReachMachine) string {
	if len(mc.Via) == 0 {
		return mc.Label
	}

	return machinePath(r, mc) + " @ " + mc.Host
}
