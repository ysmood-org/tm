package server

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
)

// Passing namespaces: a machine has another connect a namespace that a third
// has — or either of them is itself — so that the namespace is reached from
// there without the machines in between. Say w connected x, and x connected
// y: w has y's namespace connected on itself, or on any machine it reaches,
// and what w has connected, or shares, on any of those.
//
// The machine that is to connect a namespace makes a key for it and says its
// public half (Offer). The machine sharing the namespace lets that key in,
// asked by one it let in before, which has the namespace connected (LetIn),
// and answers with the namespace's lasting address (see share.go) — which the
// first is told (Adopt), and connects with from then on.
// The machine that arranges it, w, is in none of those connections, and no
// private key leaves the machine that made it.
//
// w asks each of them over the connections there are: a request with a path
// (Args.Via) is passed on by each machine to the next, the machine of the
// namespace the path starts with, which it has connected — at most
// proto.MaxHops of them. That is how w learns what there is, too: each
// machine says what it has connected (Machine), and w asks those in turn.
//
// It gives w nothing it couldn't take: a machine let into a namespace has
// shells on the sharing machine, as its user, and so on along the path — w
// could run a tm in each to connect the next. The namespace's machine notes which
// machine had another let in, so whoever removes the one can remove the other too
// (see machines.go).

const (
	// connectWait is how long a namespace that is still connecting is waited
	// for before a request for its machine gives up.
	connectWait = 15 * time.Second
	// settleWait is how long a machine saying what it has connected waits for
	// those still connecting, to say how they are doing.
	settleWait = 3 * time.Second
)

// hopTimeout bounds a request passed on to a machine that passes it on rest
// more times: each may wait connectWait for the next, then remoteTimeout for
// its answer.
func hopTimeout(rest int) time.Duration {
	return remoteTimeout + time.Duration(rest)*(connectWait+remoteTimeout)
}

// await returns r's rpc client, waiting up to connectWait for a connection
// that is coming up — one that wasn't needed for a while is let go, and comes
// back on the next use.
func (r *remote) await() (*client.Client, error) {
	deadline := time.Now().Add(connectWait)

	for {
		r.mu.Lock()
		// With no state yet it is between two connections.
		c, connecting := r.c, r.state == "" || r.state == proto.StateConnecting || r.state == proto.StateIdle
		r.mu.Unlock()

		if c != nil {
			return c, nil
		}

		if !connecting || time.Now().After(deadline) {
			return r.client()
		}

		select {
		case <-time.After(50 * time.Millisecond):
		case <-r.closed:
			return nil, errRemoteDropped
		}
	}
}

// errTooOld stands in for errOutOfScope from a machine whose tm doesn't know
// a request this file makes, or the one for what listens on it (see
// forward): that is how such a tm refuses what it doesn't let a machine it
// shares with do.
var errTooOld = errors.New("tm there is too old for this: run /self-upgrade there")

// newer makes a refusal by an older tm of a request it doesn't know say so.
func newer(err error) error {
	var refused *proto.RemoteError
	if errors.As(err, &refused) && refused.Msg == errOutOfScope.Error() {
		return errTooOld
	}

	return err
}

// Machine says which machine this is, and the namespaces it has connected
// from other machines, with how each is doing and without its address, which
// only LetIn gives out. It brings their connections up, for the requests
// passed on through them that follow, and waits a moment for them.
func (s *Server) Machine() (proto.Machine, error) {
	list, err := s.core.Namespaces()
	if err != nil {
		return proto.Machine{}, err
	}

	m := proto.Machine{Host: s.core.Host()}

	for _, ns := range list {
		if !ns.IsRemote() {
			if ns.Default {
				m.ID = ns.ID
			}

			continue
		}

		s.remote(ns.ID)

		ns.Remote = &proto.Remote{Host: ns.Remote.Host}
		m.Connected = append(m.Connected, ns)
	}

	// A connection that wasn't needed for a while was let go, and comes up
	// now: what is listed says how it went, if that is soon known.
	for deadline := time.Now().Add(settleWait); ; time.Sleep(50 * time.Millisecond) {
		connecting := false

		for i := range m.Connected {
			m.Connected[i].State = s.remoteState(m.Connected[i].ID)
			connecting = connecting || m.Connected[i].State == proto.StateConnecting
		}

		if !connecting || time.Now().After(deadline) {
			return m, nil
		}
	}
}

