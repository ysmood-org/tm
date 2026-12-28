//go:build unix

package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood-org/tm/pkg/transport"
	"github.com/ysmood-org/tm/pkg/transport/transporttest"
	"github.com/ysmood/got"
)

// shareEnv is a server in this process that can share namespaces through a
// local relay, and a local client of it.
type shareEnv struct {
	got.G

	st   *store.Store
	srv  *Server
	topt transport.Options
	c    *client.Client
}

func setupShare(t *testing.T) *shareEnv {
	g := got.T(t)
	g.PanicAfter(2 * time.Minute)

	rt, err := os.MkdirTemp("/tmp", "tmshr")
	g.E(err)
	g.Cleanup(func() { _ = os.RemoveAll(rt) })

	st := store.New(storePaths(t, rt))
	g.E(st.Paths().EnsureDirs())

	_, err = st.EnsureDefaultNamespace()
	g.E(err)

	e := &shareEnv{G: g, st: st, topt: transport.Options{DERPMapURL: transporttest.Relay(t)}}
	e.restart()

	return e
}

// restart runs a fresh server over the same home, as after `tm server stop`
// and the next tm.
func (e *shareEnv) restart() {
	if e.srv != nil {
		e.srv.Stop()
	}

	e.srv = New(NewCore(e.st, ""))
	e.srv.topt = e.topt
	e.srv.startShares()
	e.Cleanup(e.srv.Stop)

	c, err := client.Connect(e.srv.Dialer())
	e.E(err)
	e.Cleanup(func() { _ = c.Close() })
	e.c = c
}

// remote connects to a shared namespace at addr, as another machine would.
func (e *shareEnv) remote(addr string) (*client.Client, error) {
	tun := transport.NewTunnel(addr, e.topt)
	e.Cleanup(func() { _ = tun.Close() })

	return client.Connect(func() (net.Conn, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		return tun.Dial(ctx)
	})
}

func (e *shareEnv) work() proto.Namespace {
	ns, err := e.c.CreateNamespace("work")
	e.E(err)

	return ns
}

// A shared namespace's caller sees and acts on that namespace only, and can't
// manage its sharing or act on the machine as a whole.
func TestSharedNamespaceScope(t *testing.T) {
	e := setupShare(t)
	work := e.work()

	e.E(e.st.SaveSession(store.Session{ID: "w1", Name: "w1", Namespace: work.ID}))
	e.E(e.st.SaveSession(store.Session{ID: "d1", Name: "d1", Namespace: "elsewhere"}))

	addr, err := e.c.ShareNamespace(work.ID)
	e.E(err)

	info, err := os.Stat(e.st.Paths().TailcatFile(work.ID))
	e.E(err)
	e.Eq(info.Mode().Perm(), os.FileMode(0o600))

	r, err := e.remote(addr)
	e.E(err)
	e.Cleanup(func() { _ = r.Close() })

	list, err := r.Namespaces()
	e.E(err)
	e.Len(list, 1)
	e.Eq(list[0].ID, work.ID)
	e.Eq(r.Host(), store.HostName())

	sessions, err := r.Sessions(proto.AllNamespaces)
	e.E(err)
	e.Len(sessions, 1)
	e.Eq(sessions[0].ID, "w1")

	_, err = r.Session("", "d1")
	e.Err(err)

	e.E(r.RenameNamespace(work.ID, "job"))

	_, err = r.CreateNamespace("mine")
	e.Has(err.Error(), "not allowed")
	e.Has(r.DropNamespace(work.ID).Error(), "not allowed")
	e.Has(r.UnshareNamespace(work.ID).Error(), "not allowed")
	e.Has(r.StopServer().Error(), "not allowed")

	_, err = r.Access() // what this machine allows is its own business
	e.Has(err.Error(), "not allowed")

	_, err = r.Attach("", "d1", proto.Attach{})
	e.Err(err)
}

// lasting is the address of shared namespace id that the machines let into it go
// by, which is shown to nobody.
func (e *shareEnv) lasting(id string) string {
	e.Helper()

	at := e.srv.reach(id, nil)
	e.NotNil(at)

	return at.Addr
}

