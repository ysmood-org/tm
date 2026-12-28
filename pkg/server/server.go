package server

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/lock"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood-org/tm/pkg/transport"
	"github.com/ysmood-org/tm/pkg/upgrade"
)

// Server is the `tm server` process: one per home, owning every session's
// record and worker. Clients reach it over its socket; it serves each stream —
// rpc, attach, history — with the same handlers whatever carried it.
type Server struct {
	core    *Core
	paths   config.Paths
	ln      net.Listener
	started time.Time
	// access finds out what this machine lets the server reach (see accessOf).
	access func() proto.Access

	mu sync.Mutex
	// streams is every open client stream, so stopping can say Bye on each.
	streams map[*proto.Conn]struct{}
	// subs is the rpc streams that subscribed to events, each with the scope it
	// came in through, and views the namespace the menu of the client on an rpc
	// stream shows (see watch).
	subs  map[*proto.Conn]string
	views map[*proto.Conn]string
	// workers is the control connection to each session's worker, by id.
	workers map[string]*proto.Conn
	// incompatible is the sessions whose worker speaks another worker protocol.
	incompatible map[string]bool
	// shares is the tailcat listener of each shared namespace, by id (see
	// share.go), and topt how tailcat is set up.
	shares map[string]*share
	topt   transport.Options
	// secretMu orders what is written to the secret files of shared namespaces
	// (see saveShare). It is taken before mu.
	secretMu sync.Mutex
	// settings is what is set about this machine's tm, and configMu has one
	// setting set at a time (see config.go).
	settings settings.Values
	configMu sync.Mutex
	// relayGrace is how long a listener on relays that are no longer the ones
	// set is kept for the machines connected through it to move (see relay.go):
	// relayGrace, but tests can't wait that long.
	relayGrace time.Duration
	// window is how long an address that is shown lets a machine in, and
	// inviteGrace how long it has a listener after that (see share.go):
	// letInWindow and inviteGrace, but tests can't wait that long.
	window      time.Duration
	inviteGrace time.Duration
	// idleAfter is how long a namespace of another machine stays connected
	// with nothing needing it, which is a setting, guarded by mu, and checkEvery
	// how often that is looked at: remoteCheck, but tests can't wait that long.
	idleAfter  time.Duration
	checkEvery time.Duration
	// remotes is each remote namespace being followed, by id (see remote.go).
	remotes map[string]*remote
	// announced is what the machines that connected namespaces of this one
	// said they forward through them, by the rpc stream they said it on (see
	// announce.go).
	announced map[*proto.Conn]announced
	// offered is the keys this machine made for namespaces another would
	// have it connect, by namespace id, until it is told their addresses
	// (see pass.go).
	offered map[string]*transport.Identity
	// far is this machine's end of the ports forwarded to and from the
	// machines that connected its namespaces (see ports.go).
	far *forward.Far
	// terms is the terminals attached to each local session and the tms
	// running inside it, by session id (see terms.go). innerMu keeps the news
	// of those tms reaching each terminal in the order it happened.
	terms    map[string]*terms
	innerMu  sync.Mutex
	stopping bool
	// restarting is set when the server stops to restart (see Restart).
	restarting bool
	stopped    chan struct{}

	// recordMu serializes the requests that check-then-write a record (names
	// must stay unique), which clients may send at the same time.
	recordMu sync.Mutex

	// upgrader installs tm's latest release over this server's binary, nil
	// when it can't (see upgrade.go). upgradeMu has one upgrade run at a time,
	// and upgraded is what the one that installed a release came to, until the
	// server restarts from it.
	upgrader  Upgrader
	upgradeMu sync.Mutex
	upgraded  *proto.Upgraded

	// service describes this home's login service, nil when it has none (see
	// service.go), and serviceMu has it installed once at a time.
	service   func() (LoginService, error)
	serviceMu sync.Mutex
}