// LetIn has the machine with public key peer let into namespace id for good, as
// the one with key by asks, or this one for "", and returns the namespace's
// address. A namespace this machine shares lets
// it in; one it connected from another machine is asked to, by this one,
// which that machine let in.
func (s *Server) LetIn(id, peer, by string) (string, error) {
	if !transport.ValidPublic(peer) {
		return "", errors.New("not a machine's key")
	}

	if r := s.remote(id); r != nil {
		defer s.asking(r)()

		c, err := r.await()
		if err != nil {
			return "", err
		}

		var addr string

		_, err = timed(func() (any, error) {
			return nil, c.Call(proto.OpNamespacesLetIn, proto.Args{ID: id, Key: peer}, &addr)
		})

		return addr, err
	}

	// Holding recordMu, the namespace's share stays that between the look at it
	// and the save below (see letIn).
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	s.mu.Lock()

	sh := s.shares[id]
	if sh == nil || sh.addr() == "" {
		s.mu.Unlock()

		return "", errNotShared
	}

	if by != "" && !slices.Contains(sh.sec.Clients, by) {
		s.mu.Unlock()

		return "", errRemoved
	}

	addr, known := sh.addr(), slices.Contains(sh.sec.Clients, peer)
	if !known {
		sh.sec.admit(peer, by)
	}

	s.mu.Unlock()

	if known {
		return addr, nil
	}

	if err := s.saveShare(sh); err != nil {
		return "", err
	}

	return addr, nil
}

// shareUp has local namespace id shared, as /share-namespace would but
// without letting in the next machine to come: a namespace of this machine's
// own that is passed to another lets in that machine's key, and no other.
// It returns once the namespace's listener is up.
func (s *Server) shareUp(id string) error {
	s.recordMu.Lock()

	s.mu.Lock()
	sh := s.shares[id]
	s.mu.Unlock()

	var err error

	if sh == nil {
		var ns proto.Namespace

		if ns, err = s.core.st.GetNamespace(id); err == nil {
			sh, err = s.newShare(ns)
		}
	}

	s.recordMu.Unlock()

	if err != nil {
		return err
	}

	return s.awaitAddr(sh)
}

// maxOffered bounds the keys kept for namespaces offered and not adopted
// yet: one more forgets them all, which fails the exports under way.
const maxOffered = 256

// Offer answers about namespaces ids, which another machine would have this
// one connect: whether each is this machine's own, or connected already, and
// otherwise the public half of a key made to connect it with, which is kept
// until Adopt says where.
func (s *Server) Offer(ids []string) ([]proto.Offer, error) {
	out := make([]proto.Offer, 0, len(ids))

	for _, id := range ids {
		o := proto.Offer{ID: id}

		if ns, err := s.core.st.GetNamespace(id); err == nil {
			o.Own, o.Already = !ns.IsRemote(), ns.IsRemote()
		} else {
			key := transport.NewIdentity()
			o.Key = key.Public()

			s.mu.Lock()
			if s.offered == nil || len(s.offered) >= maxOffered {
				s.offered = map[string]*transport.Identity{}
			}

			s.offered[id] = key
			s.mu.Unlock()
		}

		out = append(out, o)
	}

	return out, nil
}

// Adopt connects namespace ns at its address, with the key Offer made for
// it, which the namespace's machine has let in by now.
func (s *Server) Adopt(ns proto.Namespace) error {
	if ns.Remote == nil {
		return errors.New("the namespace has no address")
	}

	addr, err := transport.CleanAddr(ns.Remote.Addr)
	if err != nil {
		return err
	}

	if s.shareAddr(addr) {
		return errLocalNamespace
	}

	s.mu.Lock()
	key := s.offered[ns.ID]
	delete(s.offered, ns.ID)
	s.mu.Unlock()

	if key == nil {
		return errors.New("the namespace wasn't offered")
	}

	_, err = s.addRemote(proto.Namespace{ID: ns.ID, Name: ns.Name}, proto.Remote{Addr: addr, Host: ns.Remote.Host}, key)

	return err
}

// passOps is the requests a machine passes on along a path (see passOn).
var passOps = []string{
	proto.OpMachine, proto.OpNamespacesLetIn, proto.OpNamespacesOffer, proto.OpNamespacesAdopt,
	proto.OpServerUpgrade, proto.OpConfigList, proto.OpConfigSet,
	proto.OpServiceState, proto.OpServiceInstall,
}

