package server

import (
	"context"
	"errors"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// Pinging a namespace of another machine (/ping) finds out whether that answers
// now, and how long that takes: it is connected first when it isn't, as anything
// else asked of it would have it. One that was offline is tried again at once,
// rather than said to be so still.

// errNoAnswer is a machine that is connected and didn't answer a ping.
var errNoAnswer = errors.New("it is connected, and didn't answer in time")

// Ping measures how the machine of remote namespace id is reached.
func (s *Server) Ping(id string) (proto.Link, error) {
	r := s.remote(id)
	if r == nil {
		return proto.Link{}, errors.New("not a namespace of another machine")
	}

	defer s.asking(r)()

	if _, err := r.awaitAnew(); err != nil {
		return proto.Link{}, err
	}

	r.mu.Lock()
	tun, relay := r.tun, ""

	if tun != nil {
		relay = r.relayName()
	}
	r.mu.Unlock()

	if tun == nil {
		return proto.Link{}, errNoAnswer // it was lost just now
	}

	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()

	l, err := tun.Link(ctx)
	if err != nil {
		return proto.Link{}, errNoAnswer
	}

	if l.Path == proto.PathRelayed {
		l.Via = relay
	}

	return l, nil
}

// awaitAnew is await for a namespace that may have come back since it was last
// found offline: it is tried again now, and given as long as one that connects.
// It is tried through a new tunnel: a machine that was started anew knows nothing
// of the old one, which takes most of that time to find out.
func (r *remote) awaitAnew() (*client.Client, error) {
	c, err := r.await()
	if err == nil {
		return c, nil
	}

	r.mu.Lock()

	gone := r.gone
	if !gone && r.c == nil && r.attaches == 0 {
		r.closeTunnel()
	}
	r.mu.Unlock()

	if gone {
		return nil, err // its address stopped working for good
	}

	select {
	case r.nudge <- struct{}{}:
	default:
	}

	for deadline := time.Now().Add(connectWait); time.Now().Before(deadline); {
		r.mu.Lock()
		c, gone = r.c, r.gone
		r.mu.Unlock()

		if c != nil {
			return c, nil
		}

		if gone {
			break
		}

		select {
		case <-time.After(50 * time.Millisecond):
		case <-r.closed:
			return nil, errRemoteDropped
		}
	}

	return r.client()
}
