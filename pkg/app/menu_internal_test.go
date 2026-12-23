package app

import (
	"errors"
	"testing"

	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/server"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// A failed attach goes back to the top-level menu, which says why.
func TestAfterRelayError(t *testing.T) {
	g := got.T(t)
	p := config.Paths{Home: t.TempDir(), Runtime: t.TempDir()}
	g.E(p.EnsureDirs())

	next, done := afterRelay(inProcess(g, store.New(p)), "", "x", false, attach.OutcomeInputEnded, errors.New("refused"))
	g.False(done)
	g.Eq(next, menuState{status: "refused"})
}

// Leaving tm counts the sessions that run here: a stopped one doesn't run, and
// one another machine runs doesn't run here.
func TestLiveSessions(t *testing.T) {
	g := got.T(t)
	p := config.Paths{Home: t.TempDir(), Runtime: t.TempDir()}
	g.E(p.EnsureDirs())

	st := store.New(p)
	ns, err := st.EnsureDefaultNamespace()
	g.E(err)

	g.E(st.SaveSession(store.Session{ID: "runs", Name: "runs", Namespace: ns.ID}))
	g.E(st.SaveSession(store.Session{ID: "stopped", Name: "stopped", Namespace: ns.ID, Stopped: "why"}))

	local, remote := liveSessions(withPeer{inProcess(g, st)})
	g.Eq(local, 1)
	g.Eq(remote, 0)
}

// withPeer lists a session another machine runs besides those of API, as the
// server lists a port that machine forwards through this one.
type withPeer struct{ client.API }

func (a withPeer) Sessions(ns string) ([]proto.Session, error) {
	list, err := a.API.Sessions(ns)

	return append(list, proto.Session{ID: "peer", Name: "peer", Namespace: ns, Peer: "notebook"}), err
}

// TM_NAMESPACE takes a name or an id prefix; a new name makes the namespace, and
// an ambiguous value is an error naming the candidates.
func TestResolveNamespace(t *testing.T) {
	g := got.T(t)
	p := config.Paths{Home: t.TempDir()}
	g.E(p.EnsureDirs())
	st := store.New(p)
	api := inProcess(g, st)

	g.E(st.SaveNamespace(store.Namespace{ID: "3f2a-1", Name: "work"}))
	g.E(st.SaveNamespace(store.Namespace{ID: "3f2b-1", Name: "play"}))

	id, err := resolveNamespace(api, "")
	g.E(err)
	g.Eq(id, "")

	id, err = resolveNamespace(api, " work ")
	g.E(err)
	g.Eq(id, "3f2a-1")

	id, err = resolveNamespace(api, "3f2b")
	g.E(err)
	g.Eq(id, "3f2b-1")

	id, err = resolveNamespace(api, "*")
	g.E(err)
	g.Eq(id, store.AllNamespaces)

	_, err = resolveNamespace(api, "3f")
	g.Err(err)

	id, err = resolveNamespace(api, "fresh")
	g.E(err)

	ns, err := st.GetNamespace(id)
	g.E(err)
	g.Eq(ns.Name, "fresh")

	// The id of a namespace that is gone, which the shells of its sessions still
	// have, opens the default one, and makes none called that.
	g.E(st.DeleteNamespace(id))

	before, err := st.ListNamespaces()
	g.E(err)

	id, err = resolveNamespace(api, id)
	g.E(err)
	g.Eq(id, "")

	after, err := st.ListNamespaces()
	g.E(err)
	g.Eq(after, before)
}

// inProcess runs a server over st in this process and connects a client to it.
func inProcess(g got.G, st *store.Store) *client.Client {
	srv := server.New(server.NewCore(st, ""))
	g.Cleanup(srv.Stop)

	c, err := client.Connect(srv.Dialer())
	g.E(err)
	g.Cleanup(func() { _ = c.Close() })

	return c
}
