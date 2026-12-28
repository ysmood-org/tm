package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"maps"
	"net"
	"slices"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
)

// The machines let into a shared namespace are known by the keys they prove who
// they are with, which nobody can read. So each says what it is called whenever
// it asks how the namespace is (see nameMachine), and when it was let in is
// noted, and which machine had it let in: for the user to tell them apart, and
// remove the ones they pick. The others don't notice.
//
// Removing a machine keeps it from connecting; it undoes nothing the machine did
// with the shells it had here.

// machine is what is known of a machine let in, beside its key (see
// proto.LetInMachine). By is the key of the machine that had it let in.
type machine struct {
	Name string    `json:"name,omitempty"`
	At   time.Time `json:"at,omitzero"`
	By   string    `json:"by,omitempty"`
}

// maxMachineName is the longest a machine's name may be, in characters: it is
// another machine that says it.
const maxMachineName = 64

// machineID is the id of the machine with public key peer: hex digits, as every
// other id is, where the key may start with what a command takes for a flag.
func machineID(peer string) string {
	sum := sha256.Sum256([]byte(peer))

	return hex.EncodeToString(sum[:16])
}

// admit lets the machine with public key peer in, as the one with key by asked,
// or this one for "". The caller holds Server.mu.
func (sec *shareSecret) admit(peer, by string) {
	sec.Clients = append(slices.Clone(sec.Clients), peer)
	sec.note(peer, machine{At: time.Now(), By: by})
}

// note keeps m as what is known of the machine with public key peer. The caller
// holds Server.mu.
func (sec *shareSecret) note(peer string, m machine) {
	all := maps.Clone(sec.Machines)
	if all == nil {
		all = map[string]machine{}
	}

	all[peer] = m
	sec.Machines = all
}

// errRemoved refuses what a machine that was removed asks for on a stream it
// still has, as it is being cut off: to have itself let in anew, say.
var errRemoved = errors.New(proto.ByeRemoved)

// machineOn is the public key of the machine on stream c, which came in through
// shared namespace scope.
func (s *Server) machineOn(c *proto.Conn, scope string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sh := s.shares[scope]
	if sh == nil {
		return "", errNotShared
	}

	peer := sh.streams[c].machine
	if !slices.Contains(sh.sec.Clients, peer) {
		return "", errRemoved
	}

	return peer, nil
}

// nameMachine notes that the machine with public key peer, which was let into
// namespace id, says it is called name.
func (s *Server) nameMachine(id, peer, name string) {
	name = transport.Printable(name)
	if r := []rune(name); len(r) > maxMachineName {
		name = string(r[:maxMachineName])
	}

	if peer == "" || name == "" {
		return
	}

	s.mu.Lock()

	sh := s.shares[id]
	if sh == nil || !slices.Contains(sh.sec.Clients, peer) || sh.sec.Machines[peer].Name == name {
		s.mu.Unlock()

		return
	}

	m := sh.sec.Machines[peer]
	m.Name = name
	sh.sec.note(peer, m)
	s.mu.Unlock()

	if err := s.saveShare(sh); err != nil {
		log.Printf("namespace %s: save what a machine is called: %v", id, err)
	}
}

// errNotShared is what is asked of the sharing of a namespace that isn't shared.
var errNotShared = errors.New("the namespace isn't shared")

// Machines lists the machines let into shared namespace id, in the order they
// were.
func (s *Server) Machines(id string) ([]proto.LetInMachine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sh := s.shares[id]
	if sh == nil {
		return nil, errNotShared
	}

	connected := map[string]bool{}
	for _, p := range sh.peers {
		connected[p.machine] = true
	}

	out := make([]proto.LetInMachine, 0, len(sh.sec.Clients))

	for _, peer := range sh.sec.Clients {
		m := sh.sec.Machines[peer]
		l := proto.LetInMachine{ID: machineID(peer), Name: m.Name, At: m.At, Connected: connected[peer]}

		if m.By != "" {
			l.By = machineID(m.By)
		}

		out = append(out, l)
	}

	return out, nil
}

// RemoveMachines removes the machines with ids from those let into shared
// namespace id: each is told so, on every stream it has here, and cut off, and is
// refused from then on. With an id that is none of theirs it removes nothing.
func (s *Server) RemoveMachines(id string, ids []string) error {
	// Nobody is let in meanwhile (see letIn and LetIn).
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	s.mu.Lock()

	sh := s.shares[id]
	if sh == nil {
		s.mu.Unlock()

		return errNotShared
	}

	was := *sh.sec
	gone := map[string]bool{}

	for _, peer := range was.Clients {
		if slices.Contains(ids, machineID(peer)) {
			gone[peer] = true
		}
	}

	for _, m := range ids {
		if !slices.ContainsFunc(was.Clients, func(peer string) bool { return machineID(peer) == m }) {
			s.mu.Unlock()

			return errors.New("no machine with id " + m + " was let in")
		}
	}

	left := maps.Clone(was.Machines)
	maps.DeleteFunc(left, func(peer string, _ machine) bool { return gone[peer] })

	sh.sec.Machines = left
	sh.sec.Clients = slices.DeleteFunc(slices.Clone(was.Clients), func(peer string) bool { return gone[peer] })
	s.mu.Unlock()

	if err := s.saveShare(sh); err != nil {
		// Let in again after a restart, it isn't removed: say so, and leave it in.
		s.mu.Lock()
		sh.sec.Clients, sh.sec.Machines = was.Clients, was.Machines
		s.mu.Unlock()

		return err
	}

	log.Printf("namespace %s: removed %d machines", id, len(gone))
	s.expel(sh, gone)
	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return nil
}

// expel cuts off the machines gone, by their public keys, which were removed from
// those let into sh's namespace: each is said Bye on its streams, in the
// background, so the caller doesn't wait for a slow one.
func (s *Server) expel(sh *share, gone map[string]bool) {
	var (
		streams []*proto.Conn
		conns   []net.Conn
	)

	s.mu.Lock()

	for c, p := range sh.streams {
		if gone[p.machine] {
			streams = append(streams, c)

			// What changes is no news to it: it would ask what did as it is told to
			// go, which a tm up to v0.4.24 then doesn't hear.
			delete(s.subs, c)
		}
	}

	// A connection that is no stream yet has nobody to say Bye to, and never
	// becomes one (see addStream).
	for nc, p := range sh.peers {
		if gone[p.machine] {
			conns = append(conns, nc)
			delete(sh.peers, nc)
		}
	}
	s.mu.Unlock()

	go func() {
		s.byeAndDrain(streams, proto.ByeRemoved)

		for _, nc := range conns {
			_ = nc.Close()
		}
	}()
}