// Run is `tm server`: it serves home p until asked to stop, starting session
// workers from exe. If another server already holds p's lock it returns nil at
// once, so a client may start servers freely and dial whichever answers.
func Run(p config.Paths, exe string) error {
	if err := p.EnsureDirs(); err != nil {
		return err
	}

	lk, err := holdLock(p)
	if errors.Is(err, lock.ErrHeld) {
		return nil
	} else if err != nil {
		return err
	}

	defer func() { _ = lk.Close() }()

	if err := p.CheckRuntime(); err != nil {
		return err
	}

	s := New(NewCore(store.New(p), exe))
	s.access = accessOf(exe)
	s.upgrader = &upgrade.Upgrader{Exe: exe, Current: upgrade.Current()}
	s.service = loginService(p, exe)
	s.topt = transport.Options{DERPMapURL: os.Getenv(config.EnvDERPMapURL), Logf: log.Printf}

	if _, err := s.core.st.EnsureDefaultNamespace(); err != nil {
		return err
	}

	s.takeOver()

	// Only the lock holder gets here, so a socket file left behind is a dead
	// server's, and is replaced (see proto.Listen).
	addr := proto.ServerAddr(p)

	ln, err := proto.Listen(addr)
	if err != nil {
		return err
	}

	log.Printf("server %d listening on %s", os.Getpid(), addr)

	s.startShares()
	s.Serve(ln)

	_ = os.Remove(addr) // before the lock goes, so a successor's socket is never removed

	if s.Restarting() {
		log.Printf("server %d restarting", os.Getpid())

		return restart(p, exe, lk)
	}

	return nil
}

// envLock names, to a server that a restart exec'd (see restart), the
// descriptor of the server lock it inherited.
const envLock = "TM_SERVER_LOCK"

// holdLock takes home p's server lock — or, in a server a restart exec'd, takes
// over the one it inherited.
func holdLock(p config.Paths) (*os.File, error) {
	if ref, ok := os.LookupEnv(envLock); ok {
		_ = os.Unsetenv(envLock) // not for the processes this server starts

		if lk, err := lock.Adopt(ref, p.ServerLock()); err == nil {
			return lk, nil
		}
	}

	return lock.Hold(p.ServerLock())
}

// New builds a server over core. Serve starts it.
func New(core *Core) *Server {
	set, err := core.st.Settings()
	if err != nil {
		log.Printf("settings: %v: going by the defaults", err)
	}

	s := &Server{
		core:         core,
		paths:        core.st.Paths(),
		started:      time.Now(),
		access:       func() proto.Access { return proto.Access{} },
		streams:      map[*proto.Conn]struct{}{},
		subs:         map[*proto.Conn]string{},
		views:        map[*proto.Conn]string{},
		workers:      map[string]*proto.Conn{},
		incompatible: map[string]bool{},
		shares:       map[string]*share{},
		window:       letInWindow,
		inviteGrace:  inviteGrace,
		settings:     set,
		relayGrace:   relayGrace,
		idleAfter:    set.IdleTimeout(),
		checkEvery:   remoteCheck,
		remotes:      map[string]*remote{},
		announced:    map[*proto.Conn]announced{},
		far:          forward.NewFar(),
		terms:        map[string]*terms{},
		stopped:      make(chan struct{}),
	}

	// A restarted session's new worker is watched like any other.
	core.onRestart = func(id string) {
		if err := s.connectWorker(id); err != nil {
			log.Printf("connect restarted session %s: %v", id, err)

			// It may have died already, and there is no connection whose end would
			// say so. Not from here: the reap this is called from isn't over.
			go s.reapUnwatched()
		}
	}

	return s
}

// Serve accepts streams on ln until the server is stopped.
func (s *Server) Serve(ln net.Listener) {
	s.ln = ln

	go s.linkForwards()

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}

			go s.serveConn(nc, "")
		}
	}()

	<-s.stopped

	_ = ln.Close()
}

// Dialer opens streams to s in memory, as if over its socket: for a client
// and a server in one process, as tests run them.
func (s *Server) Dialer() client.Dialer {
	return func() (net.Conn, error) {
		a, b := net.Pipe()

		go s.serveConn(b, "")

		return a, nil
	}
}

// Stop says Bye to every client stream and worker, then stops serving. The
// workers, and their shells, keep running: the Bye tells them not to restart
// the server.
func (s *Server) Stop() { s.stop(false) }

// Restart stops serving like Stop, saying it is restarting instead — clients
// reconnect, as after a crash, rather than give up — and has Run start the
// server again in this process from its binary, which an upgrade replaced. It
// stops accepting at once, so a client reconnecting doesn't reach the server
// that is going away.
func (s *Server) Restart() { s.stop(true) }

