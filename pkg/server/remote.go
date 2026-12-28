package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood-org/tm/pkg/transport"
)

const (
	// remoteDialTimeout bounds one attempt to open a stream through a tunnel.
	remoteDialTimeout = 10 * time.Second
	// connectDialTimeout bounds reaching the namespace of an address /connect was
	// given: most that don't answer are used up, and never will.
	connectDialTimeout = 15 * time.Second
	// remoteTimeout bounds a request forwarded to a remote namespace, so an
	// unreachable one fails the request instead of hanging the menu.
	remoteTimeout = 10 * time.Second
	// remoteCheck is how often a connected remote namespace is checked on:
	// whether it is still needed, and, while a menu shows it, what it holds.
	remoteCheck = 15 * time.Second
	// maxBackoff caps the wait between attempts to reach a remote namespace, or
	// to bring a shared one's listener up.
	maxBackoff = 30 * time.Second
)

// remote is a namespace that lives on another machine's server, reached through
// one tailcat tunnel kept up for every local client: the local server relays
// their requests and streams, so a menu opens instantly and there is one list to
// read. The remote server sees this server as a caller scoped to the namespace.
type remote struct {
	id string
	// key is who the tunnel's streams say they are from: the namespace's server
	// let this machine in by it.
	key *transport.Identity

	mu  sync.Mutex
	ns  proto.Namespace
	tun *transport.Tunnel
	// over is the address tun goes to, of the two the namespace may have, and
	// balked when the one on the relays its machine has set last didn't answer.
	// next is a tunnel to the better of them, nextOver, that is up and to take
	// tun's place, ready saying so; probing is set while one is tried, and
	// switched once one took over, until the watch loop saw it (see relay.go).
	over     string
	balked   time.Time
	next     *transport.Tunnel
	nextOver string
	ready    chan struct{}
	probing  bool
	switched bool
	// state is what Namespace.State says (connecting, offline…), sessions the
	// last session list fetched, and c the rpc client while connected.
	state    string
	sessions []proto.Session
	c        *client.Client
	// drops counts the sessions taken off sessions as they ended here (see
	// drop), so a list fetched across one is known to be stale.
	drops int
	// running is set while the watch loop runs; attaches counts the streams
	// relayed through the tunnel; lastUse is when it was last needed.
	running  bool
	attaches int
	lastUse  time.Time
	// asks counts the requests under way to its server, which need the
	// connection they went out on for their answer.
	asks int
	// forwards counts, among those streams, the ones of forwarded ports (see
	// relayRemote).
	forwards int
	// spare is a stream dialed ahead of need, so the next attach or history
	// doesn't wait a round trip for its connection: it is taken by openRemote,
	// which has another dialed, and goes with the tunnel it was dialed through.
	// sparing is set while one is being dialed.
	spare   net.Conn
	sparing bool
	// gone is set once the address stopped working for good — the namespace was
	// unshared, or this machine removed from those let in — so nothing retries it
	// until /connect gives a new one, and once the namespace was dropped (see
	// close).
	gone bool

	closed chan struct{}
	// kick has the watch loop tell the namespace's server what this machine
	// forwards through it, which may have changed (see announce).
	kick chan struct{}
	// nudge has the watch loop try to connect at once, rather than once it has
	// waited since it last failed to (see Ping).
	nudge chan struct{}
	// link is how its machine is reached, and relay the relay to it, as last
	// measured (see measure); gauging is set while that is done in the background.
	link    proto.Link
	relay   string
	gauging bool
}

// remote returns the remote namespace id, starting its tunnel when it isn't up,
// or nil when id is no remote namespace.
func (s *Server) remote(id string) *remote {
	if id == "" || id == proto.AllNamespaces {
		return nil
	}

	s.mu.Lock()
	r := s.remotes[id]
	s.mu.Unlock()

	if r == nil {
		if r = s.register(id); r == nil {
			return nil
		}
	}

	s.use(r)

	return r
}

// following is remote namespace id when it is followed already, whether or not it
// is connected, or nil: for what isn't worth connecting it.
func (s *Server) following(id string) *remote {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.remotes[id]
}

