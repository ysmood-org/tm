package client

import "github.com/ysmood-org/tm/pkg/proto"

// This file tells the machines the connected namespaces live on apart, for
// what is done once to each machine however many of its namespaces are
// connected: /remote-upgrade and /remote-configure.

// MachineAsk is a connected namespace whose machine was asked which it is
// (see PassAPI.Machine), and what it answered, or why it didn't.
type MachineAsk struct {
	NS      proto.Namespace
	Machine proto.Machine
	Err     error
}

// Label is what the machine asked about is called: label, which is what its
// namespace is shown as, and the machine's host.
func (a MachineAsk) Label(label string) string {
	host := a.Machine.Host

	if host == "" && a.NS.Remote != nil {
		host = a.NS.Remote.Host
	}

	if host == "" {
		return label
	}

	return label + " @ " + host
}

// MachineTarget is a machine to do something to: what it is called, and the
// path to it.
type MachineTarget struct {
	Label string
	Via   []string
}

// Machines is the machines that answered asks, each once, reached by the
// first of its namespaces; label is what a namespace is shown as, by its id.
// A machine that doesn't say which it is can't be told from another, and
// counts as one of its own.
func Machines(asks []MachineAsk, label func(id string) string) []MachineTarget {
	seen := map[string]bool{}
	out := []MachineTarget{}

	for _, ask := range asks {
		if ask.Err != nil || seen[ask.Machine.ID] {
			continue
		}

		if ask.Machine.ID != "" {
			seen[ask.Machine.ID] = true
		}

		out = append(out, MachineTarget{Label: ask.Label(label(ask.NS.ID)), Via: []string{ask.NS.ID}})
	}

	return out
}