// Restarting reports whether the server stopped to restart (see Restart).
func (s *Server) Restarting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.restarting
}

// byeReason is what the Bye a stopping server sends says.
func (s *Server) byeReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.restarting {
		return proto.ByeRestarting
	}

	return proto.ByeStopping
}

func (s *Server) stop(restart bool) {
	s.mu.Lock()

	if s.stopping {
		s.mu.Unlock()

		return
	}

	s.stopping, s.restarting = true, restart
	ln := s.ln

	streams := make([]*proto.Conn, 0, len(s.streams))
	for c := range s.streams {
		streams = append(streams, c)
	}

	workers := make([]*proto.Conn, 0, len(s.workers))
	for _, c := range s.workers {
		workers = append(workers, c)
	}
	s.mu.Unlock()

	reason := proto.ByeStopping

	if restart {
		reason = proto.ByeRestarting

		if ln != nil {
			_ = ln.Close()
		}

		s.stopShares()
	}

	var wg sync.WaitGroup

	wg.Go(func() { s.byeAndDrain(streams, reason) })
	wg.Go(func() { sayBye(workers, reason) })
	wg.Wait()

	s.closeShares()
	s.closeRemotes()
	close(s.stopped)
}

// byeGrace bounds how long a Bye may take to go out before its stream is
// closed anyway: a peer that stopped reading must not hold the server up.
const byeGrace = time.Second

// sayBye sends a Bye with reason on every one of conns, then closes them.
func sayBye(conns []*proto.Conn, reason string) {
	writeBye(conns, reason)

	for _, c := range conns {
		_ = c.Close()
	}
}

// writeBye sends a Bye with reason on every one of conns, waiting at most
// byeGrace for the writes.
func writeBye(conns []*proto.Conn, reason string) {
	var wg sync.WaitGroup

	for _, c := range conns {
		wg.Go(func() { _ = c.WriteString(proto.MsgBye, reason) })
	}

	sent := make(chan struct{})

	go func() {
		wg.Wait()
		close(sent)
	}()

	select {
	case <-sent:
	case <-time.After(byeGrace):
	}
}

// drainGrace bounds how long byeAndDrain waits for peers to hang up.
const drainGrace = 3 * time.Second

// byeAndDrain sends a Bye with reason on every one of the client streams
// conns, then waits — at most drainGrace — for their clients, which hang up on
// a Bye, to do so before closing what is left. A stream over tailcat needs the
// wait: a write only hands the Bye to tailcat's own network stack, and shutting
// that down at once — as unsharing does — loses it on a slow link.
func (s *Server) byeAndDrain(conns []*proto.Conn, reason string) {
	writeBye(conns, reason)

	open := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()

		for _, c := range conns {
			if _, ok := s.streams[c]; ok {
				return true
			}
		}

		return false
	}

	for deadline := time.Now().Add(drainGrace); open() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}

	for _, c := range conns {
		_ = c.Close()
	}
}

// takeOver adopts the workers already running — started by a server that has
// since died or been stopped — opening a control connection to each, and
// restarts the sessions whose worker is dead (see Core.Reap).
func (s *Server) takeOver() {
	n, err := s.core.Reap()
	if err != nil {
		log.Printf("reap: %v", err)
	} else if n > 0 {
		log.Printf("%d dead sessions can't be restarted", n)
	}

	sessions, err := s.core.st.ListSessions()
	if err != nil {
		log.Printf("list sessions: %v", err)

		return
	}

	for _, sess := range sessions {
		s.mu.Lock()
		_, connected := s.workers[sess.ID] // restarted by the reap above
		s.mu.Unlock()

		if connected || sess.Stopped != "" {
			continue
		}

		if err := s.connectWorker(sess.ID); err != nil {
			log.Printf("take over session %s: %v", sess.ID, err)
		}
	}
}

