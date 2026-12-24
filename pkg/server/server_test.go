//go:build unix

package server

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/lock"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// testServer is a server run in this process over an isolated home, with a
// client connected to it.
type testServer struct {
	got.G

	srv  *Server
	addr string
	c    *client.Client
}

func setupServer(t testing.TB) *testServer { return setupServerWith(t, func(*Server) {}) }

// setupServerWith is setupServer for a server that prepare sets up before it
// serves.
func setupServerWith(t testing.TB, prepare func(*Server)) *testServer {
	g := got.T(t)
	g.PanicAfter(30 * time.Second)

	rt, err := os.MkdirTemp("/tmp", "tmsrv")
	g.E(err)
	g.Cleanup(func() { _ = os.RemoveAll(rt) })

	p := storePaths(t, rt)
	g.E(p.EnsureDirs())

	st := store.New(p)
	_, err = st.EnsureDefaultNamespace()
	g.E(err)

	srv := New(NewCore(st, ""))
	prepare(srv)

	addr := proto.ServerAddr(p)

	ln, err := proto.Listen(addr)
	g.E(err)

	go srv.Serve(ln)

	g.Cleanup(srv.Stop)

	ts := &testServer{G: g, srv: srv, addr: addr}
	ts.c = ts.connect()

	return ts
}

func (ts *testServer) dial() (net.Conn, error) { return proto.Dial(ts.addr) }

func (ts *testServer) connect() *client.Client {
	c, err := client.Connect(ts.dial)
	ts.E(err)
	ts.Cleanup(func() { _ = c.Close() })

	return c
}

// nextEvent waits for an event on ch.
func (ts *testServer) nextEvent(ch <-chan proto.Event) proto.Event {
	ts.Helper()

	select {
	case ev := <-ch:
		return ev
	case <-time.After(5 * time.Second):
		ts.Fail()

		return proto.Event{}
	}
}

// Requests go over the rpc stream, and a change one client makes is pushed to
// every other that subscribed, so their menus update live.
func TestServerRPCAndEvents(t *testing.T) {
	ts := setupServer(t)

	watcher := ts.connect()
	events := watcher.Events()

	list, err := ts.c.Namespaces()
	ts.E(err)
	ts.Len(list, 1)
	ts.True(list[0].Default)
	ts.Eq(ts.c.Host(), store.HostName())

	_, err = watcher.Namespaces() // a round trip, so the subscription is in place
	ts.E(err)

	work, err := ts.c.CreateNamespace("work")
	ts.E(err)
	ts.Eq(ts.nextEvent(events).Kind, proto.EventNamespaces)

	_, err = ts.c.CreateNamespace("work")

	var remote *proto.RemoteError
	ts.True(errors.As(err, &remote)) // the server's refusal comes back as an error
	ts.Has(err.Error(), "already in use")

	ts.E(ts.c.RenameNamespace(work.ID, "job"))
	ts.Eq(ts.nextEvent(events).Kind, proto.EventNamespaces)

	st, err := ts.c.Status(proto.AllNamespaces, proto.LinksAll)
	ts.E(err)
	ts.Eq(st.ServerPID, os.Getpid())
	ts.Eq(st.Namespaces, 2)
}

// A stream that can't be opened says why: an attach to a session that isn't
// there is refused, not left hanging.
func TestServerAttachMissingSession(t *testing.T) {
	ts := setupServer(t)

	_, err := ts.c.Attach("", "nope", proto.Attach{Cols: 80, Rows: 24})
	ts.Err(err)
	ts.Has(err.Error(), "unreachable")

	_, err = ts.c.History("", "nope")
	ts.Err(err)
}

// A client of another tm version is refused with both protocol numbers.
func TestServerRefusesOtherVersion(t *testing.T) {
	ts := setupServer(t)

	nc, err := ts.dial()
	ts.E(err)

	c := proto.NewConn(nc)
	defer func() { _ = c.Close() }()

	_, err = proto.Open(c, proto.Hello{Proto: proto.Version + 1, Kind: proto.KindRPC}, "server")

	var mismatch *proto.MismatchError
	ts.True(errors.As(err, &mismatch))
	ts.Eq(mismatch.Theirs, proto.Version)
}

