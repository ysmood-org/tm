package client

import (
	"errors"
	"testing"

	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Change events coalesce — one pending is all a refetch needs — but a Bye is
// never lost behind one: it replaces it, so whoever reads learns the stream
// ended, and why.
func TestByeIsNeverDropped(t *testing.T) {
	g := got.T(t)

	c := &Client{events: make(chan proto.Event, 1)}

	c.push(proto.Event{Kind: proto.EventSessions})
	c.push(proto.Event{Kind: proto.EventNamespaces}) // coalesced into the pending one
	c.push(proto.Event{Kind: proto.EventBye, Reason: proto.ByeRotated})

	g.Eq(<-c.events, proto.Event{Kind: proto.EventBye, Reason: proto.ByeRotated})
	g.Len(c.events, 0)
}

// A request the server answered before it closed the stream was answered: the
// reply to a restart is followed at once by the Bye that ends the stream, and
// the request must not fail for it.
func TestReplyBeforeTheStreamEnded(t *testing.T) {
	g := got.T(t)

	// Both are there when the request looks, and it must pick the reply every time.
	for range 200 {
		r := &rpcStream{pending: map[uint64]chan proto.Reply{}, done: make(chan struct{})}
		ch := make(chan proto.Reply, 1)
		r.pending[1] = ch

		r.deliver(proto.Reply{ID: 1})
		r.fail(&proto.ByeError{Reason: proto.ByeRestarting})

		rep, err := r.await(ch)
		g.E(err)
		g.Eq(rep.ID, 1)
	}

	// With no reply, the stream's end is the answer.
	r := &rpcStream{pending: map[uint64]chan proto.Reply{}, done: make(chan struct{})}
	r.fail(&proto.ByeError{Reason: proto.ByeRestarting})

	var bye *proto.ByeError

	_, err := r.await(make(chan proto.Reply, 1))
	g.True(errors.As(err, &bye))
}