// connectWorker opens the control connection to session id's worker (see
// worker.control) and watches it. A worker that speaks another worker protocol
// is marked incompatible: an older tm started it, and it can only be killed.
func (s *Server) connectWorker(id string) error {
	nc, err := proto.Dial(proto.SockAddr(s.paths, id))
	if err != nil {
		return err
	}

	c := proto.NewConn(nc)

	if _, err := proto.Open(c, proto.Hello{Proto: proto.WorkerVersion, Kind: proto.KindControl}, "worker"); err != nil {
		_ = c.Close()

		var mismatch *proto.MismatchError
		if errors.As(err, &mismatch) || errors.Is(err, io.EOF) {
			s.mu.Lock()
			s.incompatible[id] = true
			s.mu.Unlock()
		}

		return err
	}

	s.mu.Lock()
	if old := s.workers[id]; old != nil {
		_ = old.Close()
	}

	s.workers[id] = c
	s.mu.Unlock()

	go s.watchWorker(id, c)

	return nil
}

// watchWorker waits for a worker's control connection to end. The worker sends
// Exit when its shell ends; without one, the worker died, and the session it
// leaves behind is restarted (see Core.Reap) once its lock is free (see
// Core.awaitUnlocked). Either way every subscriber is told.
func (s *Server) watchWorker(id string, c *proto.Conn) {
	exited := false

	for {
		mt, _, err := c.Read()
		if err != nil {
			break
		}

		if mt == proto.MsgExit {
			exited = true
		}
	}

	s.mu.Lock()
	if s.workers[id] == c {
		delete(s.workers, id)
	}

	stopping := s.stopping
	s.mu.Unlock()

	if stopping {
		return
	}

	if !exited {
		log.Printf("worker of session %s died", id)

		// Its lock may outlive its connection by a moment, and says it runs.
		s.core.awaitUnlocked(id)

		_, _ = s.core.Reap()
	}

	s.broadcast(proto.Event{Kind: proto.EventSessions})
}

// reapUnwatched does for a worker that couldn't be watched what watchWorker does
// for one that died: the session it left behind, if it did die, is restarted or
// stopped (see Core.Reap), and every subscriber is told.
func (s *Server) reapUnwatched() {
	if s.isStopping() {
		return
	}

	_, _ = s.core.Reap()

	s.broadcast(proto.Event{Kind: proto.EventSessions})
}

// serveConn answers a stream's Hello and serves it by kind. scope is the
// namespace whose tailcat listener the stream came in through ("" for the local
// socket): such a caller sees and acts on that namespace only (see rpc.go).
func (s *Server) serveConn(nc net.Conn, scope string) {
	c := proto.NewConn(nc)
	defer func() { _ = c.Close() }()

	h, err := proto.Accept(c, proto.Version, s.core.Host())
	if err != nil {
		return
	}

	if !s.addStream(c, nc, scope) {
		_ = c.WriteString(proto.MsgBye, s.byeReason())

		return
	}

	defer s.dropStream(c, scope)

	switch h.Kind {
	case proto.KindRPC:
		s.serveRPC(c, scope)
		s.releaseAll(c)
	case proto.KindAttach:
		s.serveAttach(c, scope)
	case proto.KindHistory:
		s.serveHistory(c, scope)
	case proto.KindCopy:
		s.serveCopy(c, scope)
	case proto.KindForward:
		s.serveForward(c, scope)
	default:
		_ = c.WriteString(proto.MsgError, "unknown stream kind: "+h.Kind)
	}
}

// addStream records an open client stream, on connection nc — with the share it
// came in through, if any — reporting false once the server is stopping or the
// share is gone.
func (s *Server) addStream(c *proto.Conn, nc net.Conn, scope string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopping {
		return false
	}

	if scope != "" {
		sh := s.shares[scope]
		if sh == nil {
			return false
		}

		p, ok := sh.peers[nc]
		if !ok {
			return false // its machine was removed
		}

		sh.streams[c] = p
	}

	s.streams[c] = struct{}{}

	return true
}

func (s *Server) dropStream(c *proto.Conn, scope string) {
	s.mu.Lock()

	delete(s.streams, c)

	delete(s.subs, c)

	shown := s.views[c]
	delete(s.views, c)

	if sh := s.shares[scope]; sh != nil {
		delete(sh.streams, c)
	}
	s.mu.Unlock()

	s.unshown(shown)
}

