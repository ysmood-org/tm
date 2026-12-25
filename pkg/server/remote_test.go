//go:build unix

package server

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// eventually polls check until it holds, failing the test after a while.
func (e *shareEnv) eventually(desc string, check func() bool) {
	e.Helper()

	deadline := time.Now().Add(30 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			e.Logf("never: %s", desc)
			e.FailNow()
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// second is another machine for the test: its own home and server, using the
// same relay as e.
func (e *shareEnv) second(t *testing.T) *shareEnv {
	rt := t.TempDir()
	st := store.New(storePaths(t, rt))
	e.E(st.Paths().EnsureDirs())

	_, err := st.EnsureDefaultNamespace()
	e.E(err)

	b := &shareEnv{G: e.G, st: st, topt: e.topt}
	b.restart()

	return b
}

func (e *shareEnv) namespace(id string) (proto.Namespace, bool) {
	list, err := e.c.Namespaces()
	e.E(err)

	for _, ns := range list {
		if ns.ID == id {
			return ns, true
		}
	}

	return proto.Namespace{}, false
}

// A namespace shared on one machine and connected on another works there like
// one of its own: listed with its host, its sessions kept current from the
// sharing server's events, its renames followed — until the address is
// rotated, which leaves it offline.
func TestRemoteNamespace(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)

	work := a.work()

	addr, err := a.c.ShareNamespace(work.ID)
	a.E(err)

	// Connecting to your own namespace is refused.
	_, err = a.c.Connect(addr)
	a.Has(err.Error(), "local namespace")

	far, err := b.c.Connect(" " + addr[:30] + "\n" + addr[30:]) // as pasted from a wrapped terminal
	b.E(err)
	b.Eq(far.ID, work.ID)
	b.Eq(far.Name, "work")
	b.Eq(far.Remote.Host, store.HostName())

	ns, ok := b.namespace(work.ID)
	b.True(ok)
	b.True(ns.IsRemote())

	// b took the turn the address gave: another machine is refused, until the
	// address is shown again.
	c := a.second(t)

	_, err = c.c.Connect(addr)
	c.Has(err.Error(), "didn't let this one in")

	_, err = a.c.ShareNamespace(work.ID)
	a.E(err)

	_, err = c.c.Connect(addr)
	c.E(err)

	_, err = b.c.ShareNamespace(work.ID)
	b.Has(err.Error(), "only a namespace of this machine")

	// Each side says how the other is reached. c has the namespace too.
	b.eventually("b's status tells of the connection", func() bool {
		st, err := b.c.Status(work.ID, proto.LinksAll)
		b.E(err)
		b.Len(st.Remotes, 1)

		r := st.Remotes[0]

		return r.Path != "" && r.Via != "" && r.RTT > 0 && r.Relay != "" &&
			!r.Since.IsZero() && r.Sent > 0 && r.Received > 0
	})

	a.eventually("a's status tells of both machines", func() bool {
		st, err := a.c.Status(work.ID, proto.LinksAll)
		a.E(err)
		a.Len(st.Shared, 1)

		n := st.Shared[0]

		return n.LetIn == 2 && n.Relay != "" && len(n.Peers) == 2 &&
			n.Peers[0].Path != "" && n.Peers[0].Sent > 0 && !n.Peers[1].Since.Before(n.Peers[0].Since)
	})

	// A machine that came in through the namespace is told of none of them.
	in, err := b.srv.remote(work.ID).await()
	b.E(err)

	st, err := in.Status(work.ID, proto.LinksAll)
	b.E(err)
	b.Len(st.Shared, 0)
	b.Len(st.Remotes, 0)

	// A change there reaches here: a session appears, the namespace is renamed.
	events := b.c.Events()
	_, _ = b.c.Namespaces()

	home, err := os.UserHomeDir()
	a.E(err)
	a.E(a.st.SaveSession(store.Session{
		ID: "w1", Name: "w1", Namespace: work.ID, Cwd: filepath.Join(home, "code"),
	}))
	a.E(a.c.RenameNamespace(work.ID, "job"))

	select {
	case <-events:
	case <-time.After(30 * time.Second):
		b.Fail()
	}

	b.eventually("the remote session is listed", func() bool {
		list, err := b.c.Sessions(work.ID)

		return err == nil && len(list) == 1 && list[0].ID == "w1"
	})

	// The namespace says how many it has, while connected.
	ns, _ = b.namespace(work.ID)
	b.Eq(ns.Sessions, 1)

	b.eventually("the rename is followed", func() bool {
		ns, _ := b.namespace(work.ID)

		return ns.Name == "job"
	})

	// The "*" view has it too, beside this machine's sessions.
	def, err := b.st.EnsureDefaultNamespace()
	b.E(err)
	b.E(b.st.SaveSession(store.Session{ID: "b1", Name: "b1", Namespace: def.ID}))

	all, err := b.c.Sessions(proto.AllNamespaces)
	b.E(err)

	ids := make([]string, 0, len(all))
	for _, sess := range all {
		ids = append(ids, sess.ID)
	}

	b.Eq(ids, []string{"b1", "w1"})

	got, err := b.c.Session(work.ID, "w1")
	b.E(err)
	b.Eq(got.Name, "w1")
	b.Eq(got.Home, home) // its machine says which home its directory is in

	_, err = a.c.RotateNamespace(work.ID)
	a.E(err)

	b.eventually("the rotated namespace goes offline", func() bool {
		ns, _ := b.namespace(work.ID)

		return strings.Contains(ns.State, proto.ByeRotated)
	})

	b.E(b.c.DropNamespace(work.ID))

	_, ok = b.namespace(work.ID)
	b.False(ok)
}

// A session that ends while the remote namespace's list is being fetched stays
// off it: the list, made before it ended, is fetched again.
func TestRemoteListKeepsEndedSession(t *testing.T) {
	g := got.T(t)

	r := &remote{sessions: []proto.Session{{ID: "a"}, {ID: "b"}}}

	fetches := 0

	g.E(r.fetchSessions(func() ([]proto.Session, error) {
		fetches++
		if fetches == 1 {
			r.drop("a")

			return []proto.Session{{ID: "a"}, {ID: "b"}}, nil
		}

		return []proto.Session{{ID: "b"}}, nil
	}))

	g.Eq(fetches, 2)
	g.Eq(r.sessions, []proto.Session{{ID: "b"}})
}

// A dropped remote namespace stays dropped: what was following it then — a
// terminal letting go of one of its sessions, a refresh on its way, a lookup —
// neither starts it again, opens it a tunnel nothing would close, nor saves it
// back.
func TestDroppedRemoteStaysDropped(t *testing.T) {
	ts := setupServer(t)
	srv := ts.srv

	ns := store.Namespace{ID: "far", Name: "far", CreatedAt: time.Now(), Remote: &proto.Remote{Addr: "x"}}
	ts.E(srv.core.st.SaveNamespace(ns))

	r := &remote{id: ns.ID, ns: ns, closed: make(chan struct{})}

	srv.mu.Lock()
	srv.remotes[ns.ID] = r
	srv.mu.Unlock()

	ts.E(ts.c.DropNamespace(ns.ID))

	srv.use(r)

	r.mu.Lock()
	running := r.running
	r.mu.Unlock()
	ts.False(running)

	_, err := r.dialWith(srv.topt)
	ts.Is(err, errRemoteDropped)

	srv.syncRemote(r, "renamed", "elsewhere", nil)

	_, err = srv.core.st.GetNamespace(ns.ID)
	ts.Err(err)

	ts.True(srv.remote(ns.ID) == nil)
}

// connected returns a server sharing a namespace with one session in it, whose
// history is text, and a second server connected to the namespace.
func connected(t *testing.T, text string) (a, b *shareEnv, ns string) {
	a = setupShare(t)
	b = a.second(t)

	work := a.work()

	addr, err := a.c.ShareNamespace(work.ID)
	a.E(err)

	a.E(a.st.SaveSession(store.Session{ID: "w1", Name: "w1", Namespace: work.ID}))
	a.E(os.WriteFile(a.st.Paths().LogFile("w1"), []byte(text), 0o600))

	_, err = b.c.Connect(addr)
	b.E(err)

	return a, b, work.ID
}

// spare waits for remote namespace ns to have a stream dialed ahead that
// isn't old, and returns it.
func (e *shareEnv) spare(ns string, old net.Conn) net.Conn {
	e.Helper()

	var nc net.Conn

	e.eventually("a stream is dialed ahead", func() bool {
		_, _ = e.c.Sessions(ns) // using the namespace is what has one dialed

		e.srv.mu.Lock()
		r := e.srv.remotes[ns]
		e.srv.mu.Unlock()

		if r == nil {
			return false
		}

		r.mu.Lock()
		nc = r.spare
		r.mu.Unlock()

		return nc != nil && nc != old
	})

	return nc
}

func (e *shareEnv) history(ns, id string) string {
	e.Helper()

	hist, err := e.c.History(ns, id)
	e.E(err)

	defer func() { _ = hist.Close() }()

	all, err := io.ReadAll(hist)
	e.E(err)

	return string(all)
}

// A stream to a remote namespace a menu shows opens on a connection dialed
// ahead of it, and has the next one dialed; one that died while it waited
// costs only a retry.
func TestRemoteStreamUsesSpare(t *testing.T) {
	_, b, ns := connected(t, "what the session printed\n")

	// A stream is dialed ahead for a menu that shows the namespace.
	b.c.Watch(ns)

	first := b.spare(ns, nil)
	b.Eq(b.history(ns, "w1"), "what the session printed\n")

	second := b.spare(ns, first)

	// The second dies before it is used: the stream is opened all the same.
	b.E(second.Close())
	b.Eq(b.history(ns, "w1"), "what the session printed\n")

	b.spare(ns, second)

	// A refusal is the remote server's answer, not a dead connection.
	_, err := b.c.History(ns, "nope")
	b.Err(err)
}

// held is what e's server holds of remote namespace ns: whether its tunnel is
// up, whether a stream is dialed ahead, and the sessions it last heard of.
func (e *shareEnv) held(ns string) (tunnel, spare bool, sessions int) {
	e.srv.mu.Lock()
	r := e.srv.remotes[ns]
	e.srv.mu.Unlock()

	if r == nil {
		return false, false, 0
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.tun != nil, r.spare != nil, len(r.sessions)
}

// stays checks that remote namespace ns keeps state for longer than it takes
// one that nothing needs to be let go.
func (e *shareEnv) stays(ns, state string) {
	e.Helper()

	for until := time.Now().Add(3 * e.srv.idleAfter); time.Now().Before(until); time.Sleep(e.srv.checkEvery) {
		e.Eq(e.stateOf(ns), state)
	}
}

// A namespace of another machine costs what a menu needs of it only while one
// shows it: it stays connected, is asked what it holds, and has a stream
// dialed ahead. Once none does it is let go after a while, tunnel and all, and
// comes back when it is used — then without the asking and the stream, and
// only for a while. The "*" view shows every namespace, with no stream dialed
// ahead to each.
func TestRemoteIdle(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)
	b.srv.idleAfter, b.srv.checkEvery = 300*time.Millisecond, 50*time.Millisecond

	work := a.work()
	ns := work.ID

	addr, err := a.c.ShareNamespace(ns)
	a.E(err)

	b.c.Watch(ns)

	_, err = b.c.Connect(addr)
	b.E(err)

	connected := func() bool { return b.stateOf(ns) == "" }
	save := func(id string) { a.E(a.st.SaveSession(store.Session{ID: id, Name: id, Namespace: ns})) }

	// Shown: it stays, and what changed there with no event to say so is
	// found by asking.
	b.eventually("the namespace is connected", connected)
	b.spare(ns, nil)
	b.stays(ns, "")

	save("w1")
	b.eventually("the session is found by asking", func() bool {
		_, _, sessions := b.held(ns)

		return sessions == 1
	})

	// Not shown any more: it is let go, though the client is still there.
	b.c.Watch("")
	b.eventually("the namespace is let go", func() bool {
		tunnel, spare, _ := b.held(ns)

		return b.stateOf(ns) == proto.StateIdle && !tunnel && !spare
	})
	b.stays(ns, proto.StateIdle)

	// Used, it comes back, but isn't asked what it holds, has no stream
	// dialed ahead, and is let go again.
	_, err = b.c.Sessions(ns)
	b.E(err)
	b.eventually("the namespace is connected again", connected)

	save("w2")
	b.eventually("the namespace is let go again", func() bool { return b.stateOf(ns) == proto.StateIdle })

	_, spare, sessions := b.held(ns)
	b.False(spare)
	b.Eq(sessions, 1)

	// The "*" view shows it too: it stays, without a stream dialed ahead.
	b.c.Watch(proto.AllNamespaces)

	_, err = b.c.Sessions(proto.AllNamespaces)
	b.E(err)
	b.eventually("the namespace is connected for the * view", connected)
	b.stays(ns, "")

	_, spare, _ = b.held(ns)
	b.False(spare)

	// A client that is gone shows nothing.
	b.E(b.c.Close())
	b.eventually("the namespace is let go with the client", func() bool {
		tunnel, _, _ := b.held(ns)

		return !tunnel
	})
}

// What a picker asks of a namespace of another machine — its directories, what
// listens there — waits for a connection that is coming up, as one let go
// while nothing needed it comes back on the next use: /forward-port and /copy
// open on such a namespace, and asking at once is what brings it back.
func TestRemoteLooksWaitForConnection(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)
	b.srv.idleAfter, b.srv.checkEvery = 300*time.Millisecond, 50*time.Millisecond

	ns := a.work().ID

	addr, err := a.c.ShareNamespace(ns)
	a.E(err)

	_, err = b.c.Connect(addr)
	b.E(err)

	idle := func() bool { return b.stateOf(ns) == proto.StateIdle }

	b.eventually("the namespace is let go", idle)

	_, err = b.c.Ports(ns)
	b.E(err)

	b.eventually("the namespace is let go again", idle)

	_, err = b.c.KnownDirs(ns)
	b.E(err)

	b.eventually("the namespace is let go once more", idle)

	_, err = b.c.ListDir(ns, "~")
	b.E(err)
}

