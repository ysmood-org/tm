package server

import (
	"errors"
	"log"
	"reflect"
	"slices"
	"strings"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// A port this machine forwards to or from another (see ports.go) runs here,
// as a session of that machine's namespace, so the other machine would not
// know of it: this server tells that machine's which ports it forwards
// through the namespace (see proto.OpForwardsAnnounce), and that one lists
// them to its own clients, to be looked at there. A forward keeps the
// namespace connected meanwhile, so the other machine's list stays right.

// announced is what a machine that connected a namespace of this one said it
// forwards through it, on the rpc stream it said it on.
type announced struct {
	ns, name string
	list     []proto.Session
}

// errOnlyLooked refuses what is asked of a session another machine runs,
// which this machine only knows of.
func errOnlyLooked(s proto.Session) error {
	return errors.New("session " + s.Name + " runs on " + s.Peer + ", which forwards a port through this machine: " +
		"it can only be looked at here")
}

// selfName is what this machine is called beside another: what its default
// namespace is, which is named after it.
func (s *Server) selfName() string {
	if ns, err := s.core.st.DefaultNamespace(); err == nil {
		return ns.Name
	}

	return store.HostName()
}

// announce tells the server of remote namespace r, which c reaches, the ports
// this machine forwards through r when they changed since it was last told on
// c: told is what that was, which announce updates.
func (s *Server) announce(r *remote, c *client.Client, told *[]proto.Session) {
	forwards := s.forwards(r.id)
	list := make([]proto.Session, 0, len(forwards))

	for _, f := range forwards {
		list = append(list, proto.Session{
			ID: f.ID, Name: f.Name, Namespace: f.Namespace, PID: f.PID, ShellPID: f.ShellPID,
			CreatedAt: f.CreatedAt, RestartedAt: f.RestartedAt, Stopped: f.Stopped, Forward: f.Forward,
			Traffic: f.Traffic,
		})
	}

	if (*told == nil && len(list) == 0) || reflect.DeepEqual(*told, list) {
		return
	}

	_, err := timed(func() (any, error) { return nil, c.AnnounceForwards(r.id, s.selfName(), list) })
	if err != nil {
		var refused *proto.RemoteError
		if errors.As(err, &refused) && strings.HasPrefix(refused.Msg, "unknown request") {
			// A tm from before it could be told: it is told nothing.
			*told = list

			return
		}

		log.Printf("remote namespace %s: announce forwards: %v", r.id, err)

		return
	}

	*told = list
}

// kickAnnounce has each remote namespace's watch loop tell its server what
// this machine forwards through it, when that changed: sessions did.
func (s *Server) kickAnnounce() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, r := range s.remotes {
		select {
		case r.kick <- struct{}{}:
		default:
		}
	}
}

// linkForwards connects the namespaces this machine forwards ports through,
// so their machines are told of the forwards (see announce): at the start,
// when nothing else would.
func (s *Server) linkForwards() {
	list, err := s.core.Sessions(proto.AllNamespaces)
	if err != nil {
		return
	}

	for _, sess := range list {
		if sess.Forward != nil {
			s.remote(sess.Namespace)
		}
	}
}

// setAnnounced records what the machine on rpc stream c, which came in
// through namespace ns, said it forwards through it, as this machine sees it:
// the way flipped, that of its traffic too, and the machine named. Traffic alone
// is no news to subscribers: they would list the sessions again every time a
// port in use is announced.
func (s *Server) setAnnounced(c *proto.Conn, ns, name string, list []proto.Session) {
	seen := make([]proto.Session, 0, len(list))

	for _, f := range list {
		if f.Forward == nil {
			continue
		}

		fwd := *f.Forward
		fwd.Remote = !fwd.Remote
		f.Forward, f.Namespace, f.Peer, f.Home, f.Cwd = &fwd, ns, name, "", ""

		if f.Traffic != nil {
			f.Traffic = &proto.Traffic{Sent: f.Traffic.Received, Received: f.Traffic.Sent}
		}

		seen = append(seen, f)
	}

	s.mu.Lock()
	was := s.announced[c].list

	if len(seen) == 0 {
		delete(s.announced, c)
	} else {
		s.announced[c] = announced{ns: ns, name: name, list: seen}
	}
	s.mu.Unlock()

	if !slices.EqualFunc(was, seen, sameButTraffic) {
		s.broadcast(proto.Event{Kind: proto.EventSessions, NS: ns})
	}
}

// sameButTraffic reports whether a and b are the same but for what they carried.
func sameButTraffic(a, b proto.Session) bool {
	a.Traffic, b.Traffic = nil, nil

	return reflect.DeepEqual(a, b)
}

// dropAnnounced forgets what the machine on rpc stream c said, once the
// stream ended.
func (s *Server) dropAnnounced(c *proto.Conn) {
	s.mu.Lock()
	a, ok := s.announced[c]
	delete(s.announced, c)
	s.mu.Unlock()

	if ok {
		s.broadcast(proto.Event{Kind: proto.EventSessions, NS: a.ns})
	}
}

// announcedIn is the sessions other machines said forward a port through
// namespace ns, or through any for proto.AllNamespaces.
func (s *Server) announcedIn(ns string) []proto.Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []proto.Session

	for _, a := range s.announced {
		if ns == proto.AllNamespaces || a.ns == ns {
			out = append(out, a.list...)
		}
	}

	return out
}

// announcedSession is session id, when another machine said it runs it.
func (s *Server) announcedSession(id string) (proto.Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, a := range s.announced {
		for _, sess := range a.list {
			if sess.ID == id {
				return sess, true
			}
		}
	}

	return proto.Session{}, false
}