// broadcast pushes ev to every subscribed rpc stream, but to one of another
// machine, which came in through a shared namespace, only when ev may be about
// that. It is none of the others' business; and two machines that each connected
// a namespace of the other would never be done telling one another: what one
// hears of has it ask again, and say so.
func (s *Server) broadcast(ev proto.Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}

	s.mu.Lock()
	subs := make([]*proto.Conn, 0, len(s.subs))

	for c, scope := range s.subs {
		if scope == "" || about(ev, scope) {
			subs = append(subs, c)
		}
	}
	s.mu.Unlock()

	// Each on its own goroutine, so a subscriber that stopped reading holds up
	// neither the others nor the request that changed something.
	for _, c := range subs {
		go func() { _ = c.Write(proto.MsgEvent, data) }()
	}

	// What this machine forwards may be among what changed.
	if ev.Kind == proto.EventSessions {
		s.kickAnnounce()
	}
}

// about reports whether ev may be about namespace ns.
func about(ev proto.Event, ns string) bool { return ev.NS == "" || ev.NS == ns }

// serveAttach routes an attach stream to its session's worker: it opens the
// worker's side of the stream, then copies frames both ways, holding output
// back from a client that hasn't shown what it was sent (see window), so a slow
// client pushes back on the worker. A worker that goes away without saying Exit
// took its session with it, so the client is told the session exited. A stopped
// session is started again first.
func (s *Server) serveAttach(c *proto.Conn, scope string) {
	mt, payload, err := c.Read()
	if err != nil {
		return
	}

	att, err := proto.DecodeAttach(payload)
	if mt != proto.MsgAttach || err != nil {
		_ = c.WriteString(proto.MsgError, "expected an attach request")

		return
	}

	if sess, ok := s.announcedSession(att.ID); ok && scope == "" {
		_ = c.WriteString(proto.MsgError, errOnlyLooked(sess).Error())

		return
	}

	if err := s.sessionInScope(scope, att.ID); err != nil {
		_ = c.WriteString(proto.MsgError, err.Error())

		return
	}

	if r := s.remoteSession(scope, att.NS, att.ID); r != nil {
		s.attachRemote(c, r, att)

		return
	}

	if s.isIncompatible(att.ID) {
		_ = c.WriteString(proto.MsgError, "session "+att.ID+" was started by an older tm: it can only be killed")

		return
	}

	if started, err := s.core.Start(att.ID); err != nil {
		_ = c.WriteString(proto.MsgError, "can't start the stopped session: "+err.Error())

		return
	} else if started {
		s.broadcast(proto.Event{Kind: proto.EventSessions})
	}

	wc, err := s.core.Attach(att.NS, att.ID, att)
	if err != nil {
		_ = c.WriteString(proto.MsgError, "session "+att.ID+" is unreachable: "+err.Error())

		return
	}

	defer func() { _ = wc.Close() }()

	if c.Write(proto.MsgOK, nil) != nil {
		return
	}

	s.relayLocal(c, wc, att.ID, scope)
}

// relayLocal copies frames both ways between terminal c, which came in through
// scope, and session id's worker on wc, keeping track of the terminal meanwhile
// (see terms.go). A worker that goes away without saying Exit took its session
// with it, so the terminal is told the session exited.
func (s *Server) relayLocal(c, wc *proto.Conn, id, scope string) {
	s.addTerm(id, c, scope)
	defer s.dropTerm(id, c)

	win, in := newWindow(), newInputQueue()

	go func() {
		s.readInput(in, c, id, win)
		in.close()
		win.close()
	}()

	go func() {
		writeInput(wc, in)
		in.close()

		_ = wc.Close()
	}()

	if !copyOutput(c, wc, scope, win) && !s.isStopping() {
		_ = c.Write(proto.MsgExit, nil)
	}
}

// copyOutput copies a worker's frames to its terminal, which came in through
// scope, until either fails or the terminal is gone, reporting whether it
// copied an Exit (the session ended). It takes no frame from the worker while
// the terminal is a window behind, so the output a slow terminal can't take
// yet waits with the worker, which skips it once it is stale. A terminal that
// came in through a shared namespace stays in it: a switch to a session
// outside becomes a notice.
func copyOutput(dst, src *proto.Conn, scope string, win *window) (exited bool) {
	for win.wait() {
		mt, payload, err := src.Read()
		if err != nil {
			return exited
		}

		switch mt {
		case proto.MsgExit:
			exited = true
		case proto.MsgSwitchTo:
			if scope == "" {
				break
			}

			if t, err := proto.DecodeSwitchTarget(payload); err != nil || t.NS != scope {
				mt, payload = proto.MsgOutput, switchOutOfScope
			}
		}

		if mt == proto.MsgOutput {
			win.add(len(payload))
		}

		if dst.Write(mt, payload) != nil {
			return exited
		}
	}

	return exited
}

