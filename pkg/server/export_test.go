//go:build unix

package server

import (
	"strings"
	"testing"

	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/store"
)

// A machine exports what it has connected to one it has connected: w, which
// connected x and namespaces of y, has x connect those of y's it picks, on
// connections of x's own that work once w is down. What x has connected
// already is said so, what w can't reach is named with why, and x's own
// namespaces are left out.
func TestExportNamespaces(t *testing.T) {
	x := setupShare(t)
	w, y := x.second(t), x.second(t)

	hub := x.shares("hub", w)
	x.shares("spare", w)

	yard := y.shares("yard", w)
	vault := y.shares("vault", w)

	// x has one of y's connected already.
	yarn := y.shares("yarn", w)
	addr, err := y.c.ShareNamespace(yarn.ID)
	y.E(err)

	_, err = x.c.Connect(addr)
	x.E(err)

	// And one is out of w's reach.
	y.E(y.c.UnshareNamespace(vault.ID))
	w.eventually("w sees the namespace is gone", func() bool {
		ns, _ := w.namespace(vault.ID)

		return strings.HasPrefix(ns.State, proto.StateOffline)
	})

	// What there is to export: y's three, with how each is doing here, and
	// none of x's own.
	list, err := w.c.Exportable(hub.ID)
	w.E(err)
	w.Len(list, 3)

	for _, im := range list {
		w.Eq(im.Already, im.Namespace.ID == yarn.ID)
		w.Eq(im.Namespace.Remote.Host, store.HostName())
		w.Eq(im.Namespace.Remote.Addr, "")
		w.Eq(strings.HasPrefix(im.Namespace.State, proto.StateOffline), im.Namespace.ID == vault.ID)
	}

	connected := func(ns proto.Namespace) bool {
		far, ok := x.namespace(ns.ID)

		return ok && far.IsRemote()
	}

	x.False(connected(yard))

	list, err = w.c.ExportNamespaces(hub.ID, []string{yard.ID, vault.ID})
	w.E(err)
	w.Len(list, 2)

	for _, im := range list {
		w.False(im.Already)

		if im.Namespace.ID == yard.ID {
			w.Eq(im.Error, "")
		} else {
			w.Has(im.Error, proto.StateOffline)
		}
	}

	x.True(connected(yard))
	x.False(connected(vault))

	far, _ := x.namespace(yard.ID)
	x.Eq(far.Name, "yard")
	x.Eq(far.Remote.Host, store.HostName())

	// Exporting all of them finds those connected.
	list, err = w.c.ExportNamespaces(hub.ID, nil)
	w.E(err)
	w.Len(list, 3)

	for _, im := range list {
		w.Eq(im.Already, im.Namespace.ID != vault.ID)
	}

	// x's connection is its own: it works with w down.
	w.srv.Stop()

	x.eventually("x lists y's session with w down", func() bool {
		sessions, err := x.c.Sessions(yard.ID)

		return err == nil && len(sessions) == 1 && sessions[0].ID == "yard1"
	})

	y.E(y.c.RenameNamespace(yard.ID, "garden"))
	x.eventually("x follows y with w down", func() bool {
		ns, _ := x.namespace(yard.ID)

		return ns.Name == "garden"
	})
}

// What a machine let into a namespace may ask of the sharing machine to have
// it connect another: it is told what that machine has, and given a key for
// what it hasn't, and may then say where to connect it — nothing that wasn't
// offered, and not from where that machine itself shares.
func TestOfferScope(t *testing.T) {
	x := setupShare(t)

	hub, err := x.c.CreateNamespace("hub")
	x.E(err)

	addr, err := x.c.ShareNamespace(hub.ID)
	x.E(err)

	r, err := x.remote(addr)
	x.E(err)
	x.Cleanup(func() { _ = r.Close() })

	offers, err := r.Offer([]string{hub.ID, "elsewhere"})
	x.E(err)
	x.Len(offers, 2)
	x.True(offers[0].Own)
	x.Eq(offers[0].Key, "")
	x.False(offers[1].Own || offers[1].Already)
	x.Neq(offers[1].Key, "")

	at := func(id, addr string) proto.Namespace {
		return proto.Namespace{ID: id, Name: id, Remote: &proto.Remote{Addr: addr, Host: id}}
	}

	x.Has(r.Adopt(at("never", addr)).Error(), "local namespace")
	x.Has(r.Adopt(at("elsewhere", "nonsense")).Error(), "address")

	_, err = r.Exportable(hub.ID)
	x.Has(err.Error(), "not allowed")

	_, err = r.ExportNamespaces(hub.ID, nil)
	x.Has(err.Error(), "not allowed")

	// Only another machine can be exported to.
	_, err = x.c.Exportable(hub.ID)
	x.Has(err.Error(), "machine of a connected one")
}
