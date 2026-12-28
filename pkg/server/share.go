package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net"
	"slices"
	"time"

	"tailscale.com/tailcfg"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
)

const (
	// shareTimeout bounds how long sharing waits for a namespace's listener to
	// come up: fetching the relay list and picking a region take a moment.
	shareTimeout = 30 * time.Second
	// letInWindow is how long an address that is shown lets a machine in (see
	// invite).
	letInWindow = 3 * time.Minute
	// inviteGrace is how long the listener of such an address is kept once it
	// lets no machine in any more: a tm from before /connect took the lasting
	// address (see Connect) is told that a moment after it was let in, and what
	// comes late is refused, rather than left without an answer.
	inviteGrace = 30 * time.Second
)

// A shared namespace has two kinds of address. The lasting one is for the
// machines let in: it stays the same for as long as the namespace is shared, nobody
// is shown it, and it lets in no machine that wasn't let in before. The other is thrown away: each
// time an address is asked for, to be shown, a listener is brought up with keys
// of its own (see invite), whose address lets one machine in and tells it the
// lasting one. Then it is closed, so whoever comes by a copy of what was shown
// has the address of nothing.

// shareSecret is what a shared namespace keeps in its secret file: the keys its
// lasting address comes from, those of its address on the relays set, if any (see
// relay.go), and the machines it let in, by their public keys.
type shareSecret struct {
	transport.Keys

	Relay   *relayKeys `json:"relay,omitempty"`
	Clients []string   `json:"clients,omitempty"`
	// Machines is what is known of those machines, by the same keys: beside
	// Clients, which is all that a tm from before it reads. One let in by such a
	// tm isn't there until it said its name. It is replaced, never changed, as
	// what is being saved is read without Server.mu.
	Machines map[string]machine `json:"machines,omitempty"`
}

// share is one shared namespace's tailcat listener, and the streams that came
// in through it — what an unshare cuts off.
type share struct {
	ns string
	// ready is closed once the listener is up, or failed (err).
	ready chan struct{}
	t     *transport.Share
	err   error
	// via is its listener on the relays set to be used first, nil when none are
	// (see relay.go), and old those on relays that were, until they are closed.
	// Guarded by Server.mu.
	via *relayShare
	old []*oldShare
	// sec is what the share keeps on disk. Guarded by Server.mu.
	sec *shareSecret
	// invites is the addresses shown whose listeners are up: at most the last
	// lets a machine in, and those before it are about to be closed. They are kept
	// nowhere else, so none outlives the server. Guarded by Server.mu.
	invites []*invite

	// streams is the streams being served, each with the machine it is from and
	// the listener it came in by. Guarded by Server.mu, as is peers.
	streams map[*proto.Conn]sharePeer
	// peers is the connections being served, each with the machine it is from
	// (see peerLinks).
	peers map[net.Conn]sharePeer
}

// invite is the listener of an address that was shown, which is thrown away once
// it has let one machine in. open is set while it is to: until a machine came,
// letInWindow has passed, or another address was shown.
type invite struct {
	t    *transport.Share
	open bool
}

// sharePeer is the machine a connection to a shared namespace is from, by its
// public key, the listener it came in by, and when it was made.
type sharePeer struct {
	machine string
	t       *transport.Share
	since   time.Time
}

// listeners is every listener of the share that is up. The caller holds s.mu.
func (sh *share) listeners() []*transport.Share {
	all := []*transport.Share{sh.t}
	if sh.via != nil {
		all = append(all, sh.via.t)
	}

	for _, o := range sh.old {
		all = append(all, o.t)
	}

	for _, inv := range sh.invites {
		all = append(all, inv.t)
	}

	return slices.DeleteFunc(all, func(t *transport.Share) bool { return t == nil })
}

// inviting is the invite that lets the next machine in, or nil when none does.
// The caller holds s.mu.
func (sh *share) inviting() *invite {
	if n := len(sh.invites); n > 0 && sh.invites[n-1].open {
		return sh.invites[n-1]
	}

	return nil
}

// invited reports whether t is the listener of an address that was shown. The
// caller holds s.mu.
func (sh *share) invited(t *transport.Share) bool {
	return slices.ContainsFunc(sh.invites, func(inv *invite) bool { return inv.t == t })
}

// addr is the lasting address: the one on the default relays, which every tm can
// use, or, while those are out of reach, the one on the relays set. Empty when
// neither listener is up. The caller holds s.mu.
func (sh *share) addr() string {
	switch {
	case sh.t != nil:
		return sh.t.Addr()
	case sh.via != nil && sh.via.t != nil:
		return sh.via.t.Addr()
	}

	return ""
}

