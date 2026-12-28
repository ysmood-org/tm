package server

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/ysmood-org/tm/pkg/dirs"
	"github.com/ysmood-org/tm/pkg/proto"
)

// errStop and errRestart are what the server.stop and server.restart handlers
// return once the reply is ready: the stream loop sends the reply, then stops
// or restarts the server. So does server.upgrade, with a result to send first,
// once it has installed a release to restart from.
var (
	errStop    = errors.New("stop")
	errRestart = errors.New("restart")
)

// serveRPC serves an rpc stream: each request is handled on its own goroutine,
// so a slow one (a create waiting for its worker) holds up no other, and the
// replies go back as they are ready.
func (s *Server) serveRPC(c *proto.Conn, scope string) {
	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	// What the machine on c forwards is listed while c lasts.
	defer s.dropAnnounced(c)

	for {
		mt, payload, err := c.Read()
		if err != nil {
			return
		}

		if mt != proto.MsgRequest {
			continue
		}

		var req proto.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			continue
		}

		go s.answer(c, req, scope)
	}
}

// answer handles one request and writes its reply.
func (s *Server) answer(c *proto.Conn, req proto.Request, scope string) {
	result, err := s.handle(c, req, scope)

	stop, restart := errors.Is(err, errStop), errors.Is(err, errRestart)
	if stop || restart {
		err = nil
	}

	reply := proto.Reply{ID: req.ID}

	if err != nil {
		reply.Error = err.Error()
	} else if result != nil {
		data, merr := proto.Marshal(result)
		if merr != nil {
			reply.Error = merr.Error()
		} else {
			reply.Result = data
		}
	}

	data, merr := proto.Marshal(reply)
	if merr == nil && len(data) > proto.MaxPayload {
		// A frame holds no more, and a request nothing answers would wait for
		// good: its client has no way to tell.
		data, merr = json.Marshal(proto.Reply{ID: req.ID, Error: "the answer is too large to send"})
	}

	if merr == nil {
		_ = c.Write(proto.MsgReply, data)
	}

	switch {
	case stop:
		s.Stop()
	case restart:
		s.Restart()
	}
}

// handle carries out one request, returning its result. A caller scoped to a
// namespace (see serveConn) has the request checked and narrowed to it first.
func (s *Server) handle(c *proto.Conn, req proto.Request, scope string) (any, error) {
	var a proto.Args
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return nil, err
		}
	}

	if scope != "" {
		if err := s.fromMachine(c, req.Op, &a, scope); err != nil {
			return nil, err
		}
	}

	if handled, err := s.handlePeer(c, req.Op, a, scope); handled {
		return handled, err
	}

	// A request with a path is another machine's to answer (see pass.go).
	if len(a.Via) > 0 {
		return s.passOn(req.Op, a)
	}

	if scope == "" && !s.forwardsPort(req.Op, a) {
		if res, ok, err := s.forward(req.Op, a); ok {
			return res, err
		}
	}

	if s.handleStream(c, req.Op, a, scope) {
		return true, nil
	}

	if req.Op == proto.OpNamespacesList {
		s.nameMachine(scope, a.By, a.Host)

		return s.namespaces(c, scope)
	}

	if res, ok, err := s.handleServer(req.Op, a, scope); ok {
		return res, err
	}

	if res, ok, err := s.handleDirs(req.Op, a); ok {
		return res, err
	}

	if res, ok, err := s.handleNamespaces(req.Op, a); ok {
		return res, err
	}

	res, err := s.handleSessions(req.Op, a, scope)
	s.noteCreated(scope, req.Op, a, err)

	return res, err
}

