//go:build unix

package server

import (
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood-org/tm/pkg/transport"
)

// shares has e share a new namespace called name, with one session in it,
// which to connects.
func (e *shareEnv) shares(name string, to *shareEnv) proto.Namespace {
	e.Helper()

	ns, err := e.c.CreateNamespace(name)
	e.E(err)

	e.E(e.st.SaveSession(store.Session{ID: name + "1", Name: name + "1", Namespace: ns.ID}))

	addr, err := e.c.ShareNamespace(ns.ID)
	e.E(err)

	_, err = to.c.Connect(addr)
	to.E(err)

	return ns
}

// connected reports whether e has namespace ns connected from another machine.
func (e *shareEnv) connected(ns proto.Namespace) bool {
	far, ok := e.namespace(ns.ID)

	return ok && far.IsRemote()
}

// machine asks the machine at the end of path via from e which it is.
func (e *shareEnv) machine(via ...string) proto.Machine {
	e.Helper()

	m, err := e.c.Machine(via)
	e.E(err)

	return m
}

// pass has e pass namespace ns, which the machine at the end of from has, to
// the one at the end of to.
func (e *shareEnv) pass(ns proto.Namespace, from, to []string) (bool, error) {
	return e.c.PassNamespace(proto.Pass{ID: ns.ID, Name: ns.Name, Host: store.HostName(), From: from, To: to})
}

// ids is the ids of the namespaces machine m has connected.
func ids(m proto.Machine) []string {
	out := make([]string, 0, len(m.Connected))

	for _, ns := range m.Connected {
		out = append(out, ns.ID)
	}

	return out
}

// A machine learns what the machines it reaches have connected, each asked
// through the ones before it, and passes a namespace one of them has to
// itself, or to another of them: w, which connected x, which connected y,
// which connected q, comes to have q's namespace connected, on a connection of
// its own that works with x and y down, and has x connect it too.
func TestPassNamespaces(t *testing.T) {
	x := setupShare(t)
	w, y, q := x.second(t), x.second(t), x.second(t)

	hub := x.shares("hub", w)
	yard := y.shares("yard", x)
	quay := q.shares("quay", y)

	// Each machine says which it is, and what it has connected: no address.
	def, err := w.st.EnsureDefaultNamespace()
	w.E(err)

	me := w.machine()
	w.Eq(me.ID, def.ID)
	w.Eq(me.Host, store.HostName())
	w.Eq(ids(me), []string{hub.ID})
	w.Eq(me.Connected[0].Remote.Addr, "")

	w.Eq(ids(w.machine(hub.ID)), []string{yard.ID})
	w.Eq(ids(w.machine(hub.ID, yard.ID)), []string{quay.ID})

	far := w.machine(hub.ID, yard.ID, quay.ID)
	w.Len(far.Connected, 0)
	w.Neq(far.ID, me.ID)

	// A path goes through what is connected, and no further than MaxHops.
	_, err = w.c.Machine([]string{hub.ID, quay.ID})
	w.Has(err.Error(), "isn't connected there")

	_, err = w.c.Machine(make([]string, proto.MaxHops+1))
	w.Has(err.Error(), "too far")

	// To this machine, from the one that has it, two machines away.
	already, err := w.pass(quay, []string{hub.ID, yard.ID}, nil)
	w.E(err)
	w.False(already)
	w.True(w.connected(quay))

	already, err = w.pass(quay, []string{hub.ID, yard.ID}, nil)
	w.E(err)
	w.True(already)

	// To another machine: x, from y.
	x.False(x.connected(quay))

	_, err = w.pass(quay, []string{hub.ID, yard.ID}, []string{hub.ID})
	w.E(err)
	x.True(x.connected(quay))

	// And what this machine has connected itself, to one further on: y.
	_, err = w.pass(quay, nil, []string{hub.ID, yard.ID})
	w.E(err)

	already, err = w.pass(hub, nil, []string{hub.ID, yard.ID})
	w.E(err)
	w.False(already)
	y.True(y.connected(hub))

	// Not to the machine it lives on.
	_, err = w.pass(hub, nil, []string{hub.ID})
	w.Has(err.Error(), "that machine's own")

	// w's connection is its own: it works with x and y down.
	x.srv.Stop()
	y.srv.Stop()

	w.eventually("w lists q's session with x and y down", func() bool {
		sessions, err := w.c.Sessions(quay.ID)

		return err == nil && len(sessions) == 1 && sessions[0].ID == "quay1"
	})

	q.E(q.c.RenameNamespace(quay.ID, "pier"))
	w.eventually("w follows q with x and y down", func() bool {
		ns, _ := w.namespace(quay.ID)

		return ns.Name == "pier"
	})
}