// register starts following remote namespace id, returning nil when id is no
// remote namespace — or no longer one.
func (s *Server) register(id string) *remote {
	ns, err := s.core.st.GetNamespace(id)
	if err != nil || !ns.IsRemote() {
		return nil
	}

	key := s.remoteKey(id)

	s.mu.Lock()

	r := s.remotes[id]
	if r == nil {
		r = &remote{
			id: id, key: key, ns: ns, closed: make(chan struct{}),
			kick: make(chan struct{}, 1), ready: make(chan struct{}, 1), nudge: make(chan struct{}, 1),
		}
		s.remotes[id] = r
	}
	s.mu.Unlock()

	// A drop deletes the record before it forgets the remote, so one that
	// forgot before r was registered has deleted it by now.
	if _, err := s.core.st.GetNamespace(id); err != nil {
		s.mu.Lock()
		if s.remotes[id] == r {
			delete(s.remotes, id)
		}
		s.mu.Unlock()

		r.close()

		return nil
	}

	return r
}

// use notes that r is needed now, starting its watch loop when it isn't
// running.
func (s *Server) use(r *remote) {
	r.mu.Lock()
	r.lastUse = time.Now()
	start := !r.running && !r.gone

	if start {
		r.running = true
		if r.state == "" || r.state == proto.StateIdle {
			r.state = proto.StateConnecting
		}
	}
	r.mu.Unlock()

	if start {
		go s.watchRemote(r)
	}

	s.spare(r)
}

// watch notes that the menu of the client on rpc stream c shows namespace ns
// — proto.AllNamespaces for every one, "" for no menu. A namespace of another
// machine stays connected while a menu shows it; the one it showed before is
// needed no more, from now.
func (s *Server) watch(c *proto.Conn, ns string) {
	s.mu.Lock()
	before := s.views[c]

	if ns == "" {
		delete(s.views, c)
	} else {
		s.views[c] = ns
	}
	s.mu.Unlock()

	if before != ns {
		s.unshown(before)
	}
}

// shown reports whether a menu shows remote namespace id: that one itself
// when only is set, otherwise among every namespace too, in the "*" view.
func (s *Server) shown(id string, only bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, ns := range s.views {
		if ns == id || (ns == proto.AllNamespaces && !only) {
			return true
		}
	}

	return false
}

// unshown is told that a menu no longer shows namespace ns, or every one for
// proto.AllNamespaces: the namespaces of other machines among them count as
// used until now, so they stay connected for idleAfter from here. The stream
// dialed ahead stays too — the menu may have closed to attach with it — but
// no other is dialed in its place (see spare).
func (s *Server) unshown(ns string) {
	if ns == "" {
		return
	}

	s.mu.Lock()

	var left []*remote

	for id, r := range s.remotes {
		if ns == id || ns == proto.AllNamespaces {
			left = append(left, r)
		}
	}
	s.mu.Unlock()

	for _, r := range left {
		r.mu.Lock()
		r.lastUse = time.Now()
		r.mu.Unlock()
	}
}

// spare has a stream dialed ahead for remote namespace r (see dialAhead),
// while a menu shows that namespace: its next attach is what the stream is
// for. Not in the "*" view, which would keep one open to every namespace.
func (s *Server) spare(r *remote) {
	if s.shown(r.id, true) {
		r.dialAhead()
	}
}

// dialAhead has a spare stream dialed, when the namespace is connected and has
// none: the tunnel is up then, so the dial is one round trip and nothing more.
func (r *remote) dialAhead() {
	r.mu.Lock()
	tun := r.tun
	start := r.c != nil && tun != nil && r.spare == nil && !r.sparing && !r.gone

	if start {
		r.sparing = true
	}
	r.mu.Unlock()

	if !start {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteDialTimeout)
		nc, err := tun.Dial(ctx)

		cancel()

		r.mu.Lock()
		r.sparing = false

		// Only for the tunnel it was dialed through, while that one is still
		// connected: a stream of another's is dead.
		if err == nil && r.tun == tun && r.c != nil && r.spare == nil {
			r.spare, nc = nc, nil
		}
		r.mu.Unlock()

		if nc != nil {
			_ = nc.Close()
		}
	}()
}

// takeSpare returns the stream dialed ahead, or nil when there is none.
func (r *remote) takeSpare() net.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()

	nc := r.spare
	r.spare = nil

	return nc
}

// dropSpare closes the stream dialed ahead, if any: it can't be trusted to
// reach the remote server any more.
func (r *remote) dropSpare() {
	if nc := r.takeSpare(); nc != nil {
		_ = nc.Close()
	}
}

