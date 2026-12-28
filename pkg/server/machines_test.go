//go:build unix

package server

import (
	"net"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
)

// called has e say it is called name to the machines whose namespaces it
// connects.
func (e *shareEnv) called(name string) *shareEnv {
	e.Helper()

	def, err := e.st.EnsureDefaultNamespace()
	e.E(err)
	e.E(e.c.RenameNamespace(def.ID, name))

	return e
}

// letIn is the machines let into namespace id of e, by what they are called.
func (e *shareEnv) letIn(id string) map[string]proto.LetInMachine {
	e.Helper()

	list, err := e.c.LetInMachines(id)
	e.E(err)

	out := map[string]proto.LetInMachine{}
	for _, m := range list {
		out[m.Name] = m
	}

	return out
}

// Each machine let in says what it is called, and one that is removed is cut
// off, told why, and refused from then on, also after a restart, while the others
// don't notice. It can be let in again as any other.
func TestRemoveMachines(t *testing.T) {
	x := setupShare(t)
	laptop, phone := x.second(t).called("laptop"), x.second(t).called("phone")

	hub := x.shares("hub", laptop)

	addr, err := x.c.ShareNamespace(hub.ID)
	x.E(err)
	_, err = phone.c.Connect(addr)
	x.E(err)

	laptop.works(hub.ID)
	phone.works(hub.ID)

	in := x.letIn(hub.ID)
	x.Len(in, 2)
	x.True(in["laptop"].Connected && in["phone"].Connected)
	x.False(in["laptop"].At.IsZero())
	x.True(in["phone"].At.After(in["laptop"].At))

	st, err := x.c.Status(hub.ID, proto.LinksNone)
	x.E(err)
	x.Eq(st.Shared[0].Peers[0].Name, "laptop")
	x.Eq(st.Shared[0].Peers[0].ID, in["laptop"].ID)

	// With one that isn't there, none is removed.
	x.Has(x.c.RemoveMachines(hub.ID, []string{in["laptop"].ID, "nothing"}).Error(), "no machine with id nothing")
	x.Len(x.letIn(hub.ID), 2)

	phone.srv.mu.Lock()
	kept := phone.srv.remotes[hub.ID]
	phone.srv.mu.Unlock()

	kept.mu.Lock()
	conn := kept.c
	kept.mu.Unlock()

	key := laptop.srv.remoteKey(hub.ID)

	x.E(x.c.RemoveMachines(hub.ID, []string{in["laptop"].ID}))
	laptop.eventually("the one removed is told", func() bool {
		return laptop.stateOf(hub.ID) == proto.StateOffline+": "+proto.ByeRemoved
	})
	x.notLetIn(x.visitAs(x.lasting(hub.ID), key))

	x.True(conn.Alive()) // the connection it had: it isn't one made anew
	phone.works(hub.ID)

	x.restart()
	x.eventually("the listener is up", func() bool { return x.stateOf(hub.ID) == "" })
	x.notLetIn(x.visitAs(x.lasting(hub.ID), key))
	phone.works(hub.ID)

	in = x.letIn(hub.ID)
	x.Len(in, 1)
	x.Neq(in["phone"].ID, "") // its name was kept

	addr, err = x.c.ShareNamespace(hub.ID)
	x.E(err)
	_, err = laptop.c.Connect(addr)
	x.E(err)
	laptop.works(hub.ID)
	x.Len(x.letIn(hub.ID), 2)
}