// A machine passes a namespace of its own, which that shares: with the key of
// the machine it is passed to let in, and no window for another to come in by.
// One that can't be reached is not passed, and the error says why.
func TestPassOwnNamespace(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)

	hub := x.shares("hub", w)
	gone := x.shares("gone", w)

	mine, err := w.c.CreateNamespace("mine")
	w.E(err)
	w.E(w.st.SaveSession(store.Session{ID: "mine1", Name: "mine1", Namespace: mine.ID}))

	_, err = w.pass(mine, nil, []string{hub.ID})
	w.E(err)

	shared, _ := w.namespace(mine.ID)
	w.True(shared.Shared)
	w.Eq(shared.State, "")

	x.True(x.connected(mine))
	x.eventually("x lists w's session", func() bool {
		sessions, err := x.c.Sessions(mine.ID)

		return err == nil && len(sessions) == 1
	})

	// No window was opened for another machine to come in by: showing the
	// address is what opens one.
	_, err = w.c.ShareNamespace(mine.ID)
	w.E(err)
	w.Eq(w.stateOf(mine.ID), proto.StateLettingIn)

	// What isn't shared any more can't be passed on.
	x.E(x.c.UnshareNamespace(gone.ID))
	w.eventually("w sees the namespace is gone", func() bool {
		return strings.HasPrefix(w.stateOf(gone.ID), proto.StateOffline)
	})

	other := x.second(t)
	far := other.shares("far", w)

	_, err = w.pass(gone, nil, []string{far.ID})
	w.Has(err.Error(), proto.StateOffline)
	other.False(other.connected(gone))
}

// What a machine let into a namespace may ask of the sharing machine for a
// pass: which machine it is and what it has connected; to let a key into that
// namespace, and into those; and to connect what it was offered — nothing
// else, and no pass of that machine's own arranging.
func TestPassScope(t *testing.T) {
	x := setupShare(t)
	y := x.second(t)

	yard := y.shares("yard", x)

	hub, err := x.c.CreateNamespace("hub")
	x.E(err)

	private, err := x.c.CreateNamespace("private")
	x.E(err)

	addr, err := x.c.ShareNamespace(hub.ID)
	x.E(err)

	_, err = x.c.ShareNamespace(private.ID)
	x.E(err)

	r, err := x.remote(addr)
	x.E(err)
	x.Cleanup(func() { _ = r.Close() })

	m, err := r.Machine(nil)
	x.E(err)
	x.Eq(ids(m), []string{yard.ID})
	x.Eq(m.Connected[0].Remote.Addr, "")

	letIn := func(c *client.Client, id, key string) (string, error) {
		var addr string

		return addr, c.Call(proto.OpNamespacesLetIn, proto.Args{ID: id, Key: key}, &addr)
	}

	key := transport.NewIdentity()

	// Into the namespace it came in through: the key is let in from then on, by
	// the address that lasts, not the one shown.
	x.notLetIn(x.visitAs(addr, key))

	lasting, err := letIn(r, hub.ID, key.Public())
	x.E(err)
	x.Eq(lasting, x.lasting(hub.ID))
	x.E(x.visitAs(lasting, key))

	// It is noted which machine had it let in, for the one to go with the other.
	in, err := x.c.LetInMachines(hub.ID)
	x.E(err)
	x.Len(in, 2)
	x.Eq(in[0].By, "")
	x.True(in[0].Connected)
	x.Eq(in[1].ID, machineID(key.Public()))
	x.Eq(in[1].By, in[0].ID)

	// Into a namespace x connected: y lets the key in, and tells its address.
	far, err := letIn(r, yard.ID, key.Public())
	x.E(err)
	x.E(x.visitAs(far, key))
	x.notLetIn(x.visitAs(far, transport.NewIdentity()))

	// Not into another namespace of x's, shared or not.
	_, err = letIn(r, private.ID, key.Public())
	x.Has(err.Error(), "not allowed")

	_, err = letIn(r, hub.ID, "nonsense")
	x.Has(err.Error(), "not a machine's key")

	// It is told what x has, and given a key for what it hasn't.
	var offers []proto.Offer

	x.E(r.Call(proto.OpNamespacesOffer, proto.Args{IDs: []string{hub.ID, yard.ID, "elsewhere"}}, &offers))
	x.Len(offers, 3)
	x.True(offers[0].Own)
	x.True(offers[1].Already)
	x.Eq(offers[0].Key+offers[1].Key, "")
	x.False(offers[2].Own || offers[2].Already)
	x.True(transport.ValidPublic(offers[2].Key))

	adopt := func(id, addr string) error {
		return r.Call(proto.OpNamespacesAdopt, proto.Args{ID: id, Name: id, Host: id, Addr: addr}, nil)
	}

	x.Has(adopt("never", far).Error(), "wasn't offered")
	x.Has(adopt("elsewhere", lasting).Error(), "local namespace")
	x.Has(adopt("elsewhere", "nonsense").Error(), "address")

	// No pass of x's own arranging, and nothing else passed on.
	_, err = r.PassNamespace(proto.Pass{ID: yard.ID})
	x.Has(err.Error(), "not allowed")

	_, err = r.Raw(proto.OpSessionsList, proto.Args{Via: []string{yard.ID}})
	x.Has(err.Error(), "not allowed")

	// What its own menu shows is nothing x keeps connected for it.
	x.Has(r.Call(proto.OpWatch, proto.Args{NS: yard.ID}, nil).Error(), "not allowed")
}