// closeTunnel shuts the tunnel down, and with it the stream dialed ahead
// through it. The caller holds r.mu.
func (r *remote) closeTunnel() {
	if r.spare != nil {
		_ = r.spare.Close()
		r.spare = nil
	}

	if r.tun != nil {
		_ = r.tun.Close()
		r.tun = nil
	}

	if r.next != nil {
		_ = r.next.Close()
		r.next = nil
	}
}

// dialWith opens a stream to the remote server. tailcat's client registers
// with the server only on first use, so after the remote server restarts its
// dials go unanswered: a failed dial pings to register again, and if that fails
// too, the tunnel is rebuilt — to the namespace's other address, when it has two
// (see abandon). One that was never up, through relays the namespace's machine
// has set, is given up sooner: there is the other address to try.
func (r *remote) dialWith(opt transport.Options) (net.Conn, error) {
	tun, err := r.tunnel(opt)
	if err != nil {
		return nil, err
	}

	if r.unproven(tun) {
		nc, err := dialWithin(tun, relayDialTimeout)
		if err == nil {
			return nc, nil
		}

		r.abandon(tun)

		if tun, err = r.tunnel(opt); err != nil {
			return nil, err
		}
	}

	nc, err := dialWithin(tun, remoteDialTimeout)
	if err == nil {
		return nc, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), remoteDialTimeout)
	perr := tun.Ping(ctx)

	cancel()

	if perr == nil {
		if nc, err = dialWithin(tun, remoteDialTimeout); err == nil {
			return nc, nil
		}
	}

	r.abandon(tun)

	if tun, err = r.tunnel(opt); err != nil {
		return nil, err
	}

	return dialWithin(tun, remoteDialTimeout)
}

// dialWithin opens a stream through tun, giving up after d.
func dialWithin(tun *transport.Tunnel, d time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()

	return tun.Dial(ctx)
}

// tunnel returns the remote's tunnel, making one when there is none — but not
// for a dropped namespace, whose tunnel nothing would close.
func (r *remote) tunnel(opt transport.Options) (*transport.Tunnel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	select {
	case <-r.closed:
		return nil, errRemoteDropped
	default:
	}

	if r.tun == nil {
		opt.Identity = r.key
		r.over = r.aim()
		r.tun = transport.NewTunnel(r.over, opt)
	}

	return r.tun, nil
}

// errRemoteDropped is what reaching a remote namespace that was dropped meanwhile
// fails with.
var errRemoteDropped = errors.New("the namespace was dropped")

// remoteKey is the key this machine proves who it is to remote namespace id
// with, read from the namespace's secret file — or made and saved there. Each
// remote namespace has its own, so the machines sharing them can't tell they
// are one.
func (s *Server) remoteKey(id string) *transport.Identity {
	data, err := s.core.st.Secret(id)
	if err == nil && data != nil {
		var key transport.Identity
		if err = json.Unmarshal(data, &key); err == nil {
			return &key
		}
	}

	if err != nil {
		log.Printf("remote namespace %s: read its key: %v: making a new one", id, err)
	}

	key := transport.NewIdentity()
	s.saveRemoteKey(id, key)

	return key
}

func (s *Server) saveRemoteKey(id string, key *transport.Identity) {
	data, err := json.Marshal(key)
	if err == nil {
		err = s.core.st.SaveSecret(id, data)
	}

	if err != nil {
		log.Printf("remote namespace %s: save its key: %v", id, err)
	}
}

// keyFor is the key to connect to the namespace at addr with: the one used
// before when it is connected already — the namespace may have let it in —
// otherwise a new one.
func (s *Server) keyFor(addr string) *transport.Identity {
	list, err := s.core.st.ListNamespaces()
	if err == nil {
		for _, ns := range list {
			if ns.IsRemote() && ns.Remote.Addr == addr {
				return s.remoteKey(ns.ID)
			}
		}
	}

	return transport.NewIdentity()
}

