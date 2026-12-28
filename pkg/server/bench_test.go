//go:build unix

package server

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// request is something a menu asks its server.
type request struct {
	name string
	ask  func() error
}

// How long the server takes over what every menu asks it, over and over, by how
// many sessions there are. Their processes are this one, which is looked up for
// each: whether it runs, and where it works.
func BenchmarkLocalRequest(b *testing.B) {
	for _, n := range []int{10, 200} {
		ts := setupServer(b)
		ns, err := ts.srv.core.st.DefaultNamespace()
		ts.E(err)

		for i := range n {
			id := fmt.Sprintf("s%d", i)
			ts.E(os.MkdirAll(ts.srv.core.st.Paths().SessionDir(id), 0o700))
			ts.E(ts.srv.core.st.SaveSession(store.Session{
				ID: id, Name: id, Namespace: ns.ID, PID: os.Getpid(), ShellPID: os.Getpid(), CreatedAt: time.Now(),
			}))
		}

		for _, r := range []request{
			{"Sessions", func() error {
				_, err := ts.c.Sessions(ns.ID)

				return err
			}},
			{"Namespaces", func() error {
				_, err := ts.c.Namespaces()

				return err
			}},
			{"Status", func() error {
				_, err := ts.c.Status(ns.ID, proto.LinksAll)

				return err
			}},
		} {
			b.Run(fmt.Sprintf("%s/%dsessions", r.name, n), func(b *testing.B) {
				for b.Loop() {
					ts.E(r.ask())
				}
			})
		}
	}
}

// farRTT is the round trip to the other machine of BenchmarkFarRequest: far
// more than all else a request takes, so that how long one takes says how many
// round trips it is.
const farRTT = 20 * time.Millisecond

// How many round trips to the other machine what a menu asks of it takes, which
// is what is waited for over a slow link. The round-trips metric is the same on
// any computer: one more is a request that waits for another it needn't.
func BenchmarkFarRequest(b *testing.B) {
	near, ns := farPair(b)

	for _, r := range []request{
		{"Sessions", func() error {
			_, err := near.c.Sessions(ns)

			return err
		}},
		{"SessionLabel", func() error {
			_, err := client.SessionLabel(near.c, ns, "s")

			return err
		}},
		{"InspectSession", func() error {
			_, err := client.InspectSession(near.c, ns, "s")

			return err
		}},
		{"InspectNamespace", func() error {
			_, err := client.Inspect(near.c, ns)

			return err
		}},
		{"Status", func() error {
			_, err := near.c.Status(ns, proto.LinksAll)

			return err
		}},
		{"ProposeName", func() error {
			_, err := near.c.ProposeName(ns, "/tmp")

			return err
		}},
		{"KnownDirs", func() error {
			_, err := near.c.KnownDirs(ns)

			return err
		}},
		{"ListDir", func() error {
			_, err := near.c.ListDir(ns, "/")

			return err
		}},
		{"RenameSession", func() error { return near.c.RenameSession(ns, "s", "s") }},
	} {
		b.Run(r.name, func(b *testing.B) {
			for b.Loop() {
				near.E(r.ask())
			}

			b.ReportMetric(float64(b.Elapsed())/float64(b.N)/float64(farRTT), "round-trips/op")
		})
	}
}

// farPair is a server that has namespace ns of another, with session s in it,
// connected over a link that takes farRTT there and back.
func farPair(b *testing.B) (near *testServer, ns string) {
	b.Helper()

	far := setupServer(b)
	near = setupServer(b)

	work, err := far.c.CreateNamespace("work")
	far.E(err)
	far.E(far.srv.core.st.SaveSession(store.Session{ID: "s", Name: "s", Namespace: work.ID, CreatedAt: time.Now()}))

	// Shared, but for the listener: what comes in is handed to it below.
	sh := &share{
		ns: work.ID, ready: make(chan struct{}), sec: &shareSecret{Clients: []string{"near"}},
		streams: map[*proto.Conn]sharePeer{}, peers: map[net.Conn]sharePeer{},
	}
	close(sh.ready)

	far.srv.mu.Lock()
	far.srv.shares[work.ID] = sh
	far.srv.mu.Unlock()

	b.Cleanup(func() {
		far.srv.mu.Lock()
		delete(far.srv.shares, work.ID)
		far.srv.mu.Unlock()
	})

	c, err := client.Connect(func() (net.Conn, error) {
		x, y := net.Pipe()
		in := lagged(y)

		if !far.srv.addPeer(sh, in, sharePeer{machine: "near"}) {
			return nil, errors.New("the machine isn't let in")
		}

		go far.srv.serveConn(in, work.ID)

		return lagged(x), nil
	})
	near.E(err)
	b.Cleanup(func() { _ = c.Close() })

	rec := store.Namespace{ID: work.ID, Name: work.Name, CreatedAt: time.Now(), Remote: &proto.Remote{Host: "farbox"}}
	near.E(near.srv.core.st.SaveNamespace(rec))

	// Connected already, so that nothing dials it.
	r := &remote{
		id: work.ID, ns: rec, c: c, running: true, closed: make(chan struct{}), kick: make(chan struct{}, 1),
	}

	near.srv.mu.Lock()
	near.srv.remotes[work.ID] = r
	near.srv.mu.Unlock()

	near.E(near.srv.refreshRemote(r, c))

	return near, work.ID
}

// lagConn is a connection that what is written on arrives by half of farRTT
// later, in order, however much is on its way.
type lagConn struct {
	net.Conn

	queue chan late
	once  sync.Once
	done  chan struct{}
}

// late is one write on its way, which arrives at the time at.
type late struct {
	data []byte
	at   time.Time
}

func lagged(nc net.Conn) net.Conn {
	c := &lagConn{Conn: nc, queue: make(chan late, 1024), done: make(chan struct{})}

	go func() {
		for {
			select {
			case w := <-c.queue:
				time.Sleep(time.Until(w.at))

				if _, err := nc.Write(w.data); err != nil {
					return
				}
			case <-c.done:
				return
			}
		}
	}()

	return c
}

func (c *lagConn) Write(p []byte) (int, error) {
	select {
	case c.queue <- late{data: append([]byte(nil), p...), at: time.Now().Add(farRTT / 2)}:
		return len(p), nil
	case <-c.done:
		return 0, io.ErrClosedPipe
	}
}

func (c *lagConn) Close() error {
	c.once.Do(func() { close(c.done) })

	return c.Conn.Close()
}
