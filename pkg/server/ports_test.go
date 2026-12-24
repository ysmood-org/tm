//go:build unix

package server

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"slices"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// forward opens a forward stream on this server, as the session of a
// forwarded port does.
func (e *shareEnv) forward(req proto.ForwardReq) (*proto.Conn, error) {
	data, err := json.Marshal(req)
	e.E(err)

	nc, err := e.srv.Dialer()()
	e.E(err)

	c := proto.NewConn(nc)

	e.Cleanup(func() { _ = c.Close() })

	// The request after the Welcome, not behind the Hello: the server is
	// reached in memory here, where nothing holds a frame that isn't read yet.
	_, err = proto.Open(c, proto.Hello{Proto: proto.Version, Kind: proto.KindForward}, "server")
	e.E(err)
	e.E(c.Write(proto.MsgForward, data))

	_, err = proto.ReadReply(c)

	return c, err
}

// A forward stream opened on this machine's server is relayed to the server
// of the namespace it names, which connects where it is told: what is sent
// reaches that address, and what it answers comes back. One that can't be
// carried out says why.
func TestForwardStream(t *testing.T) {
	_, b, work := connected(t, "")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	b.E(err)
	b.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}

			go func() {
				_, _ = io.Copy(nc, nc)
				_ = nc.Close()
			}()
		}
	}()

	c, err := b.forward(proto.ForwardReq{NS: work, Op: proto.ForwardDial, Addr: ln.Addr().String()})
	b.E(err)

	b.E(c.Write(proto.MsgData, []byte("over there")))
	b.E(c.Write(proto.MsgDone, nil))

	var back []byte

	for {
		mt, p, err := c.Read()
		b.E(err)

		if mt == proto.MsgDone {
			break
		}

		if mt == proto.MsgData {
			back = append(back, p...)
		}
	}

	b.Eq(string(back), "over there")

	// Nothing listens where the listener was.
	gone := ln.Addr().String()
	b.E(ln.Close())

	_, err = b.forward(proto.ForwardReq{NS: work, Op: proto.ForwardDial, Addr: gone})
	b.Has(err.Error(), "can't reach "+gone)

	_, err = b.forward(proto.ForwardReq{NS: work, Op: "fly"})
	b.Has(err.Error(), "unknown forward request: fly")

	// A namespace of this machine has no other machine to forward to.
	_, err = b.forward(proto.ForwardReq{NS: b.work().ID, Op: proto.ForwardDial, Addr: gone})
	b.Has(err.Error(), "a namespace of another machine")

	// A machine whose tm has no such stream is said to need a newer one.
	b.Eq(relayError(b.srv.remote(work), proto.KindForward, &proto.RemoteError{Msg: "unknown stream kind: forward"}),
		b.srv.remote(work).ns.Remote.Host+" runs a tm too old for this (forward): upgrade it there")
}

// A session that forwards a port is this machine's, listed among the
// sessions of the other machine's namespace: what is asked about it is
// answered here, not passed on to that machine, which only knows of it.
func TestForwardSessionIsLocal(t *testing.T) {
	a, b, work := connected(t, "")

	f := &proto.Forward{Listen: "127.0.0.1:8080", Target: "localhost:3000"}

	b.E(b.st.SaveSession(store.Session{ID: "f1", Name: "web", Namespace: work, Forward: f}))
	b.E(os.MkdirAll(b.st.Paths().SessionDir("f1"), 0o700))
	b.E(os.WriteFile(b.st.Paths().LogFile("f1"), []byte("tcp: listening"), 0o600))

	ids := func(e *shareEnv) []string {
		list, err := e.c.Sessions(work)
		e.E(err)

		out := make([]string, 0, len(list))
		for _, s := range list {
			out = append(out, s.ID)
		}

		return out
	}

	b.eventually("both listed", func() bool { return slices.Equal(ids(b), []string{"w1", "f1"}) })
	// The other machine lists it too, as one this machine said it forwards.
	a.eventually("listed there too", func() bool { return slices.Equal(ids(a), []string{"w1", "f1"}) })

	// And this machine's own namespace, which says it is of the other's still.
	home, err := b.st.DefaultNamespace()
	b.E(err)

	own, err := b.c.Sessions(home.ID)
	b.E(err)
	b.Len(own, 1)
	b.Eq(own[0].ID, "f1")
	b.Eq(own[0].Namespace, work)
	b.Eq(own[0].Peer, "")

	// Everything lists it once; a machine let into that namespace isn't shown it.
	all, err := b.c.Sessions(proto.AllNamespaces)
	b.E(err)
	b.Len(all, 2)

	scoped, err := b.srv.listSessions(home.ID, home.ID)
	b.E(err)
	b.Len(scoped, 0)

	got, err := b.c.Session(work, "f1")
	b.E(err)
	b.Eq(got.Forward, f)

	b.E(b.c.RenameSession(work, "f1", "site"))

	local, err := b.st.GetSession("f1")
	b.E(err)
	b.Eq(local.Name, "site")

	b.Eq(b.history(work, "f1"), "tcp: listening")

	ns, ok := b.namespace(work)
	b.True(ok)
	b.Eq(ns.Sessions, 2)

	st, err := b.c.Status(work, proto.LinksAll)
	b.E(err)
	b.Len(st.Rows, 2)

	st, err = b.c.Status(home.ID, proto.LinksAll)
	b.E(err)
	b.Len(st.Rows, 1)
}