// fromMachine checks request op of another machine, which came on stream c through
// shared namespace scope, narrows it to that, and notes which machine it is from.
//
// One that is being cut off is refused, but for what a tm asks by itself when it
// hears of a change: refused that, it would connect again, before it was told why
// it no longer can.
func (s *Server) fromMachine(c *proto.Conn, op string, a *proto.Args, scope string) error {
	if err := s.narrow(op, a, scope); err != nil {
		return err
	}

	by, err := s.machineOn(c, scope)
	if err != nil && op != proto.OpNamespacesList && op != proto.OpSessionsList {
		return err
	}

	a.By = by

	return nil
}

// handlePeer carries out what another machine says it forwards through the
// namespace it came in by, and refuses request op when it would act on a
// session another machine said it runs (see announce.go), which this one can
// only look at: handled reports either, the refusal being err.
func (s *Server) handlePeer(c *proto.Conn, op string, a proto.Args, scope string) (handled bool, err error) {
	switch op {
	case proto.OpForwardsAnnounce:
		if scope == "" {
			return true, errors.New("only another machine says what it forwards through a namespace of this one")
		}

		s.setAnnounced(c, scope, a.Name, a.Forwards)

		return true, nil
	case proto.OpSessionsRename, proto.OpSessionsKill, proto.OpSessionsClear, proto.OpSessionsDrive,
		proto.OpSessionsView, proto.OpSessionsSwitch, proto.OpSessionsHold:
		if sess, ok := s.announcedSession(a.ID); ok && scope == "" {
			return true, errOnlyLooked(sess)
		}
	}

	return false, nil
}

// handleStream carries out the requests that are about the rpc stream c
// they come on, which came in through scope — what it is sent, and what the
// client on it shows or runs inside — reporting false for any other.
func (s *Server) handleStream(c *proto.Conn, op string, a proto.Args, scope string) bool {
	switch op {
	case proto.OpSubscribe:
		s.mu.Lock()
		s.subs[c] = scope
		s.mu.Unlock()
	case proto.OpWatch:
		s.watch(c, a.NS)
	case proto.OpSessionsHold:
		s.hold(a.ID, c)
	case proto.OpSessionsRelease:
		s.release(a.ID, c)
	default:
		return false
	}

	return true
}

// handleServer carries out the requests about the server itself, from a
// caller that came in through scope, reporting ok=false for any other.
func (s *Server) handleServer(op string, a proto.Args, scope string) (res any, ok bool, err error) {
	switch op {
	case proto.OpServerStop:
		err = errStop
	case proto.OpServerRestart:
		err = errRestart
	case proto.OpServerUpgrade:
		res, err = s.upgradeSelf()
	case proto.OpStatus:
		res, err = s.status(a.NS, a.Links, scope)
	case proto.OpServerAccess:
		res = s.access()
	case proto.OpConfigList:
		res = s.Config()
	case proto.OpConfigSet:
		res, err = s.Configure(a.Name, a.Value)
	case proto.OpServiceState:
		res, err = s.ServiceState()
	case proto.OpServiceInstall:
		res, err = s.InstallService(a.Password)
	default:
		return nil, false, nil
	}

	return res, true, err
}

// handleDirs carries out the requests about this machine's directories and
// about what listens on it, which another machine's pickers make, reporting
// ok=false for any other.
func (s *Server) handleDirs(op string, a proto.Args) (res any, ok bool, err error) {
	switch op {
	case proto.OpDirsKnown:
		res, err = s.core.KnownDirs(a.NS)
	case proto.OpDirsList:
		res, err = s.core.ListDir(a.NS, a.Cwd)
	case proto.OpPortsList:
		res, err = s.core.Ports(a.NS)
	default:
		return nil, false, nil
	}

	return res, true, err
}

// noteCreated remembers where a session another machine started — one that
// came in through scope — starts, once request op, which ended with err, has
// started it: it says where that machine's user works here, and leads its
// picker next time (see Core.KnownDirs).
func (s *Server) noteCreated(scope, op string, a proto.Args, err error) {
	if err == nil && scope != "" && op == proto.OpSessionsCreate && a.Create != nil {
		_ = s.core.st.UseRecent(dirs.RecentKey(a.Create.Cwd))
	}
}