// watchRemote keeps remote namespace r connected while it is needed: it opens
// an rpc stream through the tunnel, keeps the session list cached from the
// remote server's events, and marks the namespace offline — retrying with
// backoff — when it can't be reached, or ends the connection as it begins.
func (s *Server) watchRemote(r *remote) {
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	backoff := time.Second

	for !s.isStopping() {
		c, err := client.Connect(func() (net.Conn, error) { return r.dialWith(s.topt) })
		if notLetIn(err) {
			// Trying again could only take the next machine's turn.
			s.remoteBye(r, proto.ByeNotLetIn)

			return
		}

		if err != nil {
			s.setRemoteState(r, proto.StateOffline)

			if !s.wait(r, backoff) {
				return
			}

			backoff = min(2*backoff, maxBackoff)

			continue
		}

		began := time.Now()

		if s.serveRemote(r, c) {
			return
		}

		// It moved to another tunnel, which is up, or was lost: it may be back
		// at once.
		if r.tookOver() || time.Since(began) >= lasted {
			backoff = time.Second

			continue
		}

		// A server that is stopping still takes connections, only to say so:
		// asked again and again it would have no time to stop.
		if !s.wait(r, backoff) {
			return
		}

		backoff = min(2*backoff, maxBackoff)
	}
}

// serveRemote has requests about remote namespace r go through c, a new
// connection to its server, for as long as that lasts, and reports whether
// there is no reason for another (see followRemote).
func (s *Server) serveRemote(r *remote, c *client.Client) (stop bool) {
	r.mu.Lock()
	r.c = c
	r.mu.Unlock()

	s.spare(r)

	stop = s.followRemote(r, c)

	r.mu.Lock()
	r.c = nil
	r.mu.Unlock()

	// The connection was lost, or is being let go: a stream dialed while it was
	// up may be as dead.
	r.dropSpare()

	_ = c.Close()

	return stop
}

// lasted is how long a connection to a remote namespace's server is up for
// having been one: one that ended sooner is a failed attempt.
const lasted = time.Second

// followRemote follows a connected remote namespace until the connection is
// lost (false: reconnect) or there is no reason to go on (true): the address
// stopped working, the namespace was dropped, the server is stopping, or
// nothing has needed it for a while.
func (s *Server) followRemote(r *remote, c *client.Client) (stop bool) {
	events := c.Events()

	if err := s.refreshRemote(r, c); err != nil {
		return s.cutShort(r, err)
	}

	// What the namespace's server was told on c, which knows nothing yet.
	var told []proto.Session

	s.announce(r, c, &told)
	r.gauge()

	tick := time.NewTicker(s.checkEvery)
	defer tick.Stop()

	for {
		select {
		case <-r.kick:
			s.announce(r, c, &told)
		case <-r.ready:
			if r.takeOver(c) {
				return false
			}
		case ev := <-events:
			if ev.Kind == proto.EventBye {
				return s.remoteBye(r, ev.Reason)
			}

			// An older tm there says what changes in its other namespaces too.
			if !about(ev, r.id) {
				continue
			}

			if err := s.refreshRemote(r, c); err != nil {
				return s.cutShort(r, err)
			}
		case <-tick.C:
			if over, stop := s.checkRemote(r, c, &told); over {
				return stop
			}
		case <-r.closed:
			return true
		case <-s.stopped:
			return true
		}
	}
}

// checkRemote looks at a connected remote namespace every now and then: what its
// server is to be told, whether it is still needed, and still there, and
// whether there is a better way to it. over reports that the connection is, with
// stop as followRemote returns it.
func (s *Server) checkRemote(r *remote, c *client.Client, told *[]proto.Session) (over, stop bool) {
	s.announce(r, c, told)

	if s.idle(r) {
		s.setRemoteState(r, proto.StateIdle)

		// The client first: one that lost its stream to the tunnel closing would
		// dial again, through a tunnel made anew, which nothing would close.
		_ = c.Close()

		r.mu.Lock()
		r.closeTunnel()
		r.mu.Unlock()

		return true, true
	}

	// What it holds is asked only for a menu to show: a change comes as an event
	// anyway. For one no menu shows, the stream's own keep-alive says whether it
	// is still there.
	if s.shown(r.id, false) {
		if err := s.refreshRemote(r, c); err != nil {
			return true, s.cutShort(r, err)
		}
	} else if !c.Alive() {
		return true, false
	}

	s.seekBetter(r)
	r.gauge()

	return false, false
}

// notLetIn reports whether err is a shared namespace's server refusing this
// machine, as one it hasn't let in.
func notLetIn(err error) bool {
	var bye *proto.ByeError

	return errors.As(err, &bye) && bye.Reason == proto.ByeNotLetIn
}

