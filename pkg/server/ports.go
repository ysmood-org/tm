package server

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/proto"
)

// A forwarded port (/forward-port) is a session of this machine that runs
// `tm __proxy` in place of a shell (see proto.Session.Forward). It belongs to
// the namespace of the machine it forwards to or from, one connected from
// another machine, and is listed among that namespace's sessions, which are
// otherwise all that machine's: so the requests and streams about a session
// of such a namespace are this server's to answer when the session is one
// it has, and the other machine's when it isn't (see isLocalSession).
//
// The session's program opens the port's streams through this server, which
// relays them to the namespace's; that server is the port's other end (see
// forward.Far).

// serveForward serves a forward stream (see proto.KindForward). One from this
// machine is relayed to the server of the namespace it names; one that came
// in through a shared namespace has reached its other end, which is here.
//
// A caller that came in through a shared namespace reaches what this machine
// reaches, and listens where its user may: that is no more than the shells of
// the namespace give it.
func (s *Server) serveForward(c *proto.Conn, scope string) {
	mt, payload, err := c.Read()
	if err != nil {
		return
	}

	var req proto.ForwardReq
	if mt != proto.MsgForward || json.Unmarshal(payload, &req) != nil {
		_ = c.WriteString(proto.MsgError, "expected a forward request")

		return
	}

	if scope != "" {
		s.far.Serve(c, req)

		return
	}

	r := s.remote(req.NS)
	if r == nil {
		_ = c.WriteString(proto.MsgError, errNotRemote.Error())

		return
	}

	s.relayRemote(c, r, proto.KindForward, proto.MsgForward, payload)
}

// errNotRemote refuses a port forwarded to a namespace of this machine, or
// to one that is gone.
var errNotRemote = errors.New("ports are forwarded to a namespace of another machine, which this isn't")

// relayError is what a caller is told when a stream of the given kind
// couldn't be opened to remote namespace r's server, which failed with err.
// A server that doesn't know the kind runs a tm from before it had it.
func relayError(r *remote, kind string, err error) string {
	var refused *proto.RemoteError
	if errors.As(err, &refused) && strings.HasPrefix(refused.Msg, "unknown stream kind") {
		r.mu.Lock()

		host := r.ns.Name
		if r.ns.Remote != nil && r.ns.Remote.Host != "" {
			host = r.ns.Remote.Host
		}
		r.mu.Unlock()

		return host + " runs a tm too old for this (" + kind + "): upgrade it there"
	}

	return err.Error()
}

// isLocalSession reports whether session id is one this machine runs.
func (s *Server) isLocalSession(id string) bool {
	if id == "" {
		return false
	}

	_, err := s.core.st.GetSession(id)

	return err == nil
}

// forwards is the sessions of this machine that forward a port to or from
// the machine of remote namespace ns.
func (s *Server) forwards(ns string) []proto.Session {
	list, err := s.core.Sessions(ns)
	if err != nil {
		return nil
	}

	return s.markIncompatible(list)
}

// homeForwards is every session of this machine that forwards a port, when ns is
// its default namespace, and none for any other. Each is a session of the
// namespace it goes through, that of the other machine; but it runs here, and
// what it says it forwards names this machine by its default namespace, so it
// is listed there too: at both of the ends it names, on either machine.
func (s *Server) homeForwards(ns string) []proto.Session {
	if def, err := s.core.st.DefaultNamespace(); err != nil || def.ID != ns {
		return nil
	}

	return slices.DeleteFunc(s.forwards(proto.AllNamespaces), func(sess proto.Session) bool {
		return sess.Forward == nil || sess.Namespace == ns
	})
}

// checkForward checks a request for a session that forwards a port, and
// completes it: the namespace is one of another machine, and the session
// starts in the home directory, with nothing of the caller's shell.
func (s *Server) checkForward(req *proto.CreateSession) error {
	if ns, err := s.core.st.GetNamespace(req.NS); err != nil || !ns.IsRemote() {
		return errNotRemote
	}

	f, err := forward.Check(*req.Forward)
	if err != nil {
		return err
	}

	home, _ := os.UserHomeDir()

	req.Forward, req.Cwd, req.Shell = &f, home, ""

	return nil
}

// endForwards ends the sessions that forward a port to or from the machine
// of remote namespace ns, which is being dropped: there is nothing left for
// them to forward to.
func (s *Server) endForwards(ns string) {
	list, err := s.core.st.ListByNamespace(ns)
	if err != nil {
		return
	}

	for _, sess := range list {
		if err := s.core.KillSession(ns, sess.ID); err != nil {
			log.Printf("drop namespace %s: end forwarded port %s: %v", ns, sess.ID, err)
		}
	}

	s.mu.Lock()
	r := s.remotes[ns]
	s.mu.Unlock()

	if r == nil {
		return
	}

	// Their streams end once the other machine let go of what it held for
	// them (see relayRemote), which the tunnel must stay up for.
	for deadline := time.Now().Add(2 * byeGrace); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		open := r.forwards
		r.mu.Unlock()

		if open == 0 {
			return
		}
	}
}