// passOn passes request op on along its path, a.Via: to the machine of the
// namespace the path starts with, which this machine has connected, with the
// rest of the path. It returns that machine's answer as it came.
func (s *Server) passOn(op string, a proto.Args) (json.RawMessage, error) {
	if !slices.Contains(passOps, op) {
		return nil, errOutOfScope
	}

	if len(a.Via) > proto.MaxHops {
		return nil, errors.New("too far: a request is passed on at most " + strconv.Itoa(proto.MaxHops) + " times")
	}

	if a.Password != "" && len(a.Via) > 1 {
		return nil, errPasswordFar
	}

	r := s.remote(a.Via[0])
	if r == nil {
		return nil, errors.New("the namespace to go through isn't connected there")
	}

	defer s.asking(r)()

	c, err := r.await()
	if err != nil {
		return nil, err
	}

	a.Via = a.Via[1:]

	res, err := timedFor(passTimeout(op, len(a.Via)), func() (json.RawMessage, error) { return c.Raw(op, a) })

	return res, newer(err)
}

// ask makes request op of the machine at the end of path via — this one,
// with no path — and decodes its answer into out, when not nil.
func (s *Server) ask(via []string, op string, a proto.Args, out any) error {
	var raw json.RawMessage

	if len(via) > 0 {
		a.Via = via

		res, err := s.passOn(op, a)
		if err != nil {
			return err
		}

		raw = res
	} else {
		res, _, err := s.handlePass(op, a)
		if err != nil {
			return err
		}

		if raw, err = json.Marshal(res); err != nil {
			return err
		}
	}

	if out == nil || len(raw) == 0 {
		return nil
	}

	return json.Unmarshal(raw, out)
}

// handlePass carries out, on this machine, the requests a pass is made of,
// reporting ok=false for any other.
func (s *Server) handlePass(op string, a proto.Args) (res any, ok bool, err error) {
	switch op {
	case proto.OpMachine:
		res, err = s.Machine()
	case proto.OpNamespacesLetIn:
		res, err = s.LetIn(a.ID, a.Key, a.By)
	case proto.OpNamespacesOffer:
		res, err = s.Offer(a.IDs)
	case proto.OpNamespacesAdopt:
		err = s.Adopt(proto.Namespace{ID: a.ID, Name: a.Name, Remote: &proto.Remote{Addr: a.Addr, Host: a.Host}})
	case proto.OpNamespacesPass:
		res, err = s.Pass(proto.Pass{ID: a.ID, Name: a.Name, Host: a.Host, From: a.From, To: a.To})
	default:
		return nil, false, nil
	}

	return res, true, err
}

// errOwn is a namespace passed to the machine it lives on.
var errOwn = errors.New("the namespace is that machine's own")

// Pass has the machine at the end of path p.To connect namespace p.ID, which
// the one at the end of p.From has, connected or — when that is this machine
// — as its own, which it then shares: the first makes a key, the namespace's
// machine lets it in, and the first is told the address. already reports
// that it had the namespace connected.
func (s *Server) Pass(p proto.Pass) (already bool, err error) {
	var offers []proto.Offer

	if err := s.ask(p.To, proto.OpNamespacesOffer, proto.Args{IDs: []string{p.ID}}, &offers); err != nil {
		return false, err
	}

	switch {
	case len(offers) != 1 || offers[0].ID != p.ID:
		return false, errors.New("the machine didn't answer about the namespace")
	case offers[0].Own:
		return false, errOwn
	case offers[0].Already:
		return true, nil
	}

	if len(p.From) == 0 {
		if ns, err := s.core.st.GetNamespace(p.ID); err == nil && !ns.IsRemote() {
			if err := s.shareUp(p.ID); err != nil {
				return false, err
			}
		}
	}

	var addr string

	if err := s.ask(p.From, proto.OpNamespacesLetIn, proto.Args{ID: p.ID, Key: offers[0].Key}, &addr); err != nil {
		return false, err
	}

	return false, s.ask(p.To, proto.OpNamespacesAdopt, proto.Args{ID: p.ID, Name: p.Name, Host: p.Host, Addr: addr}, nil)
}