// remoteBye handles the remote server closing the stream on purpose. An address
// that is no longer shared will never work again, nor will one that didn't let
// this machine in, or that it was removed from; a stopped server may come back.
func (s *Server) remoteBye(r *remote, reason string) (stop bool) {
	if reason == proto.ByeStopping {
		s.setRemoteState(r, proto.StateOffline+": its server stopped")

		return false
	}

	r.mu.Lock()
	r.gone = true
	r.mu.Unlock()

	s.setRemoteState(r, proto.StateOffline+": "+reason)

	return true
}

// cutShort reports whether there is no reason for another connection to r's server
// after a request on this one failed with err: the server may have closed it on
// purpose just then, which is as final as when it does between two requests (see
// remoteBye).
func (s *Server) cutShort(r *remote, err error) (stop bool) {
	var bye *proto.ByeError
	if errors.As(err, &bye) && bye.Reason != proto.ByeRestarting {
		return s.remoteBye(r, bye.Reason)
	}

	return false
}

// idle reports whether nothing has needed r for idleAfter: no menu shows it,
// no terminal is attached through it, no request was about it, and no port is
// forwarded through it, which its machine is to be told of (see announce).
func (s *Server) idle(r *remote) bool {
	if s.shown(r.id, false) || len(s.forwards(r.id)) > 0 {
		return false
	}

	s.mu.Lock()
	idleAfter := s.idleAfter
	s.mu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.attaches == 0 && r.asks == 0 && time.Since(r.lastUse) > idleAfter
}

// asking notes that a request is being made of remote namespace r's server,
// until the function it returns is called: its connection is neither let go nor
// changed for another meanwhile.
func (s *Server) asking(r *remote) (done func()) {
	r.mu.Lock()
	r.asks++
	r.mu.Unlock()

	return func() {
		r.mu.Lock()
		r.asks--
		r.lastUse = time.Now()
		r.mu.Unlock()
	}
}

// wait sleeps for d, or until r is to be tried at once, reporting false if r was
// dropped or the server is stopping meanwhile.
func (s *Server) wait(r *remote, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-r.nudge:
		return true
	case <-r.closed:
		return false
	case <-s.stopped:
		return false
	}
}

// refreshRemote refetches the remote namespace's sessions — and, at the same
// time, its name and host, and where it is reached, which can change there —
// and tells local subscribers what changed.
func (s *Server) refreshRemote(r *remote, c *client.Client) error {
	type answer struct {
		list []proto.Namespace
		err  error
	}

	named := make(chan answer, 1)

	go func() {
		list, err := timed(func() ([]proto.Namespace, error) { return c.NamespacesAs(s.selfName()) })
		named <- answer{list, err}
	}()

	changed, err := r.fetchSessions(func() ([]proto.Session, error) {
		return timed(func() ([]proto.Session, error) { return c.Sessions(r.id) })
	})
	if err != nil {
		log.Printf("remote namespace %s: list sessions: %v", r.id, err)
		s.setRemoteState(r, proto.StateOffline)

		return err
	}

	if ns := <-named; ns.err == nil && len(ns.list) == 1 && ns.list[0].ID == r.id {
		s.syncRemote(r, ns.list[0].Name, c.Host(), ns.list[0].Reach)
	}

	s.setRemoteState(r, "")

	if changed {
		s.broadcast(proto.Event{Kind: proto.EventSessions, NS: r.id})
	}

	return nil
}

// fetchSessions keeps the session list fetch returns as r's, fetching again
// when a session was dropped while it was on its way: a list the remote server
// made before the session ended would put it back. It reports whether the list
// is another than r had.
func (r *remote) fetchSessions(fetch func() ([]proto.Session, error)) (changed bool, err error) {
	for {
		r.mu.Lock()
		drops := r.drops
		r.mu.Unlock()

		sessions, err := fetch()
		if err != nil {
			return false, err
		}

		r.mu.Lock()

		fresh := r.drops == drops
		if fresh {
			changed = !slices.EqualFunc(r.sessions, sessions, sameSession)
			r.sessions = sessions
		}
		r.mu.Unlock()

		if fresh {
			return changed, nil
		}
	}
}

func sameSession(a, b proto.Session) bool { return reflect.DeepEqual(a, b) }

// drop takes session id, which ended, off r's list.
func (r *remote) drop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.sessions = slices.DeleteFunc(slices.Clone(r.sessions), func(sess proto.Session) bool { return sess.ID == id })
	r.drops++
}

