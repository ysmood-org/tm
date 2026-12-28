package server

import (
	"context"
	"errors"
	"log"
	"net"
	"slices"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
)

// Relays of one's own: with the relay setting (see package settings) a machine
// shares its namespaces through the relays it names, too, and those that
// connected them go through these first. The default relays stay the fallback,
// both ways:
//
//   - The sharing machine keeps the listener it always had, at the lasting
//     address (see share.go) it always had, and has a second one on the relays
//     set, with keys, and so an address, of its own. That address carries its relay's details, so the
//     machines that use it need nothing set.
//   - It says the second address to the machines let in, each time they ask how
//     the namespace is (proto.Namespace.Reach). They keep it beside the first,
//     try it before the first, and go by the first while it doesn't answer.
//
// So nobody is cut off by the setting, whatever it names: not a machine that is
// off while it is set, nor one whose tm is from before it, nor all of them when
// the relays set are down, or can only be reached from some places.

const (
	// relayDialTimeout bounds the first dial through relays that were set,
	// after which the default ones are tried.
	relayDialTimeout = 5 * time.Second
	// relayRetry is how long relays that were set and didn't answer are left
	// alone, while the default ones do.
	relayRetry = 10 * time.Minute
	// relayGrace is how long a listener on relays no longer set is kept, for
	// the machines connected by it to move.
	relayGrace = 10 * time.Second
	// askedAgain is how long after a tunnel couldn't take over, as an answer
	// was waited for on the other, it is tried again.
	askedAgain = time.Second
)

// relayKeys is the keys of a shared namespace's address on the relays of the
// list at URL. Another list gets others.
type relayKeys struct {
	transport.Keys

	URL string `json:"url"`
}

// relayShare is a shared namespace's listener on the relays set: those of the
// list at url. t is nil until it is up, and err why it isn't, once it was tried,
// which closes tried.
type relayShare struct {
	url   string
	t     *transport.Share
	err   error
	tried chan struct{}
}

// oldShare is a listener on relays that are no longer set. leaving is set once
// it is to be closed (see retire).
type oldShare struct {
	t       *transport.Share
	leaving bool
}

// useRelay has sh listen on the relays of the list at url too, or on none but
// the default ones for "". The listener on those it used before stays up until
// this one is, and a while after, for the machines connected by it to be told.
// The caller holds s.mu.
func (s *Server) useRelay(sh *share, url string) {
	was := sh.via
	if (was == nil && url == "") || (was != nil && was.url == url) {
		return
	}

	if was != nil && was.t != nil {
		sh.old = append(sh.old, &oldShare{t: was.t})
	}

	sh.via = nil

	if url == "" {
		s.retire(sh)

		return
	}

	sh.via = &relayShare{url: url, tried: make(chan struct{})}

	go s.listenRelay(sh, sh.via)
}

// listenRelay brings up sh's listener via, trying again, backing off, for as
// long as it is the one sh is to have.
func (s *Server) listenRelay(sh *share, via *relayShare) {
	done := s.tryRelay(sh, via)
	close(via.tried)

	for backoff := time.Second; !done && s.waitRetry(sh, backoff); backoff = min(2*backoff, maxBackoff) {
		done = s.tryRelay(sh, via)
	}
}

// relayOptions is opt for a listener on the relays of the list at url, whose
// address carries the details of its relay: the machines that use it don't know of
// the list.
func relayOptions(opt transport.Options, url string) transport.Options {
	opt.DERPMapURL, opt.WholeAddr = url, true

	return opt
}

// tryRelay tries once to bring up sh's listener via, and serves what comes in
// by it once it is up. It reports whether there is nothing more to try: it is
// up, or no longer wanted.
func (s *Server) tryRelay(sh *share, via *relayShare) (done bool) {
	s.mu.Lock()
	kept := sh.sec.Relay
	s.mu.Unlock()

	keys := relayKeys{URL: via.url}

	if kept != nil && kept.URL == via.url {
		keys = *kept
	} else {
		keys.Keys, kept = *transport.NewKeys(), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), shareTimeout)
	t, err := transport.Listen(ctx, &keys.Keys, relayOptions(s.topt, via.url))

	cancel()

	s.mu.Lock()
	wanted := s.shares[sh.ns] == sh && sh.via == via && !s.stopping

	if wanted {
		via.t, via.err = t, err
		if err == nil {
			sh.sec.Relay = &keys

			s.retire(sh)
		}
	}
	s.mu.Unlock()

	if !wanted {
		if t != nil {
			_ = t.Close()
		}

		return true
	}

	if err != nil {
		log.Printf("share namespace %s on the relays set: %v", sh.ns, err)

		return false
	}

	if kept == nil || kept.Region != keys.Region {
		if err := s.saveShare(sh); err != nil {
			// It is another address after a restart, which is told then.
			log.Printf("namespace %s: save its keys on the relays set: %v", sh.ns, err)
		}
	}

	go s.acceptShared(sh, t)

	s.broadcast(proto.Event{Kind: proto.EventNamespaces, NS: sh.ns})

	return true
}