// state is how the share is doing, for Namespace.State. The caller holds s.mu.
func (sh *share) state() string {
	select {
	case <-sh.ready:
	default:
		return proto.StateStarting
	}

	switch {
	case sh.err != nil && sh.addr() == "":
		return "error: " + sh.err.Error()
	case sh.inviting() != nil:
		return proto.StateLettingIn
	}

	return ""
}

// startShares brings up a listener for every namespace left shared, in the
// background, each with its saved keys so its address doesn't change. Menus
// don't wait for the relay: a namespace shows starting until it is up.
func (s *Server) startShares() {
	list, err := s.core.st.ListNamespaces()
	if err != nil {
		log.Printf("list namespaces: %v", err)

		return
	}

	for _, ns := range list {
		if !ns.Shared || ns.IsRemote() {
			continue
		}

		sec, err := s.loadSecret(ns.ID)
		if err != nil || sec == nil {
			log.Printf("namespace %s is shared but has no usable keys: %v", ns.ID, err)

			continue
		}

		s.mu.Lock()
		s.startShare(ns.ID, sec)
		s.mu.Unlock()
	}
}

// startShare starts the listeners for namespace id with sec's keys, in the
// background, and records them. The caller holds s.mu.
func (s *Server) startShare(id string, sec *shareSecret) *share {
	sh := &share{
		ns: id, ready: make(chan struct{}), sec: sec,
		streams: map[*proto.Conn]sharePeer{}, peers: map[net.Conn]sharePeer{},
	}
	s.shares[id] = sh

	go s.listenShare(sh)

	s.useRelay(sh, s.settings.Relay())

	return sh
}

// listenShare brings sh's listener up, then takes the streams that come in
// through it. One that can't come up — the relay out of reach, as at boot
// before the network is — is tried again, backing off, for as long as sh is
// the namespace's share. sh is ready after the first try either way, so
// whoever shared it hears why it failed, and its state says so until a try
// succeeds.
func (s *Server) listenShare(sh *share) {
	region := sh.sec.Region
	backoff := time.Second

	for first := true; ; first = false {
		t, current := s.tryListen(sh, &region, first)
		if !current {
			return
		}

		if t != nil {
			s.acceptShared(sh, t)

			return
		}

		if !s.waitRetry(sh, backoff) {
			return
		}

		backoff = min(2*backoff, maxBackoff)
	}
}

// tryListen tries once to bring sh's listener up, and records how it went on
// sh: always the first time, which makes sh ready, and after that only while
// sh is still the namespace's share. It returns the listener, if it came up,
// and whether sh is still the share: if not, the listener is closed. region is
// the region last saved for sh's keys, which a listener that picked another
// saves.
func (s *Server) tryListen(sh *share, region *tailcfg.DERPRegionID, first bool) (*transport.Share, bool) {
	keys := sh.sec.Keys // which nothing else changes

	ctx, cancel := context.WithTimeout(context.Background(), shareTimeout)
	t, err := transport.Listen(ctx, &keys, s.topt)

	cancel()

	if err == nil && keys.Region != *region {
		// The region picked is the address's from now on.
		s.mu.Lock()
		sh.sec.Keys = keys
		s.mu.Unlock()

		if err = s.saveShare(sh); err == nil {
			*region = keys.Region
		} else {
			// An address that would be another after a restart isn't given out.
			_ = t.Close()
			t = nil
		}
	}

	s.mu.Lock()
	current := s.shares[sh.ns] == sh && !s.stopping

	if current || first {
		sh.t, sh.err = t, err
	}

	if first {
		close(sh.ready)
	}
	s.mu.Unlock()

	if err != nil {
		log.Printf("share namespace %s: %v", sh.ns, err)
	}

	if !current {
		if t != nil {
			_ = t.Close()
		}

		return nil, false
	}

	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return t, true
}