// dropRemoteSession takes session id, which ended, off r's list at once and
// tells subscribers. The list is otherwise refreshed only once the remote
// server's event about it has come back through the tunnel, by when the menu
// has long reopened on the old one.
func (s *Server) dropRemoteSession(r *remote, id string) {
	r.drop(id)
	s.broadcast(proto.Event{Kind: proto.EventSessions, NS: r.id})
}

// remoteSessions is the sessions of every connected remote namespace, for the
// "*" view. It brings up those that aren't connected: their sessions join the
// view as each connects, which an event says. One that is offline adds none.
func (s *Server) remoteSessions() []proto.Session {
	list, err := s.core.st.ListNamespaces()
	if err != nil {
		return nil
	}

	var out []proto.Session

	for _, ns := range list {
		if !ns.IsRemote() {
			continue
		}

		r := s.remote(ns.ID)
		if r == nil {
			continue
		}

		r.mu.Lock()
		if r.state == "" {
			out = append(out, r.sessions...)
		}
		r.mu.Unlock()
	}

	return out
}

// syncRemote records a remote namespace's name and host, and the addresses it
// is reached at, as its server now reports them, "" and nil for what it doesn't
// — unless it was dropped meanwhile, which saving would undo.
func (s *Server) syncRemote(r *remote, name, host string, reach *proto.Reach) {
	// A drop forgets r holding recordMu: either it is still known here, or
	// its record is gone and must stay gone.
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	s.mu.Lock()
	known := s.remotes[r.id] == r
	s.mu.Unlock()

	if !known {
		return
	}

	r.mu.Lock()
	at := *r.ns.Remote // a new one: copies of r.ns share the old

	if host != "" {
		at.Host = host
	}

	at = follow(at, reach)

	if at.RelayAddr != r.ns.Remote.RelayAddr {
		r.balked = time.Time{} // which was another's
	}

	changed := r.ns.Name != name || *r.ns.Remote != at

	if changed {
		r.ns.Name, r.ns.Remote = name, &at
	}

	ns := r.ns
	r.mu.Unlock()

	s.seekBetter(r)

	if !changed {
		return
	}

	if err := s.core.st.SaveNamespace(ns); err != nil {
		log.Printf("save remote namespace %s: %v", ns.ID, err)
	}

	s.broadcast(proto.Event{Kind: proto.EventNamespaces, NS: r.id})
}

// follow is at with the addresses its server says it is reached at, nil for a
// server that doesn't say.
func follow(at proto.Remote, reach *proto.Reach) proto.Remote {
	if reach != nil {
		at.Addr, at.RelayAddr = cmp.Or(reach.Addr, at.Addr), reach.RelayAddr
		at.Relay = transport.Printable(reach.Relay)
	}

	return at
}

// setRemoteState records r's state, telling subscribers — and the log — when
// it changed.
func (s *Server) setRemoteState(r *remote, state string) {
	r.mu.Lock()
	changed := r.state != state
	r.state = state
	r.mu.Unlock()

	if changed {
		log.Printf("remote namespace %s: %s", r.id, cmp.Or(state, "connected"))
		s.broadcast(proto.Event{Kind: proto.EventNamespaces, NS: r.id})
	}
}

// remoteState is what Namespace.State says of remote namespace id.
func (s *Server) remoteState(id string) string {
	s.mu.Lock()
	r := s.remotes[id]
	s.mu.Unlock()

	if r == nil {
		return proto.StateIdle
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.state
}

// remoteCount is how many sessions remote namespace id runs, when it is
// connected; 0 when it isn't, which it is not brought up to tell.
func (s *Server) remoteCount(id string) int {
	s.mu.Lock()
	r := s.remotes[id]
	s.mu.Unlock()

	if r == nil {
		return 0
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.c == nil {
		return 0
	}

	return proto.CountRunning(r.sessions)
}

// timed runs a request forwarded to a remote namespace, giving up after
// remoteTimeout.
func timed[T any](fn func() (T, error)) (T, error) { return timedFor(remoteTimeout, fn) }

// timedFor runs a request to another machine's server, giving up after d.
func timedFor[T any](d time.Duration, fn func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}

	done := make(chan result, 1)

	go func() {
		v, err := fn()
		done <- result{v, err}
	}()

	select {
	case res := <-done:
		return res.v, res.err
	case <-time.After(d):
		var zero T

		return zero, errors.New("the namespace's server did not answer")
	}
}

// client returns r's rpc client, or an error naming why there is none.
func (r *remote) client() (*client.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.c == nil {
		if r.state == "" || r.state == proto.StateConnecting || r.state == proto.StateIdle {
			return nil, errors.New("namespace " + r.ns.Name + " is connecting")
		}

		return nil, errors.New("namespace " + r.ns.Name + " is " + r.state)
	}

	return r.c, nil
}

// close stops r's watch loop and tunnel for good, for a namespace being
// dropped.
func (r *remote) close() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.gone = true

	select {
	case <-r.closed:
	default:
		close(r.closed)
	}

	r.closeTunnel()
}

