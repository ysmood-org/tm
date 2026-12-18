package server

import (
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/transport"
)

// Importing namespaces: a machine that connected a namespace of this one
// can have this one share what it connected itself. Say w connected x, and x
// connected y and z: w asks x what it has connected (Beyond), and for each
// such namespace makes a key and asks x to have it let in (LetIn). x passes
// that on to y, over the connection y let x in on, and y adds the key to the
// machines it lets in and answers with its address — which w connects with
// from then on, as if it had been shown the address itself. x is in none of
// those connections: w reaches y and z while x is down.
//
// It gives w nothing it couldn't take: a machine let into a namespace has
// shells on the sharing machine, as its user, and w has one on x, which has
// one on y. Rotating a namespace's address cuts off every machine let in,
// those let in this way among them.

const (
	// connectWait is how long a namespace that is still connecting is waited
	// for before a request for its machine gives up.
	connectWait = 15 * time.Second
	// passedOnTimeout bounds a request that the machine asked passes on to
	// another: it may wait connectWait for that one, then remoteTimeout for
	// its answer.
	passedOnTimeout = connectWait + remoteTimeout + 5*time.Second
)

// await returns r's rpc client, waiting up to connectWait for a connection
// that is coming up — one that wasn't needed for a while is let go, and comes
// back on the next use.
func (r *remote) await() (*client.Client, error) {
	deadline := time.Now().Add(connectWait)

	for {
		r.mu.Lock()
		// With no state yet it is between two connections.
		c, connecting := r.c, r.state == "" || r.state == proto.StateConnecting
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
// a request this file makes: that is how such a tm refuses what it doesn't
// let a machine it shares with do.
var errTooOld = errors.New("tm there is too old for this: upgrade it")

// newer makes a refusal by an older tm of a request it doesn't know say so.
func newer(err error) error {
	var refused *proto.RemoteError
	if errors.As(err, &refused) && refused.Msg == errOutOfScope.Error() {
		return errTooOld
	}

	return err
}

// Beyond lists the namespaces this machine has connected from other machines,
// with how each is doing and without its address, which only LetIn gives out.
// It brings their connections up, for the LetIn that follows.
func (s *Server) Beyond() ([]proto.Namespace, error) {
	list, err := s.core.Namespaces()
	if err != nil {
		return nil, err
	}

	out := []proto.Namespace{}

	for _, ns := range list {
		if !ns.IsRemote() {
			continue
		}

		s.remote(ns.ID)

		ns.Remote = &proto.Remote{Host: ns.Remote.Host}
		ns.State = s.remoteState(ns.ID)
		out = append(out, ns)
	}

	return out, nil
}

// LetIn has the machine with public key peer let into namespace id for good,
// and returns the namespace's address. A namespace this machine shares lets
// it in; one it connected from another machine is asked to, by this one,
// which that machine let in.
func (s *Server) LetIn(id, peer string) (string, error) {
	if !transport.ValidPublic(peer) {
		return "", errors.New("not a machine's key")
	}

	if r := s.remote(id); r != nil {
		c, err := r.await()
		if err != nil {
			return "", err
		}

		return timed(func() (string, error) { return c.LetIn(id, peer) })
	}

	// Holding recordMu, a rotation can't save new keys between the look at
	// the namespace's share and the save below (see letIn).
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	s.mu.Lock()

	sh := s.shares[id]
	if sh == nil || sh.t == nil {
		s.mu.Unlock()

		return "", errors.New("the namespace isn't shared")
	}

	addr, known := sh.t.Addr(), slices.Contains(sh.sec.Clients, peer)
	if !known {
		sh.sec.Clients = append(slices.Clone(sh.sec.Clients), peer)
	}

	sec := *sh.sec
	s.mu.Unlock()

	if known {
		return addr, nil
	}

	if err := s.saveSecret(id, &sec); err != nil {
		return "", err
	}

	return addr, nil
}

// ImportNamespaces adds every namespace the machine of remote namespace id has
// connected, each with a key of its own that its machine lets in, and says how
// it went for each: connected, connected before, or why not — its machine
// can't be reached from there, say. Namespaces of this machine, which that one
// may have connected, are left out.
func (s *Server) ImportNamespaces(id string) ([]proto.Imported, error) {
	r := s.remote(id)
	if r == nil {
		return nil, errors.New("namespaces are imported from the machine of a connected one")
	}

	c, err := r.await()
	if err != nil {
		return nil, err
	}

	list, err := timed(c.Beyond)
	if err != nil {
		return nil, newer(err)
	}

	out := make([]proto.Imported, 0, len(list))

	for _, ns := range list {
		old, err := s.core.st.GetNamespace(ns.ID)
		if err == nil && !old.IsRemote() {
			continue
		}

		ns.State = ""
		out = append(out, proto.Imported{Namespace: ns, Already: err == nil})
	}

	var wg sync.WaitGroup

	for i := range out {
		if out[i].Already {
			continue
		}

		wg.Go(func() {
			if err := s.importNamespace(c, out[i].Namespace); err != nil {
				out[i].Error = newer(err).Error()
			}
		})
	}

	wg.Wait()

	return out, nil
}

// importNamespaces adds namespace ns, which the machine c reaches has connected:
// that machine has a new key of this one's let in, and this one connects with
// the address it answers.
func (s *Server) importNamespace(c *client.Client, ns proto.Namespace) error {
	key := transport.NewIdentity()

	addr, err := timedFor(passedOnTimeout, func() (string, error) { return c.LetIn(ns.ID, key.Public()) })
	if err != nil {
		return err
	}

	if addr, err = transport.CleanAddr(addr); err != nil {
		return err
	}

	if s.shareAddr(addr) {
		return errLocalNamespace
	}

	host := ""
	if ns.Remote != nil {
		host = ns.Remote.Host
	}

	_, err = s.addRemote(ns, addr, host, key)

	return err
}