// namespaces lists the namespaces the caller on c sees, with their state: every
// one for a local caller, the one it came in through for a scoped one.
func (s *Server) namespaces(c *proto.Conn, scope string) ([]proto.Namespace, error) {
	list, err := s.core.Namespaces()
	if err != nil {
		return nil, err
	}

	out := list[:0]

	for _, ns := range list {
		if scope != "" && ns.ID != scope {
			continue
		}

		if ns.IsRemote() {
			// Its sessions, and the ports this machine forwards to or from it.
			own, _ := s.core.st.ListByNamespace(ns.ID)

			ns.State, ns.Sessions = s.remoteState(ns.ID), s.remoteCount(ns.ID)+proto.CountRunning(own)
		} else {
			ns.State = s.shareState(ns.ID)
		}

		if scope != "" {
			ns.Reach = s.reach(scope, c)
		}

		out = append(out, ns)
	}

	return out, nil
}

// errOutOfScope refuses what a caller that came in through a shared namespace
// may not do: act on the machine as a whole — but to upgrade its tm (see
// upgrade.go), to set its settings (see config.go) and to install its login
// service (see service.go) — or manage the namespace's sharing.
var errOutOfScope = errors.New("not allowed through a shared namespace")

// narrow checks a request from a caller scoped to namespace scope, and narrows
// it to that namespace. Such a caller can do everything a local one can within
// the namespace, except manage its sharing or drop it — anyone holding the
// address could otherwise lock every other holder out. This keeps the menu
// simple; it is not a security boundary, since a shell in the namespace runs as
// the user on this machine.
func (s *Server) narrow(op string, a *proto.Args, scope string) error {
	switch op {
	case proto.OpSubscribe, proto.OpSessionsReap, proto.OpNamespacesList,
		proto.OpMachine, proto.OpNamespacesOffer, proto.OpNamespacesAdopt, proto.OpServerUpgrade,
		proto.OpConfigList, proto.OpConfigSet, proto.OpServiceState, proto.OpServiceInstall:
		return nil
	case proto.OpNamespacesLetIn:
		return s.narrowLetIn(a, scope)
	case proto.OpStatus, proto.OpSessionsList, proto.OpDirsKnown, proto.OpDirsList, proto.OpPortsList,
		proto.OpForwardsAnnounce:
		a.NS = scope

		return nil
	case proto.OpNamespacesRename:
		if a.ID != scope {
			return errOutOfScope
		}

		return nil
	case proto.OpSessionsGet, proto.OpSessionsRename, proto.OpSessionsKill, proto.OpSessionsClear,
		proto.OpSessionsDrive, proto.OpSessionsView:
		return s.sessionInScope(scope, a.ID)
	case proto.OpSessionsSwitch:
		if a.Target == nil || a.Target.NS != scope {
			return errOutOfScope
		}

		if err := s.sessionInScope(scope, a.ID); err != nil {
			return err
		}

		return s.sessionInScope(scope, a.Target.ID)
	case proto.OpSessionsPropose:
		a.NS, a.Cwd = scope, s.remoteCwd(scope, a.Cwd)

		return nil
	case proto.OpSessionsCreate:
		return s.narrowCreate(a, scope)
	}

	return errOutOfScope
}

// narrowLetIn checks a request to let a machine into a namespace, from a
// caller scoped to namespace scope: it may ask for the namespace it came in
// through, as one let into it, and for the namespaces this machine connected
// from others, which this machine is let into (see pass.go). One with a path
// is checked by the machine at its end.
func (s *Server) narrowLetIn(a *proto.Args, scope string) error {
	if a.ID == scope || len(a.Via) > 0 {
		return nil
	}

	if ns, err := s.core.st.GetNamespace(a.ID); err != nil || !ns.IsRemote() {
		return errOutOfScope
	}

	return nil
}

