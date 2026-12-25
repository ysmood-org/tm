package client

import (
	"slices"
	"strings"
	"sync"

	"github.com/ysmood-org/tm/pkg/proto"
)

// This file finds the machines in reach of this one, and what each has
// connected: what /pass-namespaces looks at before it asks which machine is
// to connect what (see PassAPI). This machine says what it has connected,
// then each of those machines is asked the same through it, and theirs in
// turn, proto.MaxHops machines far.
//
// A Reach is filled in by the answers, whoever asks: the menu asks in the
// background, a machine at a time as the answers come, and Walk asks them
// all and waits.

// ReachMachine is a machine in reach.
type ReachMachine struct {
	// ID tells it from the others, Label is what it is called — the namespace
	// it was reached by — and Host its hostname.
	ID, Label, Host string
	// Via is the path to it: the namespaces to go through, none for this
	// machine. Far names those before the last, for a machine not connected
	// here itself.
	Via []string
	Far string
	// Connected is the namespaces it has connected, by id.
	Connected map[string]bool
}

// ReachSource is a namespace found, which a machine could be made to
// connect.
type ReachSource struct {
	NS proto.Namespace
	// From is the path to the machine that has it — connected, or, for one of
	// this machine's own (Local), as its own.
	From  []string
	Local bool
	// Host is the id of the machine it lives on, once that machine answered;
	// Offline says it couldn't be asked, or didn't answer.
	Host    string
	Offline bool
}

// Reach is what a look at the machines in reach found.
type Reach struct {
	// Machines is the machines found, this one first, and Sources the
	// namespaces found.
	Machines []ReachMachine
	Sources  []ReachSource

	// seen is where each machine is in Machines, and have where each
	// namespace is in Sources, by id.
	seen map[string]int
	have map[string]int

	// own is this machine's namespaces, its own and those it connected, and
	// names what each is shown as here.
	own   []proto.Namespace
	names map[string]string
}

// NewReach is a look that has found nothing yet, from a machine whose
// namespaces — its own and those it connected — are own.
func NewReach(own []proto.Namespace) *Reach {
	return &Reach{seen: map[string]int{}, have: map[string]int{}, own: own, names: DisplayNames(own)}
}

// Answer takes what the machine at the end of path via said of itself, or
// why it didn't, and returns the paths to the machines to ask next: those of
// the namespaces it has connected that weren't seen before, while a path is
// no longer than proto.MaxHops. This machine, with no path, is asked first,
// and must have answered.
func (r *Reach) Answer(via []string, mc proto.Machine, err error) [][]string {
	var src *ReachSource

	if len(via) == 0 {
		if err != nil {
			return nil
		}

		r.locals(mc.ID)
	} else {
		src = &r.Sources[r.have[via[len(via)-1]]]
	}

	if err != nil {
		src.Offline = true

		return nil
	}

	if src != nil {
		src.Host = mc.ID
	}

	return r.expand(via, mc, src)
}

// locals notes this machine's own namespaces as ones that can be passed:
// they live on the machine with id host.
func (r *Reach) locals(host string) {
	for _, n := range r.own {
		if !n.IsRemote() {
			r.have[n.ID] = len(r.Sources)
			r.Sources = append(r.Sources, ReachSource{NS: n, Local: true, Host: host})
		}
	}
}

// expand notes the machine that answered — reached by namespace src, nil for
// this machine — unless it is known, and what it has connected; it returns
// the paths to the machines of those namespaces not seen before.
func (r *Reach) expand(via []string, mc proto.Machine, src *ReachSource) [][]string {
	if _, known := r.seen[mc.ID]; known {
		return nil
	}

	found := ReachMachine{ID: mc.ID, Host: mc.Host, Via: via, Connected: map[string]bool{}}

	if src == nil {
		if def, ok := DefaultNamespace(r.own); ok {
			found.Label = r.Name(def)
		}
	} else {
		found.Label = r.Name(src.NS)
		found.Far = r.Path(via[:len(via)-1], " > ")
	}

	var ask [][]string

	for _, c := range mc.Connected {
		found.Connected[c.ID] = true

		if _, known := r.have[c.ID]; known {
			continue
		}

		offline := strings.HasPrefix(c.State, proto.StateOffline)

		r.have[c.ID] = len(r.Sources)
		r.Sources = append(r.Sources, ReachSource{NS: c, From: via, Offline: offline})

		if !offline && len(via) < proto.MaxHops {
			ask = append(ask, append(slices.Clone(via), c.ID))
		}
	}

	r.seen[found.ID] = len(r.Machines)
	r.Machines = append(r.Machines, found)

	return ask
}