// A port forwarded through a namespace of another machine runs on this one,
// which tells that machine's server of it: there it is listed to its own
// clients among the namespace's sessions, as that machine sees it — the way
// flipped, and this machine named —, can be looked at and nothing more, and is
// gone once the port is. It keeps the namespace connected meanwhile, so the
// list there stays right; and the machine itself, which has its own, isn't
// listed it again.
func TestForwardsAnnounced(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)
	b.srv.idleAfter, b.srv.checkEvery = 300*time.Millisecond, 50*time.Millisecond

	ns := a.work().ID

	addr, err := a.c.ShareNamespace(ns)
	a.E(err)

	_, err = b.c.Connect(addr)
	b.E(err)

	fwd := store.Session{
		ID: "fwd1", Name: "web", Namespace: ns, PID: 7, ShellPID: 8,
		Forward: &proto.Forward{Listen: "127.0.0.1:8181", Target: "localhost:3030"},
	}
	b.E(b.st.SaveSession(fwd))

	listed := func() (proto.Session, bool) {
		list, err := a.c.Sessions(ns)
		a.E(err)

		for _, s := range list {
			if s.ID == fwd.ID {
				return s, true
			}
		}

		return proto.Session{}, false
	}

	a.eventually("the forward is listed there", func() bool {
		_, ok := listed()

		return ok
	})

	got, _ := listed()
	a.Eq(got.Peer, b.srv.selfName())
	a.Eq(*got.Forward, proto.Forward{Remote: true, Listen: "127.0.0.1:8181", Target: "localhost:3030"})

	one, err := a.c.Session(ns, fwd.ID)
	a.E(err)
	a.Eq(one.Peer, got.Peer)

	a.Nil(one.Traffic) // its proxy hasn't said

	// What it carried is told as it changes, as this machine sees it: what was
	// sent there was received here. That is no news to who lists the sessions.
	events := a.c.Events()

	b.E(b.st.SaveTraffic(fwd.ID, proto.Traffic{Sent: 3, Received: 5}))
	a.eventually("what it carried is told", func() bool {
		s, err := a.c.Session(ns, fwd.ID)
		a.E(err)

		return s.Traffic != nil && *s.Traffic == proto.Traffic{Sent: 5, Received: 3}
	})

	mineNow, err := b.c.Session(ns, fwd.ID)
	b.E(err)
	b.Eq(*mineNow.Traffic, proto.Traffic{Sent: 3, Received: 5})

	for more := true; more; {
		select {
		case <-events: // from before
		default:
			more = false
		}
	}

	b.E(b.st.SaveTraffic(fwd.ID, proto.Traffic{Sent: 4, Received: 5}))
	a.eventually("more is told", func() bool {
		s, err := a.c.Session(ns, fwd.ID)
		a.E(err)

		return s.Traffic.Received == 4
	})
	a.Eq(len(events), 0)

	a.Has(a.c.KillSession(ns, fwd.ID).Error(), "can only be looked at here")
	a.Has(a.c.RenameSession(ns, fwd.ID, "x").Error(), "can only be looked at here")

	// The forward keeps the namespace connected, and isn't listed back.
	b.stays(ns, "")

	mine, err := b.c.Sessions(ns)
	b.E(err)
	b.Len(mine, 1)
	b.Eq(mine[0].Peer, "")

	// Gone here, it is gone there.
	b.E(b.st.DeleteSession(fwd.ID))
	a.eventually("the forward is no longer listed there", func() bool {
		_, ok := listed()

		return !ok
	})
}