// narrowCreate fills in a session created from another machine. Its shell
// starts in the directory the caller picked (see remoteCwd), with this server's
// environment and shell: the caller's own belong to a different machine.
func (s *Server) narrowCreate(a *proto.Args, scope string) error {
	if a.Create == nil {
		return errors.New("create: no session")
	}

	req := proto.CreateSession{NS: scope, Name: a.Create.Name, Cwd: s.remoteCwd(scope, a.Create.Cwd)}
	a.Create = &req

	return nil
}

// remoteCwd is where a session created from another machine starts: picked,
// the directory the caller picked from this machine's, "~" being the home
// directory — when it is one here — else that of the namespace's most recently
// created session, while it is there, else the home directory.
func (s *Server) remoteCwd(ns, picked string) string {
	if dir, err := dirs.Expand(picked); err == nil && dirExists(dir) {
		return dir
	}

	if cwd := s.core.st.LastCwd(ns); dirExists(cwd) {
		return cwd
	}

	home, _ := os.UserHomeDir()

	return home
}

// sessionInScope refuses a session outside the namespace a scoped caller came
// in through, as if it didn't exist.
func (s *Server) sessionInScope(scope, id string) error {
	if scope == "" {
		return nil
	}

	if sess, err := s.core.st.GetSession(id); err != nil || sess.Namespace != scope {
		return errors.New("session not found: " + id)
	}

	return nil
}

// handleNamespaces carries out the namespace requests, reporting ok=false for
// any other.
func (s *Server) handleNamespaces(op string, a proto.Args) (res any, ok bool, err error) {
	switch op {
	case proto.OpNamespacesCreate:
		res, err = s.record(proto.EventNamespaces, func() (any, error) { return s.core.CreateNamespace(a.Name) })
	case proto.OpNamespacesRename:
		res, err = s.record(proto.EventNamespaces, func() (any, error) { return nil, s.core.RenameNamespace(a.ID, a.Name) })
	case proto.OpNamespacesDrop:
		res, err = s.record(proto.EventNamespaces, func() (any, error) { return nil, s.drop(a.ID) })
		if err == nil {
			s.broadcast(proto.Event{Kind: proto.EventSessions})
		}
	case proto.OpNamespacesShare:
		res, err = s.Share(a.ID)
	case proto.OpNamespacesMachines:
		res, err = s.Machines(a.ID)
	case proto.OpNamespacesRemove:
		err = s.RemoveMachines(a.ID, a.IDs)
	case proto.OpNamespacesUnshare:
		err = s.Unshare(a.ID)
	case proto.OpNamespacesConnect:
		res, err = s.Connect(a.Addr)
	case proto.OpNamespacesPing:
		res, err = s.Ping(a.ID)
	default:
		return s.handlePass(op, a)
	}

	return res, true, err
}

// drop drops namespace id, first stopping sharing it, and stops following it
// when it is a remote one — after deleting its record, so nothing looking it up
// meanwhile follows it again (see remote). The caller holds s.recordMu.
func (s *Server) drop(id string) error {
	if ns, err := s.core.st.GetNamespace(id); err == nil && ns.Shared && !ns.Default {
		if err := s.unshare(id); err != nil {
			return err
		}
	}

	if ns, err := s.core.st.GetNamespace(id); err == nil && ns.IsRemote() {
		s.endForwards(id)
	}

	if err := s.core.DropNamespace(id); err != nil {
		return err
	}

	s.forgetRemote(id)

	return nil
}