// retire closes sh's listeners on relays that are no longer set, relayGrace
// from now: the machines connected by them were told of the others by then.
// Those that still are reconnect, as they do to a server that restarts. The
// caller holds s.mu.
func (s *Server) retire(sh *share) {
	for _, o := range sh.old {
		if o.leaving {
			continue
		}

		o.leaving = true

		s.closeLater(sh, o.t, s.relayGrace)
	}
}

// closeLater closes t, a listener of sh that is no longer wanted, d from now.
func (s *Server) closeLater(sh *share, t *transport.Share, d time.Duration) {
	go func() {
		select {
		case <-time.After(d):
			s.closeListener(sh, t)
		case <-s.stopped:
		}
	}()
}

// closeListener closes t, one of sh's listeners, and what came in by it.
func (s *Server) closeListener(sh *share, t *transport.Share) {
	s.mu.Lock()

	if s.shares[sh.ns] != sh || s.stopping {
		s.mu.Unlock()

		return // whatever ended sh closes it (see cutOff and closeShares)
	}

	var conns []*proto.Conn

	for c, by := range sh.streams {
		if by.t == t {
			conns = append(conns, c)
		}
	}
	s.mu.Unlock()

	t.StopAccepting()
	s.byeAndDrain(conns, proto.ByeRestarting)

	_ = t.Close()

	s.mu.Lock()
	defer s.mu.Unlock()

	sh.old = slices.DeleteFunc(sh.old, func(o *oldShare) bool { return o.t == t })
	sh.invites = slices.DeleteFunc(sh.invites, func(inv *invite) bool { return inv.t == t })
}

// reach is where shared namespace id is reached, for the machine at the other end
// of c, which was let into it. Nil while that isn't settled, as a listener is
// coming up: it goes on by what it knows — unless it came by an address that was
// shown, which is about to be closed, and may know no other.
func (s *Server) reach(id string, c *proto.Conn) *proto.Reach {
	s.mu.Lock()
	defer s.mu.Unlock()

	sh := s.shares[id]
	if sh == nil {
		return nil
	}

	coming := sh.via != nil && sh.via.t == nil
	if coming && !sh.invited(sh.streams[c].t) {
		return nil
	}

	at := &proto.Reach{}

	if sh.t != nil {
		at.Addr = sh.t.Addr()
	}

	if sh.via != nil && !coming {
		at.RelayAddr, at.Relay = sh.via.t.Addr(), sh.via.t.Relay()
	}

	return at
}

// relays is what /status says of the relays sh is reached through. The caller
// holds s.mu.
func (sh *share) relays() string {
	def := "none of the default relays"
	if sh.t != nil {
		def = sh.t.Relay()
	}

	switch {
	case sh.via == nil:
		return def
	case sh.via.t != nil:
		return sh.via.t.Relay() + ", or else " + def
	case sh.via.err != nil:
		return def + ", as those set can't be used: " + sh.via.err.Error()
	}

	return def
}

// relayName is what the relay r's tunnel goes through until it is direct is
// called: as the namespace's machine says, for one it has set, else as the tunnel
// knows it. The caller holds r.mu.
func (r *remote) relayName() string {
	if at := r.ns.Remote; at.Relay != "" && r.over == at.RelayAddr {
		return at.Relay
	}

	return r.tun.Relay()
}

// aim is the address of r to connect by: the one on the relays its machine has
// set, if any, unless it didn't answer lately. The caller holds r.mu.
func (r *remote) aim() string {
	at := r.ns.Remote

	if at.RelayAddr != "" && time.Since(r.balked) >= relayRetry {
		return at.RelayAddr
	}

	return at.Addr
}