// A shared namespace keeps the address the machines let in go by across server
// restarts: its keys are saved, and the new server brings its listener back up
// with them. One that was shown lets nobody in any more.
func TestSharedAddressSurvivesRestart(t *testing.T) {
	e := setupShare(t)
	work := e.work()
	one := transport.NewIdentity()

	shown, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.E(e.visitAs(shown, one))

	addr := e.lasting(work.ID)
	e.Neq(addr, shown)

	unused, err := e.c.ShareNamespace(work.ID)
	e.E(err)

	e.restart()
	e.eventually("the listener is up", func() bool { return e.stateOf(work.ID) == "" })

	e.Eq(e.lasting(work.ID), addr)
	e.E(e.visitAs(addr, one))

	e.False(e.srv.shareAddr(unused)) // nothing listens there
}

// waitBye waits for the Bye among events, skipping the change events that may
// come first — the namespace's own, as it stops being shared.
func waitBye(g got.G, events <-chan proto.Event) proto.Event {
	g.Helper()

	timeout := time.After(10 * time.Second)

	for {
		select {
		case ev := <-events:
			if ev.Kind == proto.EventBye {
				return ev
			}
		case <-timeout:
			g.Fatal("no Bye")
		}
	}
}

// reshare stops sharing namespace id and shares it anew, as whoever wants
// everybody out does, and returns the address to show.
func (e *shareEnv) reshare(id string) string {
	e.Helper()
	e.E(e.c.UnshareNamespace(id))

	addr, err := e.c.ShareNamespace(id)
	e.E(err)

	return addr
}

// Unsharing cuts everyone off and forgets the keys, so sharing again makes a
// new address.
func TestUnshare(t *testing.T) {
	e := setupShare(t)
	work := e.work()

	addr, err := e.c.ShareNamespace(work.ID)
	e.E(err)

	r, err := e.remote(addr)
	e.E(err)
	e.Cleanup(func() { _ = r.Close() })

	events := r.Events()
	_, err = r.Namespaces()
	e.E(err)

	e.E(e.c.UnshareNamespace(work.ID))

	e.Eq(waitBye(e.G, events).Reason, proto.ByeUnshared)

	_, err = r.Namespaces()

	var bye *proto.ByeError
	e.True(errors.As(err, &bye))

	ns, err := e.st.GetNamespace(work.ID)
	e.E(err)
	e.False(ns.Shared)

	_, err = os.Stat(e.st.Paths().TailcatFile(work.ID))
	e.True(os.IsNotExist(err))

	fresh, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.Neq(fresh, addr)
}

// stateOf is the state e's server reports for namespace id.
func (e *shareEnv) stateOf(id string) string {
	list, err := e.c.Namespaces()
	e.E(err)

	for _, ns := range list {
		if ns.ID == id {
			return ns.State
		}
	}

	return "missing"
}

// visitAs connects to the namespace shared at addr as the machine with key id,
// then hangs up — tunnel and all, so the key can be used again — returning
// what connecting did.
func (e *shareEnv) visitAs(addr string, id *transport.Identity) error {
	opt := e.topt
	opt.Identity = id

	tun := transport.NewTunnel(addr, opt)
	defer func() { _ = tun.Close() }()

	c, err := client.Connect(func() (net.Conn, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		return tun.Dial(ctx)
	})
	if err != nil {
		return err
	}

	return c.Close()
}

// notLetIn checks that err is the refusal of a machine not let in.
func (e *shareEnv) notLetIn(err error) {
	e.Helper()

	var bye *proto.ByeError
	if !errors.As(err, &bye) || bye.Reason != proto.ByeNotLetIn {
		e.Logf("want a refusal, got: %v", err)
		e.FailNow()
	}
}