// Name is what namespace ns is called here: as it is shown, for one this
// machine knows, and by its name on the machine that has it otherwise.
func (r *Reach) Name(ns proto.Namespace) string {
	if name, ok := r.names[ns.ID]; ok {
		return name
	}

	return ns.Name
}

// Path names the namespaces of path via, in the order they are gone through,
// with sep between them.
func (r *Reach) Path(via []string, sep string) string {
	names := make([]string, 0, len(via))

	for _, id := range via {
		names = append(names, r.Name(r.Sources[r.have[id]].NS))
	}

	return strings.Join(names, sep)
}

// MachineOf is where in Machines the machine that namespace id lives on is,
// when that machine was found.
func (r *Reach) MachineOf(id string) (int, bool) {
	i, ok := r.have[id]
	if !ok {
		return 0, false
	}

	at, found := r.seen[r.Sources[i].Host]

	return at, found
}

// ReachTarget is a machine in reach to have do something. Offline says it
// couldn't be asked which it is.
type ReachTarget struct {
	ReachMachine

	Offline bool
}

// Others is the machines but from there are to have do something, such as take
// its settings: every other one in reach, then those that couldn't be asked,
// each by the namespace that leads to it — but one on the host of a machine that
// was reached another way, which it is likely to be.
func (r *Reach) Others(from ReachMachine) []ReachTarget {
	var out []ReachTarget

	hosts := map[string]bool{}

	for _, mc := range r.Machines {
		hosts[mc.Host] = true

		if mc.ID != from.ID {
			out = append(out, ReachTarget{ReachMachine: mc})
		}
	}

	for _, src := range r.Sources {
		if !src.Offline || src.NS.Remote == nil || hosts[src.NS.Remote.Host] || len(src.From) >= proto.MaxHops {
			continue
		}

		out = append(out, ReachTarget{Offline: true,
			Label: r.Name(src.NS), Host: src.NS.Remote.Host,
			Via: append(slices.Clone(src.From), src.NS.ID), Far: r.Path(src.From, " > ")})
	}

	return out
}

// Walk looks at the machines in reach, asking each what it has connected,
// those as far from here as each other at the same time, and returns what it
// found. A machine that is off is waited for, as long as its own machine
// waits for it.
func Walk(api interface {
	NamespaceAPI
	PassAPI
},
) (*Reach, error) {
	own, err := api.Namespaces()
	if err != nil {
		return nil, err
	}

	self, err := api.Machine(nil)
	if err != nil {
		return nil, err
	}

	r := NewReach(own)

	for ask := r.Answer(nil, self, nil); len(ask) > 0; {
		type answer struct {
			mc  proto.Machine
			err error
		}

		answers := make([]answer, len(ask))

		var wg sync.WaitGroup

		for i, via := range ask {
			wg.Go(func() {
				mc, err := api.Machine(via)
				answers[i] = answer{mc, err}
			})
		}

		wg.Wait()

		var next [][]string

		for i, a := range answers {
			next = append(next, r.Answer(ask[i], a.mc, a.err)...)
		}

		ask = next
	}

	return r, nil
}

// PassOf is the request that has machine dest connect namespace src.
func PassOf(src ReachSource, dest ReachMachine) proto.Pass {
	p := proto.Pass{ID: src.NS.ID, Name: src.NS.Name, From: src.From, To: dest.Via}
	if src.NS.Remote != nil {
		p.Host = src.NS.Remote.Host
	}

	return p
}

// PassedName is what namespace src is called where how passing it went is
// said: its name, and the host it lives on when that is another machine.
func PassedName(src ReachSource) string {
	name := src.NS.Name
	if src.NS.Remote != nil && src.NS.Remote.Host != "" {
		name += " @ " + src.NS.Remote.Host
	}

	return name
}

// Source is the namespace with the given id, when it was found.
func (r *Reach) Source(id string) (ReachSource, bool) {
	i, ok := r.have[id]
	if !ok {
		return ReachSource{}, false
	}

	return r.Sources[i], true
}