// Stopping says Bye on every stream: a subscribed client hears the server
// stopped, and doesn't reconnect — its requests fail from then on.
func TestServerStopSaysBye(t *testing.T) {
	ts := setupServer(t)

	events := ts.c.Events()
	_, err := ts.c.Namespaces()
	ts.E(err)

	stopper := ts.connect()
	ts.E(stopper.StopServer())

	ev := ts.nextEvent(events)
	ts.Eq(ev.Kind, proto.EventBye)
	ts.Eq(ev.Reason, proto.ByeStopping)

	_, err = ts.c.Namespaces()

	var bye *proto.ByeError
	ts.True(errors.As(err, &bye))
}

// storePaths is a fresh home for a test, with sockets in rt.
func storePaths(t testing.TB, rt string) config.Paths {
	return config.Paths{Home: t.TempDir(), Runtime: rt}
}

// A restarted session's worker that died again before the server could connect
// to it leaves no connection whose end would say so: the session is stopped, and
// the open menus told, all the same.
func TestServerRestartedWorkerDiesUnwatched(t *testing.T) {
	ts := setupServer(t)

	const id = "victim"

	events := ts.c.Events()
	_, err := ts.c.Namespaces() // a round trip, so the subscription is in place
	ts.E(err)

	ts.E(ts.srv.core.st.SaveSession(store.Session{
		ID: id, Name: id, Namespace: testNamespace, PID: deadPID, RestartedAt: time.Now(),
	}))

	ts.srv.core.onRestart(id)

	ts.Eq(ts.nextEvent(events).Kind, proto.EventSessions)

	sess, err := ts.srv.core.st.GetSession(id)
	ts.E(err)
	ts.Has(sess.Stopped, "ended again")

	// Attaching tries to start it again, and says why it can't: this server has
	// no tm to run.
	_, err = ts.c.Attach("", id, proto.Attach{Cols: 80, Rows: 24})
	ts.Err(err)
	ts.Has(err.Error(), "can't start the stopped session")
}

// A worker that dies loses its control connection before its lock on some
// systems: the server waits for the lock to be free rather than take the
// session for one that still runs, which nothing would put right later.
func TestServerWorkerDiesBeforeItsLockIsFree(t *testing.T) {
	ts := setupServer(t)

	const id = "victim"

	p := ts.srv.core.st.Paths()
	ts.E(p.EnsureSessionDir(id))
	ts.E(ts.srv.core.st.SaveSession(store.Session{
		ID: id, Name: id, Namespace: testNamespace, PID: os.Getpid(), RestartedAt: time.Now(),
	}))

	// What stands for the worker: its lock, and the control connection it
	// answers.
	lk, err := lock.Hold(p.LockFile(id))
	ts.E(err)

	ln, err := proto.Listen(proto.SockAddr(p, id))
	ts.E(err)
	ts.Cleanup(func() { _ = ln.Close() })

	control := make(chan *proto.Conn, 1)

	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}

		c := proto.NewConn(nc)
		if _, err := proto.Accept(c, proto.WorkerVersion, ""); err != nil {
			return
		}

		control <- c
	}()

	ts.E(ts.srv.connectWorker(id))

	events := ts.c.Events()
	_, err = ts.c.Namespaces() // a round trip, so the subscription is in place
	ts.E(err)

	// It dies: the connection first, the lock a while after.
	ts.E((<-control).Close())
	time.Sleep(20 * unlockPoll)

	sess, err := ts.srv.core.st.GetSession(id)
	ts.E(err)
	ts.Eq(sess.Stopped, "")

	ts.E(lk.Close())

	// The session is seen to be dead: it can't be restarted here, having been
	// a moment ago, and is stopped.
	ts.Eq(ts.nextEvent(events).Kind, proto.EventSessions)

	sess, err = ts.srv.core.st.GetSession(id)
	ts.E(err)
	ts.Has(sess.Stopped, "ended again")
}
