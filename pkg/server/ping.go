package server

import (
	"context"
	"errors"
	"strings"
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

// errLost is a machine whose connection there was, and isn't when it comes to
// pinging it.
var errLost = errors.New("the connection to it was lost")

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

	l, _, err := r.measure()

	return l, err
}

// measure measures how r's machine is reached, by which path and through which
// relay, over the tunnel there is, and keeps that for whoever asks without
// measuring (see recall): it takes a round trip, or, with no answer, statusTimeout.
func (r *remote) measure() (l proto.Link, relay string, err error) {
	r.mu.Lock()

	tun := r.tun
	if tun == nil || r.c == nil {
		r.mu.Unlock()

		return l, "", errLost
	}

	relay = r.relayName()
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()

	l, err = tun.Link(ctx)
	if err != nil {
		err = errNoAnswer
	}

	if l.Path == proto.PathRelayed {
		l.Via = relay
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.tun == tun { // else it is about a tunnel that is gone
		r.link, r.relay = l, relay
	}

	return l, relay, err
}

// gauge measures r's machine in the background, unless that is being done, for
// what is kept to be about now while it is connected.
func (r *remote) gauge() {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.gauging {
		return
	}

	r.gauging = true

	go func() {
		_, _, _ = r.measure()

		r.mu.Lock()
		defer r.mu.Unlock()

		r.gauging = false
	}()
}

// recall fills in how a remote namespace's machine was reached when that was
// last measured: now, while it is connected, and before, for one that was let go
// since. One that can't be reached has none of it.
func (s *Server) recall(row *proto.StatusNamespace) {
	r := s.following(row.ID)
	if r == nil || strings.HasPrefix(row.State, proto.StateOffline) {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	row.Link, row.Relay = r.link, r.relay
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
