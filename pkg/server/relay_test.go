//go:build unix

package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood-org/tm/pkg/transport"
	"github.com/ysmood-org/tm/pkg/transport/transporttest"
	"tailscale.com/tailcfg"
)

// ways is the address e's connection to namespace ns goes to, while it is up,
// and the two it knows of.
func (e *shareEnv) ways(ns string) (over string, at proto.Remote) {
	e.srv.mu.Lock()
	r := e.srv.remotes[ns]
	e.srv.mu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.c != nil {
		over = r.over
	}

	return over, *r.ns.Remote
}

// relayed waits until e is connected to namespace ns by the relays its machine
// has set, and returns the address there.
func (e *shareEnv) relayed(ns string) string {
	e.Helper()

	var addr string

	e.eventually("connected by the relays set", func() bool {
		over, at := e.ways(ns)
		addr = at.RelayAddr

		return addr != "" && over == addr
	})

	return addr
}

// unrelayed waits until e is connected to namespace ns by the default relays.
func (e *shareEnv) unrelayed(ns string) {
	e.Helper()

	e.eventually("connected by the default relays", func() bool {
		over, at := e.ways(ns)

		return over != "" && over == at.Addr
	})
}

// works checks that e reaches namespace ns, which holds one session.
func (e *shareEnv) works(ns string) {
	e.Helper()

	e.eventually("the namespace is connected", func() bool {
		sessions, err := e.c.Sessions(ns)

		return err == nil && len(sessions) == 1 && e.stateOf(ns) == ""
	})

	m, err := e.c.Machine([]string{ns})
	e.E(err)
	e.Neq(m.ID, "")
}

// secondHand is a relay that runs until stop is called.
func secondHand(t *testing.T) (url string, stop func()) {
	t.Helper()

	up, down, done := make(chan string), make(chan struct{}), make(chan struct{})

	go func() {
		defer close(done)

		t.Run("relay", func(t *testing.T) {
			up <- transporttest.Relay(t)

			<-down
		})
	}()

	return <-up, func() { close(down); <-done }
}

// namedRelay is a relay of its own whose list calls it name and code: the lists
// of transporttest all call theirs the same.
func (e *shareEnv) namedRelay(t *testing.T, name, code string) (url string) {
	t.Helper()

	res, err := http.Get(transporttest.Relay(t)) //nolint:noctx // a local test server
	e.E(err)

	defer func() { _ = res.Body.Close() }()

	var dm tailcfg.DERPMap

	e.E(json.NewDecoder(res.Body).Decode(&dm))

	for _, r := range dm.Regions {
		r.RegionName, r.RegionCode = name, code
	}

	s := e.Serve()
	s.Route("/", ".json", dm)

	return s.URL()
}