// waitRetry waits d before sh's listener is tried again, reporting false when
// there is no reason to: the server stopped, or sh is no longer the
// namespace's share — unshared, or shared again, meanwhile.
func (s *Server) waitRetry(sh *share, d time.Duration) bool {
	select {
	case <-time.After(d):
	case <-s.stopped:
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.shares[sh.ns] == sh
}

// acceptShared serves each stream that comes in through sh's listener t,
// until it is closed.
func (s *Server) acceptShared(sh *share, t *transport.Share) {
	for {
		nc, err := t.Accept()
		if err != nil {
			return
		}

		go s.serveShared(sh, t, nc)
	}
}

// serveShared serves a stream that came in through sh by its listener t, if the
// machine that opened it is let in; otherwise it is refused, saying so.
func (s *Server) serveShared(sh *share, t *transport.Share, nc net.Conn) {
	machine, err := t.Identify(nc)
	if err != nil {
		_ = nc.Close()

		return
	}

	if s.letIn(sh, t, machine) && s.addPeer(sh, nc, sharePeer{machine: machine, t: t, since: time.Now()}) {
		s.serveConn(nc, sh.ns)

		s.mu.Lock()
		delete(sh.peers, nc)
		s.mu.Unlock()

		return
	}

	c := proto.NewConn(nc)
	defer func() { _ = c.Close() }()

	_ = proto.Refuse(c, proto.ByeNotLetIn)
}

// addPeer records connection nc to sh, from p, reporting false when sh is no
// longer its namespace's share: it lets nobody in, though a listener of it may be
// up for a moment yet. So when the machine was removed meanwhile.
func (s *Server) addPeer(sh *share, nc net.Conn, p sharePeer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.shares[sh.ns] != sh || !slices.Contains(sh.sec.Clients, p.machine) {
		return false
	}

	sh.peers[nc] = p

	return true
}

// describe fills in what /status says of shared namespace row.ID: the relays
// it is reached through, how many machines it let in, and how each of those
// connected is reached, the one connected longest first.
func (s *Server) describe(row *proto.StatusNamespace) {
	s.mu.Lock()

	sh := s.shares[row.ID]
	if sh != nil {
		row.LetIn = len(sh.sec.Clients)
	}

	if sh == nil || sh.addr() == "" {
		s.mu.Unlock()

		return // no listener of it is up
	}

	row.Relay = sh.relays()
	known := sh.sec.Machines

	// A machine has several connections, and for a moment two tunnels, when it
	// had to make a new one: it is reached as its last connection is.
	last := map[string]net.Conn{}
	since := map[string]time.Time{}

	for nc, p := range sh.peers {
		if at, ok := since[p.machine]; !ok || p.since.Before(at) {
			since[p.machine] = p.since
		}

		if was, ok := last[p.machine]; !ok || p.since.After(sh.peers[was].since) {
			last[p.machine] = nc
		}
	}

	by := make(map[net.Conn]*transport.Share, len(last))
	for _, nc := range last {
		by[nc] = sh.peers[nc].t
	}
	s.mu.Unlock()

	machines := slices.SortedFunc(maps.Keys(last), func(a, b string) int {
		return cmp.Or(since[a].Compare(since[b]), cmp.Compare(a, b))
	})

	row.Peers = make([]proto.Peer, 0, len(machines))

	for _, m := range machines {
		nc := last[m]
		l := by[nc].Links([]net.Conn{nc})[0]
		l.Since = since[m]
		row.Peers = append(row.Peers, proto.Peer{Link: l, ID: machineID(m), Name: known[m].Name})
	}
}

// letIn reports whether the machine with public key peer, which came in by
// sh's listener t, may use sh's namespace: one let in before may, and so may the
// first to come by an address that is shown — which is let in for good, and has
// used the address up.
func (s *Server) letIn(sh *share, t *transport.Share, peer string) bool {
	s.mu.Lock()
	known := slices.Contains(sh.sec.Clients, peer)
	s.mu.Unlock()

	if known {
		return true
	}

	// Holding recordMu, sh can't stop being the namespace's share between the
	// check that it is and the save below.
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	s.mu.Lock()

	if slices.Contains(sh.sec.Clients, peer) {
		s.mu.Unlock()

		return true
	}

	inv := sh.inviting()
	if s.shares[sh.ns] != sh || inv == nil || inv.t != t {
		s.mu.Unlock()

		return false
	}

	sh.sec.admit(peer, "")
	s.endInvite(sh, inv)
	s.mu.Unlock()

	if err := s.saveShare(sh); err != nil {
		log.Printf("namespace %s: save the machine let in: %v", sh.ns, err)
	}

	log.Printf("namespace %s let a machine in", sh.ns)
	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return true
}

// invite returns a new address of sh's namespace, to be shown, once sh has a
// lasting one to tell the machine that comes by it: the first to, for s.window,
// is let in. An address shown before lets nobody in from then on. The caller
// holds s.recordMu, so sh stays the namespace's share.
func (s *Server) invite(sh *share) (string, error) {
	if err := s.awaitAddr(sh); err != nil {
		return "", err
	}

	t, err := s.listenInvite(sh)
	if err != nil {
		return "", err
	}

	inv := &invite{t: t, open: true}

	s.mu.Lock()

	if s.stopping {
		s.mu.Unlock()

		_ = t.Close()

		return "", errors.New("the server is stopping")
	}

	if was := sh.inviting(); was != nil {
		s.endInvite(sh, was)
	}

	sh.invites = append(sh.invites, inv)
	s.mu.Unlock()

	go s.acceptShared(sh, t)

	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	time.AfterFunc(s.window, func() {
		s.mu.Lock()
		over := s.endInvite(sh, inv)
		s.mu.Unlock()

		if over {
			s.broadcast(proto.Event{Kind: proto.EventNamespaces})
		}
	})

	return t.Addr(), nil
}

// listenInvite brings up a listener for sh with keys of its own, on the relay sh
// has a listener on: of the default ones, or, when that has none or can't be used
// now, of those set.
func (s *Server) listenInvite(sh *share) (*transport.Share, error) {
	type relay struct {
		region tailcfg.DERPRegionID
		opt    transport.Options
	}

	var on []relay

	s.mu.Lock()

	if sh.t != nil {
		on = append(on, relay{sh.sec.Region, s.topt})
	}

	if sh.via != nil && sh.via.t != nil {
		on = append(on, relay{sh.sec.Relay.Region, relayOptions(s.topt, sh.via.url)})
	}
	s.mu.Unlock()

	err := errShareTimeout

	for _, r := range on {
		keys := transport.NewKeys()
		keys.Region = r.region

		ctx, cancel := context.WithTimeout(context.Background(), shareTimeout)
		t, lerr := transport.Listen(ctx, keys, r.opt)

		cancel()

		if lerr == nil {
			return t, nil
		}

		err = lerr
	}

	return nil, err
}

// endInvite has inv, an invite of sh, let no machine in any more, and its
// listener closed s.inviteGrace from now. It reports false when it had already.
// The caller holds s.mu.
func (s *Server) endInvite(sh *share, inv *invite) bool {
	if !inv.open {
		return false
	}

	inv.open = false

	s.closeLater(sh, inv.t, s.inviteGrace)

	return true
}

// awaitAddr waits for sh to have a lasting address: for its listener on the
// default relays, and, when that can't come up, for the one on the relays set.
func (s *Server) awaitAddr(sh *share) error {
	timeout := time.After(shareTimeout)

	select {
	case <-sh.ready:
	case <-timeout:
		return errShareTimeout
	}

	s.mu.Lock()
	addr, err, via := sh.addr(), sh.err, sh.via
	s.mu.Unlock()

	if addr != "" {
		return nil
	}

	if via == nil {
		return err
	}

	select {
	case <-via.tried:
	case <-timeout:
		return errShareTimeout
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if sh.addr() == "" {
		return err
	}

	return nil
}

var errShareTimeout = errors.New("timed out sharing the namespace")

// Share shares local namespace id, unless it is already, and returns an address
// of it to show, a new one each time, which lets in the first machine to connect
// with it, for letInWindow (see invite).
func (s *Server) Share(id string) (string, error) {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	ns, err := s.core.st.GetNamespace(id)
	if err != nil {
		return "", err
	}

	if ns.IsRemote() {
		return "", errors.New("only a namespace of this machine can be shared")
	}

	s.mu.Lock()

	sh := s.shares[id]
	if sh != nil && sh.state() != proto.StateStarting && len(sh.listeners()) == 0 {
		delete(s.shares, id) // it failed to come up: try again

		sh = nil
	}
	s.mu.Unlock()

	if sh == nil {
		if sh, err = s.newShare(ns); err != nil {
			return "", err
		}
	}

	return s.invite(sh)
}

// newShare marks ns shared and starts its listener, with the keys it kept from
// an earlier share or new ones.
func (s *Server) newShare(ns proto.Namespace) (*share, error) {
	sec, err := s.loadSecret(ns.ID)
	if err != nil {
		return nil, err
	}

	if sec == nil {
		sec = &shareSecret{Keys: *transport.NewKeys()}
		if err := s.saveSecret(ns.ID, sec); err != nil {
			return nil, err
		}
	}

	ns.Shared = true
	if err := s.core.st.SaveNamespace(ns); err != nil {
		return nil, err
	}

	s.mu.Lock()
	sh := s.startShare(ns.ID, sec)
	s.mu.Unlock()

	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return sh, nil
}

// Unshare stops sharing namespace id: its listener goes, everyone connected
// through it is sent Bye unshared and cut off, and its keys are deleted, so
// sharing it again gives a new address.
func (s *Server) Unshare(id string) error {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	return s.unshare(id)
}

// unshare is Unshare for a caller holding s.recordMu.
func (s *Server) unshare(id string) error {
	ns, err := s.core.st.GetNamespace(id)
	if err != nil {
		return err
	}

	s.mu.Lock()
	sh := s.shares[id]
	delete(s.shares, id)
	s.mu.Unlock()

	if sh != nil {
		s.cutOff(sh, proto.ByeUnshared)
	}

	s.secretMu.Lock() // what the share was saving is written by then
	err = s.core.st.DeleteSecret(id)
	s.secretMu.Unlock()

	if err != nil {
		return err
	}

	if ns.Shared {
		ns.Shared = false
		if err := s.core.st.SaveNamespace(ns); err != nil {
			return err
		}
	}

	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return nil
}

// cutOff stops sh taking streams, says Bye with reason on the ones it took,
// and shuts its tailcat servers down once they are told — in the background, so
// the caller doesn't wait on a slow peer.
func (s *Server) cutOff(sh *share, reason string) {
	s.mu.Lock()

	conns := make([]*proto.Conn, 0, len(sh.streams))
	for c := range sh.streams {
		conns = append(conns, c)

		delete(s.subs, c) // what changes is no news to it (see expel)
	}

	up := sh.listeners()
	s.mu.Unlock()

	for _, t := range up {
		t.StopAccepting()
	}

	go func() {
		<-sh.ready // it may be coming up on the default relays yet

		s.mu.Lock()
		listeners := sh.listeners()
		s.mu.Unlock()

		for _, t := range listeners {
			t.StopAccepting()
		}

		s.byeAndDrain(conns, reason)

		for _, t := range listeners {
			_ = t.Close()
		}
	}()
}

// stopShares stops every listener taking streams, for a server that is
// restarting: a machine reconnecting must wait for the new one.
func (s *Server) stopShares() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, sh := range s.shares {
		for _, t := range sh.listeners() {
			t.StopAccepting()
		}
	}
}

// closeShares shuts every listener that is up down, for a server that is
// stopping: one still coming up closes itself, seeing the server stop. Their
// streams were told Bye with the rest.
func (s *Server) closeShares() {
	s.mu.Lock()

	listeners := make([]*transport.Share, 0, len(s.shares))
	for _, sh := range s.shares {
		listeners = append(listeners, sh.listeners()...)
	}
	s.mu.Unlock()

	for _, t := range listeners {
		_ = t.Close()
	}
}

// saveShare writes what sh keeps on disk, as it is now, unless sh is no longer
// its namespace's share: the file is another's then, or gone. One at a time, so
// what is written last is what sh came to last.
func (s *Server) saveShare(sh *share) error {
	s.secretMu.Lock()
	defer s.secretMu.Unlock()

	s.mu.Lock()
	current, sec := s.shares[sh.ns] == sh, *sh.sec
	s.mu.Unlock()

	if !current {
		return nil
	}

	return s.saveSecret(sh.ns, &sec)
}

// loadSecret reads namespace id's secret file, or nil when it has none.
func (s *Server) loadSecret(id string) (*shareSecret, error) {
	data, err := s.core.st.Secret(id)
	if err != nil || data == nil {
		return nil, err
	}

	var sec shareSecret
	if err := json.Unmarshal(data, &sec); err != nil {
		return nil, err
	}

	return &sec, nil
}

func (s *Server) saveSecret(id string, sec *shareSecret) error {
	data, err := json.Marshal(sec)
	if err != nil {
		return err
	}

	return s.core.st.SaveSecret(id, data)
}

// shareAddr reports whether addr is the address of a namespace this server
// shares.
func (s *Server) shareAddr(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, sh := range s.shares {
		if slices.ContainsFunc(sh.listeners(), func(t *transport.Share) bool { return t.Addr() == addr }) {
			return true
		}
	}

	return false
}

// shareState is the state of namespace id's share, for Namespace.State.
func (s *Server) shareState(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sh := s.shares[id]; sh != nil {
		return sh.state()
	}

	return ""
}