// handleSessions carries out the session requests.
func (s *Server) handleSessions(op string, a proto.Args, scope string) (any, error) {
	switch op {
	case proto.OpSessionsList:
		return s.listSessions(a.NS, scope)
	case proto.OpSessionsGet:
		if sess, ok := s.announcedSession(a.ID); ok && scope == "" {
			return sess, nil
		}

		return s.core.Session(a.NS, a.ID)
	case proto.OpSessionsPropose:
		return s.core.ProposeName(a.NS, a.Cwd)
	case proto.OpSessionsCreate:
		return s.create(a.Create)
	case proto.OpSessionsRename:
		return s.record(proto.EventSessions, func() (any, error) { return nil, s.core.RenameSession(a.NS, a.ID, a.Name) })
	case proto.OpSessionsKill:
		return s.changed(nil, s.core.KillSession(a.NS, a.ID))
	case proto.OpSessionsClear:
		return nil, s.core.ClearHistory(a.NS, a.ID)
	case proto.OpSessionsDrive, proto.OpSessionsView:
		return s.driveOrView(op, a)
	case proto.OpSessionsSwitch:
		if a.Target == nil {
			return nil, errors.New("switch: no target")
		}

		// copyScoped would turn the switch into a notice; refusing it here
		// instead lets the tm that asked attach the target itself.
		if !s.reaches(a.ID, a.Target.NS) {
			return nil, errors.New(proto.OutOfReach)
		}

		return nil, s.core.SwitchSession(a.ID, *a.Target)
	case proto.OpSessionsReap:
		return s.reap()
	}

	return nil, errors.New("unknown request: " + op)
}

// listSessions is the sessions of namespace ns a caller that came in through
// scope sees. Only a local caller asks for "*": a scoped one's list is
// narrowed to its namespace. Only a local one is shown the ports other
// machines forward through this one: each of those knows its own. And only a
// local one is shown those this machine forwards among its own sessions too
// (see homeForwards), which another machine could do nothing with.
func (s *Server) listSessions(ns, scope string) ([]proto.Session, error) {
	list, err := s.core.Sessions(ns)
	if err != nil {
		return nil, err
	}

	list = s.markIncompatible(list)

	if ns == proto.AllNamespaces {
		list = append(list, s.remoteSessions()...)
	}

	if scope == "" {
		list = append(list, s.homeForwards(ns)...)
		list = append(list, s.announcedIn(ns)...)
	}

	return list, nil
}

// reap restarts the sessions whose process has died (see Core.Reap), telling
// subscribers when that left some stopped, and reports how many.
func (s *Server) reap() (int, error) {
	n, err := s.core.Reap()
	if n > 0 {
		s.broadcast(proto.Event{Kind: proto.EventSessions})
	}

	return n, err
}

// create starts a new session and takes its worker over, as it does the ones
// already running when the server starts.
func (s *Server) create(req *proto.CreateSession) (any, error) {
	if req == nil {
		return nil, errors.New("create: no session")
	}

	if req.Forward != nil {
		if err := s.checkForward(req); err != nil {
			return nil, err
		}
	}

	sess, err := s.core.CreateSession(*req)
	if err != nil {
		return nil, err
	}

	if err := s.connectWorker(sess.ID); err != nil {
		if s.core.endsNow(sess.ID) {
			err = errEndedAtOnce
		}

		return nil, err
	}

	return s.changed(sess, nil)
}

// record runs fn, a request that checks the records before writing them, one
// at a time, then tells subscribers about a change of the given kind.
func (s *Server) record(kind string, fn func() (any, error)) (any, error) {
	s.recordMu.Lock()
	res, err := fn()
	s.recordMu.Unlock()

	if err == nil {
		s.broadcast(proto.Event{Kind: kind})
	}

	return res, err
}

// changed passes a session request's result through, telling subscribers the
// sessions changed when it succeeded.
func (s *Server) changed(res any, err error) (any, error) {
	if err == nil {
		s.broadcast(proto.Event{Kind: proto.EventSessions})
	}

	return res, err
}

// markIncompatible flags the sessions whose worker an older tm started.
func (s *Server) markIncompatible(list []proto.Session) []proto.Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range list {
		list[i].Incompatible = s.incompatible[list[i].ID]
	}

	return list
}