// Two machines that each connected a namespace of the other hear of nothing
// while nothing happens: what one hears from the other isn't news to it. They
// used to tell one another of it without end. A change still reaches the other,
// and that is it.
func TestConnectedBothWaysIsQuiet(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)
	ofA, ofB := a.work(), b.work()

	for _, p := range []struct {
		from, to *shareEnv
		ns       string
	}{{a, b, ofA.ID}, {b, a, ofB.ID}} {
		addr, err := p.from.c.ShareNamespace(p.ns)
		a.E(err)

		_, err = p.to.c.Connect(addr)
		a.E(err)
	}

	// heard is how many events a's clients are told of until none comes for a
	// while, as many as max.
	events := a.c.Events()
	heard := func(atMost int) (n int) {
		for n < atMost {
			select {
			case <-events:
				n++
			case <-time.After(500 * time.Millisecond):
				return n
			}
		}

		return n
	}

	const many = 50

	a.Lt(heard(many), many)

	a.E(b.c.RenameNamespace(ofB.ID, "renamed"))
	a.eventually("the rename reaches a", func() bool {
		ns, _ := a.namespace(ofB.ID)

		return ns.Name == "renamed"
	})
	a.Lt(heard(many), many)
}

// An event is told to another machine only when it may be about the namespace it
// came in through.
func TestEventAbout(t *testing.T) {
	g := got.T(t)

	g.True(about(proto.Event{Kind: proto.EventSessions}, "a"))
	g.True(about(proto.Event{Kind: proto.EventSessions, NS: "a"}, "a"))
	g.False(about(proto.Event{Kind: proto.EventSessions, NS: "b"}, "a"))
}

