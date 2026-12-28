//go:build unix

package server

import (
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// A ping connects a namespace that isn't, and says how its machine is reached
// and how long that takes. One that was found offline is tried again at once,
// and one whose address stopped working isn't.
func TestPing(t *testing.T) {
	x := setupShare(t)
	w := x.second(t)
	hub := x.shares("hub", w)

	l, err := w.c.Ping(hub.ID)
	w.E(err)
	w.Gt(l.RTT, time.Duration(0))
	w.True(l.Path == proto.PathDirect || l.Path == proto.PathRelayed)
	w.Neq(l.Via, "")

	// Let go, as with nothing using it, it comes back for the ping.
	w.restart()
	w.Eq(w.stateOf(hub.ID), proto.StateIdle)

	_, err = w.c.Ping(hub.ID)
	w.E(err)
	// The answer may be there before what the namespace holds is, which it is
	// connecting until.
	w.eventually("it is connected", func() bool { return w.stateOf(hub.ID) == "" })

	// x's server stops, and is back before w tries again by itself.
	x.srv.Stop()
	w.eventually("w knows it is offline", func() bool { return w.stateOf(hub.ID) != "" })

	x.srv = nil
	x.restart()

	l, err = w.c.Ping(hub.ID)
	w.E(err)
	w.Gt(l.RTT, time.Duration(0))

	x.E(x.c.UnshareNamespace(hub.ID))
	w.eventually("w is told", func() bool { return w.stateOf(hub.ID) != "" })

	began := time.Now()
	_, err = w.c.Ping(hub.ID)
	w.Has(err.Error(), proto.StateOffline)
	w.Lt(time.Since(began), connectWait/2)

	_, err = w.c.Ping("elsewhere")
	w.Has(err.Error(), "not a namespace of another machine")

	// Only for the machine's own clients.
	addr, err := x.c.ShareNamespace(hub.ID)
	x.E(err)
	c, err := x.remote(addr)
	x.E(err)
	x.Cleanup(func() { _ = c.Close() })

	_, err = c.Ping(hub.ID)
	x.Has(err.Error(), "not allowed")
}