// Relays set on a machine by another that connected its namespace are used by
// it from then on, with nothing set there, while the address the namespace had
// works as ever; and unset, the default ones are, again.
func TestRelaySetFromAnotherMachine(t *testing.T) {
	x := setupShare(t)
	x.srv.relayGrace = 100 * time.Millisecond

	w := x.second(t)
	hub := x.shares("hub", w)

	w.works(hub.ID)

	_, before := w.ways(hub.ID)
	w.Eq(before.RelayAddr, "")

	own := x.namedRelay(t, "My Own", "own")

	done, err := w.c.Configure([]string{hub.ID}, settings.Relay, own)
	w.E(err)
	w.Eq(done, proto.Configured{To: own})

	first := w.relayed(hub.ID)
	w.works(hub.ID)

	_, at := w.ways(hub.ID)
	w.Eq(at.Addr, before.Addr)
	w.Neq(at.RelayAddr, at.Addr)

	st, err := x.c.Status(hub.ID, proto.LinksNone)
	x.E(err)
	x.Has(st.Shared[0].Relay, ", or else ")
	x.Len(st.Shared[0].Peers, 1)

	// w says the relay's name, which only x's list has, where it says how x is
	// reached; of a tm that doesn't tell it, its host.
	const name = "My Own (own)"

	far := func() proto.StatusNamespace {
		st, err := w.c.Status(hub.ID, proto.LinksOwn)
		w.E(err)

		return st.Remotes[0]
	}
	w.Eq(far().Relay, name)

	if l := far(); l.Path == proto.PathRelayed {
		w.Eq(l.Via, name)
	}

	w.srv.syncRemote(w.srv.remote(hub.ID), hub.Name, "", &proto.Reach{Addr: at.Addr, RelayAddr: at.RelayAddr})
	w.Eq(far().Relay, "127.0.0.1")

	// An address shown is still one that every tm can use, and it works.
	addr, err := x.c.ShareNamespace(hub.ID)
	x.E(err)
	x.Lt(len(addr), len(at.RelayAddr)) // it names its relay by a number
	x.E(x.visitAs(addr, transport.NewIdentity()))

	// Other relays: it moves to those, as the first are let go.
	_, err = w.c.Configure([]string{hub.ID}, settings.Relay, transporttest.Relay(t))
	w.E(err)
	w.eventually("connected by the other relays", func() bool {
		over, at := w.ways(hub.ID)

		return over != "" && over == at.RelayAddr && over != first
	})
	w.works(hub.ID)

	x.eventually("the listener on the first relays is closed", func() bool {
		x.srv.mu.Lock()
		defer x.srv.mu.Unlock()

		return len(x.srv.shares[hub.ID].old) == 0
	})

	_, err = w.c.Configure([]string{hub.ID}, settings.Relay, settings.Unset)
	w.E(err)
	w.unrelayed(hub.ID)
	w.works(hub.ID)

	_, at = w.ways(hub.ID)
	w.Eq(at, before)
}

// With the relays set down the namespace is reached by the default ones, in
// both directions of time: by a machine connected when they went, and by one
// that finds them down as it connects.
func TestRelayFallsBack(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)
	hub := x.shares("hub", w)

	own, stop := secondHand(t)

	_, err := x.c.Configure(nil, settings.Relay, own)
	x.E(err)
	w.relayed(hub.ID)
	w.works(hub.ID)

	stop()

	// w starts anew, knowing of the relays that are gone.
	w.restart()
	w.srv.remote(hub.ID)
	w.unrelayed(hub.ID)
	w.works(hub.ID)

	_, at := w.ways(hub.ID)
	w.Neq(at.RelayAddr, "")
}

// The address on the relays set is the same after the server was started anew,
// and gives way with the other when the namespace is shared anew: a machine let in
// before is in by neither.
func TestRelayAddressLasts(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)
	hub := x.shares("hub", w)

	_, err := x.c.Configure(nil, settings.Relay, transporttest.Relay(t))
	x.E(err)

	addr := w.relayed(hub.ID)

	x.restart()
	x.eventually("the relays set are used again", func() bool {
		at := x.srv.reach(hub.ID, nil)

		return at != nil && at.RelayAddr != ""
	})
	x.Eq(x.srv.reach(hub.ID, nil).RelayAddr, addr)

	key := w.srv.remoteKey(hub.ID)
	x.E(x.visitAs(addr, key))

	x.reshare(hub.ID)
	x.eventually("it has another address on them", func() bool {
		at := x.srv.reach(hub.ID, nil)

		return at != nil && at.RelayAddr != ""
	})
	x.Neq(x.srv.reach(hub.ID, nil).RelayAddr, addr)
	x.eventually("w is told", func() bool { return w.stateOf(hub.ID) != "" })
	x.Err(x.visitAs(addr, key))
}

// With the default relays out of reach, a namespace is shared by those set
// alone: the address shown is one there, and it is no error.
func TestRelayAlone(t *testing.T) {
	x := setupShare(t)
	work := x.work()

	_, err := x.c.Configure(nil, settings.Relay, transporttest.Relay(t))
	x.E(err)

	reach := x.unreachableRelay()
	x.restart()

	addr, err := x.c.ShareNamespace(work.ID) // at once: the listener is waited for
	x.E(err)
	x.Eq(x.stateOf(work.ID), proto.StateLettingIn)

	one := transport.NewIdentity()
	x.E(x.visitAs(addr, one))

	at := *x.srv.reach(work.ID, nil)
	x.Neq(at.RelayAddr, addr)
	x.Eq(at, proto.Reach{RelayAddr: at.RelayAddr, Relay: "test"})
	x.E(x.visitAs(at.RelayAddr, one))

	// Shared anew meanwhile, nobody let in before gets in by the old address, though
	// the share is waiting for the default relays still.
	x.srv.mu.Lock()
	old := x.srv.shares[work.ID]
	x.srv.mu.Unlock()

	again := x.reshare(work.ID)
	x.Neq(again, addr)
	x.Err(x.visitAs(at.RelayAddr, one))
	x.False(x.srv.addPeer(old, nil, sharePeer{}))
	x.E(x.visitAs(again, one))

	// Once they are in reach it is shared by both.
	reach()
	x.eventually("it has an address on the default relays", func() bool {
		return x.srv.reach(work.ID, nil).Addr != ""
	})
	x.E(x.visitAs(x.srv.reach(work.ID, nil).Addr, one))
}

