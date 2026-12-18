//go:build unix

package server

import (
	"strings"
	"testing"

	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/store"
	"github.com/ysmood/tm/pkg/transport"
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

// A machine imports what one it has connected has connected itself: w,
// which connected x, comes to have y's and z's namespaces connected too, on
// connections of its own that work once x is down. A namespace x can't
// reach is named with why, and one of w's own is left out.
func TestImportNamespaces(t *testing.T) {
	x := setupShare(t)
	w, y, z, v := x.second(t), x.second(t), x.second(t), x.second(t)

	yard := y.shares("yard", x)
	zoo := z.shares("zoo", x)
	vault := v.shares("vault", x)
	hub := x.shares("hub", w)
	w.shares("mine", x)

	// v's namespace is out of x's reach.
	v.E(v.c.UnshareNamespace(vault.ID))
	x.eventually("x sees v's namespace is gone", func() bool {
		ns, _ := x.namespace(vault.ID)

		return strings.HasPrefix(ns.State, proto.StateOffline)
	})

	list, err := w.c.ImportNamespaces(hub.ID)
	w.E(err)
	w.Len(list, 3)

	got := map[string]proto.Imported{}
	for _, th := range list {
		got[th.Namespace.Name] = th
	}

	for _, ns := range []proto.Namespace{yard, zoo} {
		th := got[ns.Name]
		w.Eq(th.Namespace.ID, ns.ID)
		w.Eq(th.Namespace.Remote.Host, store.HostName())
		w.Eq(th.Namespace.Remote.Addr, "") // an address is told only to the machine let in
		w.Eq(th.Error, "")
		w.False(th.Already)

		far, ok := w.namespace(ns.ID)
		w.True(ok)
		w.True(far.IsRemote())
	}

	w.Has(got["vault"].Error, proto.StateOffline)

	_, ok := w.namespace(vault.ID)
	w.False(ok)

	// Importing again finds them connected.
	list, err = w.c.ImportNamespaces(hub.ID)
	w.E(err)

	for _, th := range list {
		w.Eq(th.Already, th.Namespace.Name != "vault")
	}

	// w's connections are its own: they work with x down, and x's still do
	// after w came in.
	x.eventually("x still lists y's session", func() bool {
		sessions, err := x.c.Sessions(yard.ID)

		return err == nil && len(sessions) == 1
	})

	x.srv.Stop()

	w.eventually("w lists y's session with x down", func() bool {
		sessions, err := w.c.Sessions(yard.ID)

		return err == nil && len(sessions) == 1 && sessions[0].ID == "yard1"
	})

	z.E(z.st.SaveSession(store.Session{ID: "zoo2", Name: "zoo2", Namespace: zoo.ID}))
	z.E(z.c.RenameNamespace(zoo.ID, "park"))

	w.eventually("w follows z with x down", func() bool {
		ns, _ := w.namespace(zoo.ID)
		sessions, err := w.c.Sessions(zoo.ID)

		return err == nil && len(sessions) == 2 && ns.Name == "park"
	})

	// Only another machine can be imported from.
	_, err = w.c.ImportNamespaces(yard.ID + "-none")
	w.Has(err.Error(), "machine of a connected one")
}

// What a machine let into a namespace may ask about letting others in: it may
// have one let into that namespace, and into those the sharing machine
// connected, and nothing else.
func TestLetInScope(t *testing.T) {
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

	beyond, err := r.Beyond()
	x.E(err)
	x.Len(beyond, 1)
	x.Eq(beyond[0].ID, yard.ID)
	x.Eq(beyond[0].Remote.Addr, "")

	key := transport.NewIdentity()

	// Into the namespace it came in through: the key is let in from then on.
	x.notLetIn(x.visitAs(addr, key))

	again, err := r.LetIn(hub.ID, key.Public())
	x.E(err)
	x.Eq(again, addr)
	x.E(x.visitAs(addr, key))

	// Into a namespace x connected: y lets the key in, and tells its address.
	far, err := r.LetIn(yard.ID, key.Public())
	x.E(err)
	x.E(x.visitAs(far, key))
	x.notLetIn(x.visitAs(far, transport.NewIdentity()))

	// Not into another namespace of x's, shared or not.
	_, err = r.LetIn(private.ID, key.Public())
	x.Has(err.Error(), "not allowed")

	_, err = r.LetIn(hub.ID, "nonsense")
	x.Has(err.Error(), "not a machine's key")

	_, err = r.ImportNamespaces(hub.ID)
	x.Has(err.Error(), "not allowed")
}