// Connect adds the namespace shared at addr, as a remote namespace: it reaches
// the namespace's server, which lets this machine in, and learns the namespace's
// id, name and host, and the address to reach it at from then on, which it
// remembers (0600, like every file holding one). addr itself is of no more use:
// it was for this once (see share.go), but on an older tm, which says no other.
func (s *Server) Connect(addr string) (proto.Namespace, error) {
	addr, err := transport.CleanAddr(addr)
	if err != nil {
		return proto.Namespace{}, err
	}

	// Checked before dialing, which would let this machine into its own
	// namespace — and spend the turn of the machine the address is for.
	if s.shareAddr(addr) {
		return proto.Namespace{}, errLocalNamespace
	}

	key := s.keyFor(addr)
	probe := &remote{key: key, ns: proto.Namespace{Remote: &proto.Remote{Addr: addr}}, closed: make(chan struct{})}

	c, err := client.Connect(func() (net.Conn, error) {
		tun, err := probe.tunnel(s.topt)
		if err != nil {
			return nil, err
		}

		return dialWithin(tun, connectDialTimeout)
	})
	if notLetIn(err) {
		probe.close()

		return proto.Namespace{}, errors.New("the namespace's machine didn't let this one in: " + showAnother)
	}

	if err != nil {
		probe.close()

		return proto.Namespace{}, errors.New("can't reach the namespace: " + err.Error() + " (" + showAnother + ")")
	}

	list, err := timed(func() ([]proto.Namespace, error) { return c.NamespacesAs(s.selfName()) })
	host := c.Host()

	_ = c.Close()

	probe.close()

	if err != nil {
		return proto.Namespace{}, err
	}

	if len(list) != 1 {
		return proto.Namespace{}, errors.New("the address names no single namespace")
	}

	return s.addRemote(list[0], follow(proto.Remote{Addr: addr, Host: host}, list[0].Reach), key)
}

// showAnother is what to do about an address that lets this machine in no more.
const showAnother = "an address lets in one machine, within 3 minutes of being shown: " +
	"/share-namespace there shows another"

// addRemote records the remote namespace ns, reached with key where at says.
func (s *Server) addRemote(ns proto.Namespace, at proto.Remote, key *transport.Identity) (proto.Namespace, error) {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()

	if old, err := s.core.st.GetNamespace(ns.ID); err == nil && !old.IsRemote() {
		return proto.Namespace{}, errLocalNamespace
	}

	rec := store.Namespace{
		ID: ns.ID, Name: ns.Name, CreatedAt: time.Now(),
		Remote: &at,
	}

	if err := s.core.st.SaveNamespace(rec); err != nil {
		return proto.Namespace{}, err
	}

	s.saveRemoteKey(ns.ID, key)

	// A namespace connected again — say, once this machine was removed — starts over.
	s.forgetRemote(ns.ID)
	s.remote(ns.ID)
	s.broadcast(proto.Event{Kind: proto.EventNamespaces})

	return rec, nil
}

// errLocalNamespace is an address /connect was given of a namespace of this
// machine.
var errLocalNamespace = errors.New("this is a local namespace")

// forgetRemote stops following remote namespace id.
func (s *Server) forgetRemote(id string) {
	s.mu.Lock()
	r := s.remotes[id]
	delete(s.remotes, id)
	s.mu.Unlock()

	if r != nil {
		r.close()
	}
}

// closeRemotes stops following every remote namespace, for a server that is
// stopping.
func (s *Server) closeRemotes() {
	s.mu.Lock()

	remotes := make([]*remote, 0, len(s.remotes))
	for _, r := range s.remotes {
		remotes = append(remotes, r)
	}
	s.mu.Unlock()

	for _, r := range remotes {
		r.close()
	}
}