// astray reports whether r's tunnel goes to an address the namespace no longer
// has: what listens there is about to be closed. The caller holds r.mu.
func (r *remote) astray() bool {
	return r.over != r.ns.Remote.Addr && r.over != r.ns.Remote.RelayAddr
}

// unproven reports whether tun, a tunnel of r, goes through the relays its
// machine has set and was never up, while there is the other address to try.
func (r *remote) unproven(tun *transport.Tunnel) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	at := r.ns.Remote

	return r.tun == tun && r.over == at.RelayAddr && r.over != at.Addr && !tun.Used()
}

// abandon closes tun, by which r's server can't be reached, for the next to go
// to the other of the namespace's addresses, when it has two.
func (r *remote) abandon(tun *transport.Tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.tun != tun {
		return // another took its place
	}

	r.balked = time.Time{}
	if r.over == r.ns.Remote.RelayAddr {
		r.balked = time.Now()
	}

	r.closeTunnel()
}

// seekBetter has a connected r move to the address to connect by, when that has
// become another than the one it is connected by: the namespace's machine set
// other relays, or those it has set didn't answer when r was connected. It moves
// only once a tunnel to that one is up (see takeOver), and not under a terminal
// that is attached or a port that is forwarded, which would be cut off, but for
// an address that is about to stop working.
func (s *Server) seekBetter(r *remote) {
	r.mu.Lock()
	defer r.mu.Unlock()

	addr := r.aim()

	if r.c == nil || r.tun == nil || r.gone || r.probing || r.next != nil || r.over == addr ||
		(r.attaches > 0 && !r.astray()) {
		return
	}

	opt := s.topt
	opt.Identity = r.key
	r.probing = true

	go func() {
		tun := transport.NewTunnel(addr, opt)

		nc, err := dialWithin(tun, remoteDialTimeout)
		if err == nil {
			_ = nc.Close() // it is up: that is all this was to find out
		}

		if !r.offer(tun, addr, err) {
			_ = tun.Close()
		}
	}()
}

// offer has tun, a tunnel to addr, take the place of r's, when it came up: err
// is why it didn't. It reports whether tun is r's from now on.
func (r *remote) offer(tun *transport.Tunnel, addr string, err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.probing = false

	if err != nil {
		if addr == r.ns.Remote.RelayAddr {
			r.balked = time.Now()
		}

		return false
	}

	if r.c == nil || r.gone {
		return false // the next connection finds its way by itself
	}

	r.next, r.nextOver = tun, addr
	r.wake()

	return true
}

// wake has r's watch loop look at the tunnel that is to take over.
func (r *remote) wake() {
	select {
	case r.ready <- struct{}{}:
	default:
	}
}

// takeOver puts the tunnel that is up in the place of r's, closing that and c,
// the connection over it: the next one goes through the new tunnel. It reports
// false when it doesn't: there is none, it isn't the better one any more, or
// something would be cut off. A request under way is waited out.
func (r *remote) takeOver(c *client.Client) bool {
	r.mu.Lock()

	tun, over := r.next, r.nextOver

	if tun != nil && r.asks > 0 {
		r.mu.Unlock()
		time.AfterFunc(askedAgain, r.wake)

		return false
	}

	r.next = nil

	if tun == nil || over != r.aim() || (r.attaches > 0 && !r.astray()) {
		r.mu.Unlock()

		if tun != nil {
			_ = tun.Close()
		}

		return false
	}

	r.c = nil // what is asked from now on waits for the next
	r.mu.Unlock()

	// Before its tunnel goes: a client that loses its stream dials again. And
	// not holding r.mu, which it does that with.
	_ = c.Close()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.gone {
		_ = tun.Close()

		return true
	}

	r.closeTunnel()
	r.tun, r.over, r.switched = tun, over, true

	return true
}

// tookOver reports, once, whether another tunnel took the place of r's.
func (r *remote) tookOver() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	was := r.switched
	r.switched = false

	return was
}

// checkRelays reports what is wrong with the relay list at url, if anything.
func checkRelays(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), configTimeout)
	defer cancel()

	err := transport.CheckRelays(ctx, url)

	var late net.Error
	if errors.As(err, &late) && late.Timeout() {
		return errors.New("the relay list can't be fetched there: no answer")
	} else if err != nil {
		return errors.New("the relay list can't be used there: " + err.Error())
	}

	return nil
}