// copyFrames copies frames from src to dst until either fails.
func copyFrames(dst, src *proto.Conn) {
	for {
		mt, payload, err := src.Read()
		if err != nil || dst.Write(mt, payload) != nil {
			return
		}
	}
}

// readInput reads a terminal's frames, queueing for session id's worker all
// but the ones meant for this server: an acknowledgement opens the terminal's
// window, and a probe is sent straight back. It notes when the terminal types
// or resizes: the worker hands a switch to the terminal that typed last, and
// reaches must know which one that is.
func (s *Server) readInput(q *inputQueue, src *proto.Conn, id string, win *window) {
	var probing atomic.Bool

	for {
		mt, payload, err := src.Read()
		if err != nil {
			return
		}

		switch mt {
		case proto.MsgAck:
			if total, ok := proto.DecodeAck(payload); ok {
				win.ack(total)
			}

			continue
		case proto.MsgProbe:
			// Not from here: the answer waits behind the output on its way to the
			// terminal, and the input behind it must not.
			if probing.CompareAndSwap(false, true) {
				go func() {
					_ = src.Write(proto.MsgProbe, payload)

					probing.Store(false)
				}()
			}

			continue
		case proto.MsgInput:
			s.noteTerm(id, src, true)
		case proto.MsgResize:
			s.noteTerm(id, src, false)
		}

		if !q.put(mt, payload) {
			return
		}
	}
}

// writeInput hands the frames queued for a worker to it, until the queue ends
// or the worker takes no more.
func writeInput(dst *proto.Conn, q *inputQueue) {
	for {
		f, ok := q.get()
		if !ok || dst.Write(f.t, f.p) != nil {
			return
		}
	}
}

// serveHistory streams a session's recorded history (see Core.History) as
// Output frames, then closes the stream.
func (s *Server) serveHistory(c *proto.Conn, scope string) {
	mt, payload, err := c.Read()
	if err != nil {
		return
	}

	req, err := proto.DecodeHistoryReq(payload)
	if mt != proto.MsgHistory || err != nil {
		_ = c.WriteString(proto.MsgError, "expected a history request")

		return
	}

	if sess, ok := s.announcedSession(req.ID); ok && scope == "" {
		_ = c.WriteString(proto.MsgError, errOnlyLooked(sess).Error())

		return
	}

	if err := s.sessionInScope(scope, req.ID); err != nil {
		_ = c.WriteString(proto.MsgError, err.Error())

		return
	}

	if r := s.remoteSession(scope, req.NS, req.ID); r != nil {
		s.historyRemote(c, r, req)

		return
	}

	hist, partial, err := s.core.HistoryTail(req.NS, req.ID, int(req.Tail))
	if err != nil {
		_ = c.WriteString(proto.MsgError, err.Error())

		return
	}

	defer func() { _ = hist.Close() }()

	var ok []byte
	if partial {
		ok = []byte{proto.HistoryPartial}
	}

	if c.Write(proto.MsgOK, ok) != nil {
		return
	}

	buf := make([]byte, 32*1024)

	for {
		n, err := hist.Read(buf)
		if n > 0 && c.Write(proto.MsgOutput, buf[:n]) != nil {
			return
		}

		if err != nil {
			return
		}
	}
}

// remoteFor is the remote namespace ns, when a local caller's stream is about
// one. A scoped caller only ever reaches this machine's own namespace.
func (s *Server) remoteFor(scope, ns string) *remote {
	if scope != "" {
		return nil
	}

	return s.remote(ns)
}

// remoteSession is the remote namespace ns, when a local caller's stream is
// about session id of one. A session of such a namespace that this machine
// runs — one that forwards a port (see ports.go) — is served here.
func (s *Server) remoteSession(scope, ns, id string) *remote {
	if s.isLocalSession(id) {
		return nil
	}

	return s.remoteFor(scope, ns)
}

func (s *Server) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.stopping
}

func (s *Server) isIncompatible(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.incompatible[id]
}