// A request under way, and a terminal attached, are not cut off by a better
// way to their machine: it is taken once they are done.
func TestRelayWaitsItsTurn(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)
	hub := x.shares("hub", w)
	w.works(hub.ID)

	w.srv.mu.Lock()
	r := w.srv.remotes[hub.ID]
	w.srv.mu.Unlock()

	r.mu.Lock()
	r.attaches++
	r.mu.Unlock()

	_, err := x.c.Configure(nil, settings.Relay, transporttest.Relay(t))
	x.E(err)
	w.eventually("w knows of the relays", func() bool {
		_, at := w.ways(hub.ID)

		return at.RelayAddr != ""
	})

	w.srv.seekBetter(r)
	time.Sleep(300 * time.Millisecond)
	w.unrelayed(hub.ID)

	answered := w.srv.asking(r)

	r.mu.Lock()
	r.attaches--
	c := r.c
	r.mu.Unlock()

	w.srv.seekBetter(r)
	time.Sleep(time.Second)
	w.unrelayed(hub.ID)
	w.True(c.Alive())

	answered()
	w.relayed(hub.ID)
	w.works(hub.ID)
}

// A machine is told the address that lasts as it connects, by which it is
// connected from the first — also while the relays its namespace's machine has
// set are coming up, which other machines are told nothing of.
func TestConnectTakesLastingAddress(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)
	work := x.work()

	x.E(x.st.SaveSession(store.Session{ID: "w1", Name: "w1", Namespace: work.ID}))

	shown, err := x.c.ShareNamespace(work.ID)
	x.E(err)

	// A relay that is coming up, for as long as the test takes.
	x.srv.mu.Lock()
	x.srv.shares[work.ID].via = &relayShare{tried: make(chan struct{})}
	x.srv.mu.Unlock()

	x.Nil(x.srv.reach(work.ID, nil))

	ns, err := w.c.Connect(shown)
	w.E(err)

	x.srv.mu.Lock()
	lasting := x.srv.shares[work.ID].t.Addr()
	x.srv.shares[work.ID].via = nil
	x.srv.mu.Unlock()

	w.Neq(lasting, shown)
	w.Eq(ns.Remote.Addr, lasting)
	w.unrelayed(work.ID)
	w.works(work.ID)

	over, _ := w.ways(work.ID)
	w.Eq(over, lasting)
}

// A tm from before /connect took the lasting address keeps the one that was
// shown: it is told the other once it is connected, and has moved there by the
// time the first is thrown away.
func TestOlderTmMovesToLastingAddress(t *testing.T) {
	x := setupShare(t)
	x.srv.inviteGrace = 5 * time.Second

	w := x.second(t)
	work := x.work()
	x.E(x.st.SaveSession(store.Session{ID: "w1", Name: "w1", Namespace: work.ID}))

	shown, err := x.c.ShareNamespace(work.ID)
	x.E(err)

	// What such a tm does.
	key := transport.NewIdentity()
	x.E(x.visitAs(shown, key))

	_, err = w.srv.addRemote(work, proto.Remote{Addr: shown, Host: "x"}, key)
	w.E(err)

	w.eventually("it goes by the lasting address", func() bool {
		over, at := w.ways(work.ID)

		return at.Addr == x.lasting(work.ID) && over == at.Addr
	})

	x.eventually("the one shown is thrown away", func() bool { return x.listeners(work.ID) == 1 })
	w.works(work.ID)
}