// A machine that was removed can't have another let in, or itself anew, on a
// stream it still has as it is cut off; and which machines there are, and who
// is removed, is for the sharing machine's own clients.
func TestRemovedMachineCanDoNothing(t *testing.T) {
	x := setupShare(t)
	work := x.work()

	addr, err := x.c.ShareNamespace(work.ID)
	x.E(err)

	r, err := x.remote(addr)
	x.E(err)
	x.Cleanup(func() { _ = r.Close() })

	_, err = r.LetInMachines(work.ID)
	x.Has(err.Error(), "not allowed")
	x.Has(r.RemoveMachines(work.ID, nil).Error(), "not allowed")

	x.srv.mu.Lock()
	sh := x.srv.shares[work.ID]
	peer := sh.sec.Clients[0]

	var stream *proto.Conn
	for c := range sh.streams {
		stream = c
	}
	x.srv.mu.Unlock()

	by, err := x.srv.machineOn(stream, work.ID)
	x.E(err)
	x.Eq(by, peer)

	events := r.Events()
	_, err = r.Namespaces()
	x.E(err)

	x.E(x.c.RemoveMachines(work.ID, []string{machineID(peer)}))

	_, err = x.srv.LetIn(work.ID, transport.NewIdentity().Public(), peer)
	x.Is(err, errRemoved)

	_, err = x.srv.machineOn(stream, work.ID)
	x.Is(err, errRemoved)

	x.False(x.srv.addPeer(sh, nil, sharePeer{machine: peer}))
	x.Eq(waitBye(x.G, events).Reason, proto.ByeRemoved)

	list, err := x.c.LetInMachines(work.ID)
	x.E(err)
	x.Len(list, 0)

	private, err := x.c.CreateNamespace("private")
	x.E(err)
	_, err = x.c.LetInMachines(private.ID)
	x.Eq(err.Error(), errNotShared.Error())
	x.Err(x.c.RemoveMachines(private.ID, nil))
}

// What was let in by a tm from before machines had names is there, without any,
// until it says it; and a name does nothing to the terminal it is shown on.
func TestMachineNamed(t *testing.T) {
	x := setupShare(t)
	work := x.work()

	addr, err := x.c.ShareNamespace(work.ID)
	x.E(err)

	one := transport.NewIdentity()
	x.E(x.visitAs(addr, one))

	x.srv.mu.Lock()
	sh := x.srv.shares[work.ID]
	sh.sec.Machines = nil // as such a tm saves it
	x.srv.mu.Unlock()
	x.E(x.srv.saveShare(sh))

	x.restart()
	x.eventually("the listener is up", func() bool { return x.stateOf(work.ID) == "" })

	list, err := x.c.LetInMachines(work.ID)
	x.E(err)
	x.Eq(list, []proto.LetInMachine{{ID: machineID(one.Public())}})

	x.srv.nameMachine(work.ID, one.Public(), "")
	x.srv.nameMachine(work.ID, transport.NewIdentity().Public(), "stranger")
	x.srv.nameMachine(work.ID, one.Public(), "\x1b[2Jdev\nbox"+strings.Repeat("x", 100))

	list, err = x.c.LetInMachines(work.ID)
	x.E(err)
	x.Len(list, 1)
	x.Eq(list[0].Name, "[2Jdevbox"+strings.Repeat("x", maxMachineName-len("[2Jdevbox")))

	data, err := x.st.Secret(work.ID)
	x.E(err)
	x.Has(string(data), "[2Jdevbox")
	x.False(strings.Contains(string(data), "stranger"))
}

// A machine that is told to go while it asks something still hears why, and
// doesn't connect again; told that the server restarts, it does.
func TestToldToGoWhileAsking(t *testing.T) {
	x := setupShare(t)

	for reason, want := range map[string]struct {
		stop  bool
		state string
	}{
		proto.ByeUnshared:   {true, proto.StateOffline + ": " + proto.ByeUnshared},
		proto.ByeRemoved:    {true, proto.StateOffline + ": " + proto.ByeRemoved},
		proto.ByeStopping:   {false, proto.StateOffline + ": its server stopped"},
		proto.ByeRestarting: {false, proto.StateOffline},
	} {
		c, err := client.Connect(func() (net.Conn, error) {
			near, far := net.Pipe()

			go func() {
				s := proto.NewConn(far)
				defer func() { _ = s.Close() }()

				if _, err := proto.Accept(s, proto.Version, "devbox"); err != nil {
					return
				}

				// Its server answers nothing: the first request has it say Bye.
				for {
					if mt, _, err := s.Read(); err != nil {
						return
					} else if mt == proto.MsgRequest {
						break
					}
				}

				go func() { _ = s.WriteString(proto.MsgBye, reason) }()

				for {
					if _, _, err := s.Read(); err != nil {
						return
					}
				}
			}()

			return near, nil
		})
		x.E(err)

		r := &remote{id: "away", ns: proto.Namespace{Remote: &proto.Remote{}}, closed: make(chan struct{})}

		x.Desc("%s", reason).Eq(x.srv.followRemote(r, c), want.stop)
		x.Desc("%s", reason).Eq(r.state, want.state)
		x.Eq(r.gone, want.stop)

		_ = c.Close()
	}
}