// A status measures the links it is asked for: every connected namespace's, that
// of the one asked about, or none. Its rows are there whichever it is.
func TestStatusLinks(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)

	names := []string{"first", "second"}
	ids := make([]string, 0, len(names))

	for _, name := range names {
		ns, err := a.c.CreateNamespace(name)
		a.E(err)

		addr, err := a.c.ShareNamespace(ns.ID)
		a.E(err)

		_, err = b.c.Connect(addr)
		b.E(err)

		ids = append(ids, ns.ID)
	}

	a.E(a.st.SaveSession(store.Session{ID: "s", Name: "s", Namespace: ids[0]}))

	measured := func(links proto.Links) []string {
		st, err := b.c.Status(ids[0], links)
		b.E(err)
		b.Len(st.Remotes, 2)
		b.Len(st.Rows, 1)

		var out []string

		for _, r := range st.Remotes {
			if r.RTT > 0 {
				out = append(out, r.Name)
			}
		}

		return out
	}

	b.eventually("both are measured", func() bool { return len(measured(proto.LinksAll)) == 2 })
	b.Eq(measured(proto.LinksOwn), names[:1])
	b.Len(measured(proto.LinksNone), 0)
}

// /status says how each machine was reached when that was last measured, and
// neither pings one nor connects one for it, not even that of the namespace it
// is asked about: one that was let go since keeps what is known of it, and one
// that can't be reached has none.
func TestStatusRecalls(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)
	hub := a.shares("hub", b)

	far := func() proto.StatusNamespace {
		st, err := b.c.Status(hub.ID, proto.LinksAll)
		b.E(err)
		b.Len(st.Remotes, 1)

		return st.Remotes[0]
	}

	b.eventually("it is measured once it is connected", func() bool { return far().RTT > 0 })

	r := b.srv.following(hub.ID)
	known := proto.Link{Path: proto.PathRelayed, Via: "Tokyo (tok)", RTT: 42 * time.Second}

	set := func(state string) {
		r.mu.Lock()
		defer r.mu.Unlock()

		r.link, r.relay, r.state = known, known.Via, state
	}

	set("")
	b.Eq(far().Link, known) // not measured anew
	b.Eq(far().Relay, known.Via)

	set(proto.StateIdle)
	b.Eq(far().Link, known)

	set(proto.StateOffline + ": its server stopped")
	b.Eq(far().Link, proto.Link{})
	b.Eq(far().Relay, "")

	// Started anew, with nothing using the namespace, it stays let go.
	b.restart()

	for range 3 {
		b.Eq(far().State, proto.StateIdle)
		time.Sleep(100 * time.Millisecond)
	}

	b.Nil(b.srv.following(hub.ID))

	// A ping connects it, and what that measured is what is said from then on.
	l, err := b.c.Ping(hub.ID)
	b.E(err)
	b.Gt(far().RTT, time.Duration(0))
	b.Eq(far().Path, l.Path)
}