// Each address shown is another, and lets in the first machine to connect with
// it, for good; any other is refused. Who was let in goes by an address of the
// namespace that lets in nobody else, whatever is shown, and survives a restart;
// sharing the namespace anew forgets them all.
func TestLetInOnce(t *testing.T) {
	e := setupShare(t)
	work := e.work()

	one, two, three := transport.NewIdentity(), transport.NewIdentity(), transport.NewIdentity()

	first, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.Eq(e.stateOf(work.ID), proto.StateLettingIn)

	lasting := e.lasting(work.ID)
	e.notLetIn(e.visitAs(lasting, one)) // nobody comes in by it, though one may now
	e.Eq(e.stateOf(work.ID), proto.StateLettingIn)

	e.E(e.visitAs(first, one))
	e.Eq(e.stateOf(work.ID), "") // it is used up

	e.notLetIn(e.visitAs(first, two))
	e.E(e.visitAs(first, one)) // known now, for as long as it has a listener
	e.E(e.visitAs(lasting, one))

	second, err := e.c.ShareNamespace(work.ID) // one more machine
	e.E(err)
	e.Neq(second, first)
	e.notLetIn(e.visitAs(first, two)) // the old one is as used up as it was
	e.Eq(e.stateOf(work.ID), proto.StateLettingIn)

	third, err := e.c.ShareNamespace(work.ID) // instead of the second
	e.E(err)
	e.notLetIn(e.visitAs(second, two))
	e.E(e.visitAs(third, two))

	e.restart()
	e.eventually("the listener is up", func() bool { return e.stateOf(work.ID) == "" })

	e.Eq(e.lasting(work.ID), lasting)
	e.E(e.visitAs(lasting, one))
	e.E(e.visitAs(lasting, two))
	e.notLetIn(e.visitAs(lasting, three))

	anew := e.reshare(work.ID)
	e.Neq(e.lasting(work.ID), lasting)

	e.E(e.visitAs(anew, three))
	e.notLetIn(e.visitAs(anew, one))
	e.notLetIn(e.visitAs(e.lasting(work.ID), one))
}

// listeners is how many listeners the share of namespace id has.
func (e *shareEnv) listeners(id string) int {
	e.srv.mu.Lock()
	defer e.srv.mu.Unlock()

	return len(e.srv.shares[id].listeners())
}

// An address nobody used lets no machine in once its time is over, and one
// that isn't good for anything any more is thrown away: nothing listens there.
func TestInviteThrownAway(t *testing.T) {
	e := setupShare(t)
	e.srv.window = 200 * time.Millisecond
	e.srv.inviteGrace = 2 * time.Second
	work := e.work()

	events := e.c.Events()

	unused, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.Eq(e.stateOf(work.ID), proto.StateLettingIn)
	e.Eq(e.listeners(work.ID), 2)

	for e.stateOf(work.ID) == proto.StateLettingIn {
		<-events // the server says when its time is over
	}

	_, err = e.remote(unused)
	e.notLetIn(err)

	e.eventually("it has no listener", func() bool { return e.listeners(work.ID) == 1 })

	e.srv.window = letInWindow

	used, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.E(e.visitAs(used, transport.NewIdentity()))
	e.eventually("nor has the one that was used", func() bool { return e.listeners(work.ID) == 1 })

	e.False(e.srv.shareAddr(unused) || e.srv.shareAddr(used))

	_, err = e.remote(used)
	e.Err(err)
	e.False(notLetIn(err)) // there is nobody to refuse it
}

// unreachableRelay points e's servers and machines at a relay list that can't
// be fetched, as before the network is up, until reach is called: from then on
// it serves the real one. Its URL is new, so no copy of the list cached from
// before stands in for it.
func (e *shareEnv) unreachableRelay() (reach func()) {
	var reachable atomic.Bool

	upstream := e.topt.DERPMapURL
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !reachable.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)

			return
		}

		res, err := http.Get(upstream) //nolint:noctx // a local test server
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)

			return
		}

		defer func() { _ = res.Body.Close() }()

		_, _ = io.Copy(w, res.Body)
	}))
	e.Cleanup(list.Close)

	e.topt.DERPMapURL = list.URL

	return func() { reachable.Store(true) }
}

// A namespace left shared whose listener can't come up when the server starts
// — the relay out of reach, as at boot before the network is — says so, and
// comes up by itself, at its address, once the relay can be reached.
func TestShareRetries(t *testing.T) {
	e := setupShare(t)
	work := e.work()
	one := transport.NewIdentity()

	shown, err := e.c.ShareNamespace(work.ID)
	e.E(err)
	e.E(e.visitAs(shown, one))

	addr := e.lasting(work.ID)
	reach := e.unreachableRelay()
	e.restart()

	events := e.c.Events()

	for !strings.HasPrefix(e.stateOf(work.ID), "error: ") {
		<-events
	}

	reach()

	for e.stateOf(work.ID) != "" {
		<-events
	}

	e.E(e.visitAs(addr, one))
}