// A server that is stopping takes connections still, only to say that it is: it
// is tried again after a while, and a longer one each time, not over and over,
// which would leave it no time to stop.
func TestStoppingServerIsLeftToStop(t *testing.T) {
	a := setupShare(t)
	b := a.second(t)

	work := a.work()

	addr, err := a.c.ShareNamespace(work.ID)
	a.E(err)

	_, err = b.c.Connect(addr)
	b.E(err)

	r := b.srv.remote(work.ID)
	_, err = r.await()
	b.E(err)

	// a is stopping, and doesn't get any further.
	a.srv.mu.Lock()
	a.srv.stopping = true

	streams := make([]*proto.Conn, 0, len(a.srv.streams))
	for c := range a.srv.streams {
		streams = append(streams, c)
	}
	a.srv.mu.Unlock()

	defer func() {
		a.srv.mu.Lock()
		a.srv.stopping = false // for the cleanup to stop it
		a.srv.mu.Unlock()
	}()

	for _, c := range streams {
		_ = c.WriteString(proto.MsgBye, proto.ByeStopping)
		_ = c.Close()
	}

	b.eventually("b hears of it", func() bool {
		ns, _ := b.namespace(work.ID)

		return strings.HasPrefix(ns.State, proto.StateOffline)
	})

	sent := func() int64 {
		r.mu.Lock()
		tun := r.tun
		r.mu.Unlock()

		if tun == nil {
			return 0
		}

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		l, _ := tun.Link(ctx)

		return l.Sent
	}

	// Each try sends a few hundred bytes.
	before := sent()

	time.Sleep(2 * time.Second)
	b.Lt(sent()-before, int64(10<<10))
}
