package client

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Dialer opens a new stream to a server. The caller decides what that takes: a
// local client dials its server's socket, starting the server first when none
// answers; a server dials a remote namespace through its tunnel.
type Dialer func() (net.Conn, error)

// Subscriber is an API that pushes change events, so a menu can update live.
type Subscriber interface {
	// Events delivers an event whenever something the server holds changed. It
	// coalesces: a reader that falls behind gets one pending event, which is all
	// a refetch needs.
	Events() <-chan proto.Event
	// Watch tells the server which namespace this client's menu shows: its id,
	// proto.AllNamespaces for every one, or "" once no menu is open. A
	// namespace of another machine stays connected while one shows it.
	Watch(ns string)
}

// Client is the API spoken to a server over its streams: one long-lived rpc
// stream for requests and events, and a new stream per attach or history.
//
// A lost rpc stream is reopened on the next request (and at once, when events
// are subscribed to), through the dialer — so a client whose server crashed
// gets a fresh one. A stream closed on purpose, with a Bye, is not reopened:
// every request fails with that Bye from then on.
type Client struct {
	dial Dialer

	mu      sync.Mutex
	rpc     *rpcStream
	host    string
	events  chan proto.Event
	stopped error
	// held is the session this client told the server it runs inside (see
	// Hold), told again whenever the rpc stream is reopened; so is watching,
	// the namespace its menu shows (see Watch).
	held     string
	watching string
}

var (
	_ API        = (*Client)(nil)
	_ Subscriber = (*Client)(nil)
)

// Connect opens a client over dial and its rpc stream, so a server that can't
// be reached, or that speaks another protocol, is reported at once.
func Connect(dial Dialer) (*Client, error) {
	c := &Client{dial: dial}

	if _, err := c.stream(); err != nil {
		return nil, err
	}

	return c, nil
}

// Close closes the client's rpc stream.
func (c *Client) Close() error {
	c.mu.Lock()
	r := c.rpc
	c.rpc = nil
	c.stopped = net.ErrClosed
	c.mu.Unlock()

	if r != nil {
		return r.conn.Close()
	}

	return nil
}

// Alive reports whether the client's rpc stream is up: it was not lost —
// which its keep-alive finds out with no request made — or was opened anew.
func (c *Client) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.rpc == nil {
		return false
	}

	select {
	case <-c.rpc.done:
		return false
	default:
		return true
	}
}

// rpcStream is one rpc stream and the requests waiting on it.
type rpcStream struct {
	conn *proto.Conn

	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan proto.Reply
	done    chan struct{}
	err     error
}

// open opens a stream of the given kind, through its Hello and Welcome.
//
// A server that was killed takes connections until its socket is closed too, a
// moment after its streams were: a client that lost one and dials at once may
// reach it still, and is cut off with no answer. So a connection lost before the
// server answered is dialed once more, which finds that server gone and, with
// a dialer that starts one, reaches the next.
func (c *Client) open(kind string) (*proto.Conn, proto.Welcome, error) {
	for again := true; ; again = false {
		nc, err := c.dial()
		if err != nil {
			return nil, proto.Welcome{}, err
		}

		pc := proto.NewConn(nc)

		w, err := proto.Open(pc, proto.Hello{Proto: proto.Version, Kind: kind}, "server")
		if err == nil {
			return pc, w, nil
		}

		_ = pc.Close()

		if !again || !cutOff(err) {
			return nil, proto.Welcome{}, err
		}
	}
}

// cutOff reports whether err is a connection lost before the server answered on
// it, rather than its answer or none in time.
func cutOff(err error) bool {
	var late net.Error

	return !proto.Answered(err) && (!errors.As(err, &late) || !late.Timeout())
}

// stream returns the rpc stream, opening one when there is none or it was lost.
func (c *Client) stream() (*rpcStream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.stopped != nil {
		return nil, c.stopped
	}

	if c.rpc != nil {
		select {
		case <-c.rpc.done:
		default:
			return c.rpc, nil
		}
	}

	pc, w, err := c.open(proto.KindRPC)
	if err != nil {
		return nil, err
	}

	pc.KeepAlive(proto.PingEvery, proto.PingTimeout)

	r := &rpcStream{conn: pc, pending: map[uint64]chan proto.Reply{}, done: make(chan struct{})}
	c.rpc, c.host = r, w.Host

	go c.readLoop(r)

	if c.events != nil {
		_, _ = r.send(proto.OpSubscribe, proto.Args{})
	}

	if c.watching != "" {
		_, _ = r.send(proto.OpWatch, proto.Args{NS: c.watching})
	}

	if c.held != "" {
		_, _ = r.send(proto.OpSessionsHold, proto.Args{ID: c.held})
	}

	return r, nil
}

// readLoop delivers the rpc stream's replies and events until it ends.
func (c *Client) readLoop(r *rpcStream) {
	for {
		mt, payload, err := r.conn.Read()
		if err != nil {
			r.fail(err)
			c.lost()

			return
		}

		switch mt {
		case proto.MsgReply:
			var rep proto.Reply
			if json.Unmarshal(payload, &rep) == nil {
				r.deliver(rep)
			}
		case proto.MsgEvent:
			var ev proto.Event
			if json.Unmarshal(payload, &ev) == nil {
				c.push(ev)
			}
		case proto.MsgBye:
			bye := &proto.ByeError{Reason: string(payload)}

			if bye.Reason == proto.ByeRestarting {
				// The server is back in a moment: the stream is lost, not closed,
				// and is reopened like after a crash.
				r.fail(bye)
				_ = r.conn.Close()

				c.lost()

				return
			}

			// Closed on purpose: the server stopped, or the address this client
			// came in with is no longer shared, or not with it. Reconnecting would only fail
			// or be refused, so the client stays closed.
			r.fail(bye)

			c.mu.Lock()
			c.stopped = bye
			c.mu.Unlock()

			c.push(proto.Event{Kind: proto.EventBye, Reason: bye.Reason})

			_ = r.conn.Close()

			return
		}
	}
}

// lost reopens the rpc stream of a client that subscribed to events, or holds
// a session, so they keep coming — and it keeps holding — once a crashed server
// is back. A request does the same on its own.
func (c *Client) lost() {
	c.mu.Lock()
	reopen := (c.events != nil || c.held != "") && c.stopped == nil
	c.mu.Unlock()

	if reopen {
		go func() {
			if _, err := c.stream(); err == nil {
				c.push(proto.Event{Kind: proto.EventSessions})
			}
		}()
	}
}

// push delivers ev to the events channel without blocking: one pending event is
// all a refetch needs, so a change event finding one pending is dropped. A Bye
// never is: it replaces the pending event, as it ends the stream and whoever
// reads the events must learn why.
func (c *Client) push(ev proto.Event) {
	c.mu.Lock()
	ch := c.events
	c.mu.Unlock()

	if ch == nil {
		return
	}

	for {
		select {
		case ch <- ev:
			return
		default:
		}

		if ev.Kind != proto.EventBye {
			return
		}

		select {
		case <-ch:
		default:
		}
	}
}

// Events subscribes to the server's change events.
func (c *Client) Events() <-chan proto.Event {
	c.mu.Lock()
	if c.events != nil {
		ch := c.events
		c.mu.Unlock()

		return ch
	}

	c.events = make(chan proto.Event, 1)
	ch, r := c.events, c.rpc
	c.mu.Unlock()

	if r != nil {
		_, _ = r.send(proto.OpSubscribe, proto.Args{})
	}

	return ch
}

// Watch tells the server which namespace this client's menu shows, when that
// changed, and waits for it to know: what is asked next is asked of a
// namespace that is shown. It is told again when the rpc stream is opened
// anew.
func (c *Client) Watch(ns string) {
	c.mu.Lock()
	changed := c.watching != ns
	c.watching = ns
	c.mu.Unlock()

	if changed {
		_ = c.call(proto.OpWatch, proto.Args{NS: ns}, nil)
	}
}

// send writes a request without waiting for its reply, returning the channel
// the reply arrives on.
func (r *rpcStream) send(op string, args proto.Args) (chan proto.Reply, error) {
	a, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	if r.err != nil {
		r.mu.Unlock()

		return nil, r.err
	}

	r.nextID++
	id := r.nextID
	ch := make(chan proto.Reply, 1)
	r.pending[id] = ch
	r.mu.Unlock()

	data, err := json.Marshal(proto.Request{ID: id, Op: op, Args: a})
	if err != nil {
		return nil, err
	}

	if err := r.conn.Write(proto.MsgRequest, data); err != nil {
		r.fail(err)

		return nil, err
	}

	return ch, nil
}

func (r *rpcStream) deliver(rep proto.Reply) {
	r.mu.Lock()
	ch := r.pending[rep.ID]
	delete(r.pending, rep.ID)
	r.mu.Unlock()

	if ch != nil {
		ch <- rep
	}
}

// fail ends the stream with err, failing every request still waiting.
func (r *rpcStream) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return
	}

	if errors.Is(err, io.EOF) {
		err = errors.New("lost the connection to the tm server")
	}

	r.err = err
	close(r.done)
}

// call makes one rpc request and decodes its result into out (when not nil).
func (c *Client) call(op string, args proto.Args, out any) error {
	r, err := c.stream()
	if err != nil {
		return err
	}

	ch, err := r.send(op, args)
	if err != nil {
		return err
	}

	rep, err := r.await(ch)
	if err != nil {
		return err
	}

	if rep.Error != "" {
		return &proto.RemoteError{Msg: rep.Error}
	}

	if out != nil && len(rep.Result) > 0 {
		return json.Unmarshal(rep.Result, out)
	}

	return nil
}

// await waits for the reply send said would arrive on ch, or for the stream to
// end. A reply that arrived before the stream ended is still the answer: the
// server answers a request to restart or to stop and then closes the stream,
// and both may have happened by the time anyone looks.
func (r *rpcStream) await(ch chan proto.Reply) (proto.Reply, error) {
	select {
	case rep := <-ch:
		return rep, nil
	case <-r.done:
	}

	select {
	case rep := <-ch:
		return rep, nil
	default:
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return proto.Reply{}, r.err
}

// Host is the name of the machine the server runs on.
func (c *Client) Host() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.host
}

// Namespaces lists every namespace, local and remote.
func (c *Client) Namespaces() ([]proto.Namespace, error) {
	var out []proto.Namespace

	return out, c.call(proto.OpNamespacesList, proto.Args{}, &out)
}

// NamespacesAs is Namespaces asked of another machine's server, which is told
// that this machine is called name.
func (c *Client) NamespacesAs(name string) ([]proto.Namespace, error) {
	var out []proto.Namespace

	return out, c.call(proto.OpNamespacesList, proto.Args{Host: name}, &out)
}

// CreateNamespace makes a new, empty local namespace.
func (c *Client) CreateNamespace(name string) (proto.Namespace, error) {
	var out proto.Namespace

	return out, c.call(proto.OpNamespacesCreate, proto.Args{Name: name}, &out)
}

// RenameNamespace renames a namespace on the server that hosts it.
func (c *Client) RenameNamespace(id, name string) error {
	return c.call(proto.OpNamespacesRename, proto.Args{ID: id, Name: name}, nil)
}

// DropNamespace drops a namespace.
func (c *Client) DropNamespace(id string) error {
	return c.call(proto.OpNamespacesDrop, proto.Args{ID: id}, nil)
}

// ShareNamespace shares a local namespace and returns an address of it that lets
// one machine in.
func (c *Client) ShareNamespace(id string) (string, error) {
	var out string

	return out, c.call(proto.OpNamespacesShare, proto.Args{ID: id}, &out)
}

// LetInMachines lists the machines let into a shared namespace.
func (c *Client) LetInMachines(id string) ([]proto.LetInMachine, error) {
	var out []proto.LetInMachine

	return out, c.call(proto.OpNamespacesMachines, proto.Args{ID: id}, &out)
}

// RemoveMachines removes machines from those let into a shared namespace.
func (c *Client) RemoveMachines(id string, machines []string) error {
	return c.call(proto.OpNamespacesRemove, proto.Args{ID: id, IDs: machines}, nil)
}

// UnshareNamespace stops sharing a namespace.
func (c *Client) UnshareNamespace(id string) error {
	return c.call(proto.OpNamespacesUnshare, proto.Args{ID: id}, nil)
}

// Connect adds the remote namespace shared at addr.
func (c *Client) Connect(addr string) (proto.Namespace, error) {
	var out proto.Namespace

	return out, c.call(proto.OpNamespacesConnect, proto.Args{Addr: addr}, &out)
}

// Machine asks the machine at the end of path via — the server's own, with
// no path — which it is and what it has connected.
func (c *Client) Machine(via []string) (proto.Machine, error) {
	var out proto.Machine

	return out, c.call(proto.OpMachine, proto.Args{Via: via}, &out)
}

// PassNamespace has the machine at the end of p.To connect namespace p.ID,
// which the one at the end of p.From has. already reports that it had it
// connected.
func (c *Client) PassNamespace(p proto.Pass) (already bool, err error) {
	a := proto.Args{ID: p.ID, Name: p.Name, Host: p.Host, From: p.From, To: p.To}

	return already, c.call(proto.OpNamespacesPass, a, &already)
}

// Call makes the request op with args and decodes its result into out, when
// not nil: for the requests one server makes of another.
func (c *Client) Call(op string, args proto.Args, out any) error { return c.call(op, args, out) }

// Raw makes the request op with args and returns its result as it came, for
// a server that passes a request on.
func (c *Client) Raw(op string, args proto.Args) (json.RawMessage, error) {
	var out json.RawMessage

	return out, c.call(op, args, &out)
}

// Sessions lists the sessions in namespace ns.
func (c *Client) Sessions(ns string) ([]proto.Session, error) {
	var out []proto.Session

	return out, c.call(proto.OpSessionsList, proto.Args{NS: ns}, &out)
}

// Session looks one session up.
func (c *Client) Session(ns, id string) (proto.Session, error) {
	var out proto.Session

	return out, c.call(proto.OpSessionsGet, proto.Args{NS: ns, ID: id}, &out)
}

// ProposeName suggests a unique name for a new session in ns started in cwd.
func (c *Client) ProposeName(ns, cwd string) (string, error) {
	var out string

	return out, c.call(proto.OpSessionsPropose, proto.Args{NS: ns, Cwd: cwd}, &out)
}

// CreateSession starts a new session.
func (c *Client) CreateSession(req proto.CreateSession) (proto.Session, error) {
	var out proto.Session

	return out, c.call(proto.OpSessionsCreate, proto.Args{Create: &req}, &out)
}

// RenameSession changes a session's name.
func (c *Client) RenameSession(ns, id, name string) error {
	return c.call(proto.OpSessionsRename, proto.Args{NS: ns, ID: id, Name: name}, nil)
}

// KillSession ends a session.
func (c *Client) KillSession(ns, id string) error {
	return c.call(proto.OpSessionsKill, proto.Args{NS: ns, ID: id}, nil)
}

// ClearHistory wipes a session's recorded history.
func (c *Client) ClearHistory(ns, id string) error {
	return c.call(proto.OpSessionsClear, proto.Args{NS: ns, ID: id}, nil)
}

// AnnounceForwards tells the server of namespace ns, one this machine
// connected from it, which of this machine's sessions forward a port through
// ns, all of them, and that this machine is called name (see
// proto.OpForwardsAnnounce).
func (c *Client) AnnounceForwards(ns, name string, forwards []proto.Session) error {
	return c.call(proto.OpForwardsAnnounce, proto.Args{NS: ns, Name: name, Forwards: forwards}, nil)
}

// Drive types d into a session without attaching to it (see proto.Drive),
// and returns what came of it. It waits as long as d says.
func (c *Client) Drive(ns, id string, d proto.Drive) (proto.Driven, error) {
	var out proto.Driven

	err := c.call(proto.OpSessionsDrive, proto.Args{NS: ns, ID: id, Drive: &d}, &out)

	return out, err
}

// View is what a session's screen shows now, as history text: the alternate
// screen, for a session inside a full-screen app (see proto.MsgView).
func (c *Client) View(ns, id string) (string, error) {
	var out string

	err := c.call(proto.OpSessionsView, proto.Args{NS: ns, ID: id}, &out)

	return out, err
}

// SwitchSession asks the relay attached to session from to move to the target.
func (c *Client) SwitchSession(from string, to proto.SwitchTarget) error {
	return c.call(proto.OpSessionsSwitch, proto.Args{ID: from, Target: &to}, nil)
}

// Hold tells the server that this tm runs inside session id, until Release or
// this client closes: the terminals attached to the session pass the menu key
// through to it, so the menu that opens is this tm's. The server has told them
// by the time it returns.
func (c *Client) Hold(id string) error {
	c.mu.Lock()
	c.held = id
	c.mu.Unlock()

	return c.call(proto.OpSessionsHold, proto.Args{ID: id}, nil)
}

// Release undoes Hold: the session's terminals open their own menu on the menu
// key again. The server has told them by the time it returns.
func (c *Client) Release() error {
	c.mu.Lock()
	id := c.held
	c.held = ""
	c.mu.Unlock()

	if id == "" {
		return nil
	}

	return c.call(proto.OpSessionsRelease, proto.Args{ID: id}, nil)
}

// Reap removes the sessions whose process has died and reports how many.
func (c *Client) Reap() (int, error) {
	var n int

	return n, c.call(proto.OpSessionsReap, proto.Args{}, &n)
}

// Status is what /status shows, with the rows of namespace ns and the links
// asked for measured.
func (c *Client) Status(ns string, links proto.Links) (proto.Status, error) {
	var out proto.Status

	return out, c.call(proto.OpStatus, proto.Args{NS: ns, Links: links}, &out)
}

// KnownDirs is the directories the user of namespace ns's machine goes to
// often.
func (c *Client) KnownDirs(ns string) (proto.Dirs, error) {
	var out proto.Dirs

	return out, c.call(proto.OpDirsKnown, proto.Args{NS: ns}, &out)
}

// ListDir is what directory dir of namespace ns's machine holds.
func (c *Client) ListDir(ns, dir string) (proto.DirList, error) {
	var out proto.DirList

	return out, c.call(proto.OpDirsList, proto.Args{NS: ns, Cwd: dir}, &out)
}

// Ports is the ports something listens on at namespace ns's machine, this
// machine for "".
func (c *Client) Ports(ns string) ([]proto.Port, error) {
	var out []proto.Port

	return out, c.call(proto.OpPortsList, proto.Args{NS: ns}, &out)
}

// RestartServer asks the server to restart, from its binary — a new one, after
// an upgrade. Its workers, and their shells, keep running, and so does this
// client: it reconnects.
func (c *Client) RestartServer() error {
	return c.call(proto.OpServerRestart, proto.Args{}, nil)
}

// UpgradeMachine has the machine at the end of path via — the server's own,
// with no path — install tm's latest release and restart its server from it.
func (c *Client) UpgradeMachine(via []string) (proto.Upgraded, error) {
	var out proto.Upgraded

	return out, c.call(proto.OpServerUpgrade, proto.Args{Via: via}, &out)
}

// Ping is how the machine of remote namespace id is reached right now.
func (c *Client) Ping(id string) (proto.Link, error) {
	var out proto.Link

	return out, c.call(proto.OpNamespacesPing, proto.Args{ID: id}, &out)
}

// Config is how tm is set on the machine at the end of path via, the server's
// own with no path.
func (c *Client) Config(via []string) ([]proto.Setting, error) {
	var out []proto.Setting

	return out, c.call(proto.OpConfigList, proto.Args{Via: via}, &out)
}

// Configure sets setting name to value on the machine at the end of path via.
func (c *Client) Configure(via []string, name, value string) (proto.Configured, error) {
	var out proto.Configured

	return out, c.call(proto.OpConfigSet, proto.Args{Via: via, Name: name, Value: value}, &out)
}

// ServiceState is how tm's login service stands on the machine at the end of path
// via.
func (c *Client) ServiceState(via []string) (proto.ServiceState, error) {
	var out proto.ServiceState

	return out, c.call(proto.OpServiceState, proto.Args{Via: via}, &out)
}

// InstallService has the machine at the end of path via install tm's login
// service, with password for its sudo.
func (c *Client) InstallService(via []string, password string) (proto.ServiceInstalled, error) {
	var out proto.ServiceInstalled

	return out, c.call(proto.OpServiceInstall, proto.Args{Via: via, Password: password}, &out)
}

// Access is what the server's machine lets the server, and so its sessions,
// reach.
func (c *Client) Access() (proto.Access, error) {
	var out proto.Access

	return out, c.call(proto.OpServerAccess, proto.Args{}, &out)
}

// StopServer asks the server to stop. Its workers, and their shells, keep
// running.
func (c *Client) StopServer() error {
	return c.call(proto.OpServerStop, proto.Args{}, nil)
}

// Attach opens an attach stream to a session. The stream is kept alive from
// this end (see proto.Conn.KeepAlive), as the worker at the other end does.
func (c *Client) Attach(ns, id string, att proto.Attach) (*proto.Conn, error) {
	pc, _, err := c.open(proto.KindAttach)
	if err != nil {
		return nil, err
	}

	att.NS, att.ID = ns, id

	if err := pc.Write(proto.MsgAttach, att.Encode()); err != nil {
		_ = pc.Close()

		return nil, err
	}

	if err := proto.ReadOK(pc); err != nil {
		_ = pc.Close()

		return nil, err
	}

	pc.KeepAlive(proto.PingEvery, proto.PingTimeout)

	return pc, nil
}

// History opens a session's recorded history.
func (c *Client) History(ns, id string) (io.ReadCloser, error) {
	hist, _, err := c.HistoryTail(ns, id, 0)

	return hist, err
}

// HistoryTail opens the recent end of a session's recorded history: the last
// tail bytes of its log (all of it for 0), then what its screen shows. partial
// reports that older history was left out.
func (c *Client) HistoryTail(ns, id string, tail int) (hist io.ReadCloser, partial bool, err error) {
	pc, _, err := c.open(proto.KindHistory)
	if err != nil {
		return nil, false, err
	}

	req := proto.HistoryReq{NS: ns, ID: id, Tail: uint32(tail)}

	if err := pc.Write(proto.MsgHistory, req.Encode()); err != nil {
		_ = pc.Close()

		return nil, false, err
	}

	ok, err := proto.ReadReply(pc)
	if err != nil {
		_ = pc.Close()

		return nil, false, err
	}

	return &frameReader{conn: pc}, len(ok) > 0 && ok[0] == proto.HistoryPartial, nil
}

// Copy opens a copy stream to the machine of namespace req.NS, and returns it
// once that machine accepted the copy, with what it said is to come: for a
// download, what the item holds.
func (c *Client) Copy(req proto.CopyReq) (*proto.Conn, proto.CopyStat, error) {
	var stat proto.CopyStat

	data, err := json.Marshal(req)
	if err != nil {
		return nil, stat, err
	}

	pc, _, err := c.open(proto.KindCopy)
	if err != nil {
		return nil, stat, err
	}

	if err = pc.Write(proto.MsgCopy, data); err == nil {
		var ok []byte

		if ok, err = proto.ReadReply(pc); err == nil && len(ok) > 0 {
			err = json.Unmarshal(ok, &stat)
		}
	}

	if err != nil {
		_ = pc.Close()

		return nil, stat, err
	}

	return pc, stat, nil
}

// frameReader reads the Output frames of a stream as one byte stream, ending
// when the stream closes.
type frameReader struct {
	conn *proto.Conn
	buf  []byte
}

func (f *frameReader) Read(p []byte) (int, error) {
	for len(f.buf) == 0 {
		mt, payload, err := f.conn.Read()
		if err != nil {
			return 0, io.EOF
		}

		switch mt {
		case proto.MsgOutput:
			f.buf = payload
		case proto.MsgError:
			return 0, &proto.RemoteError{Msg: string(payload)}
		}
	}

	n := copy(p, f.buf)
	f.buf = f.buf[n:]

	return n, nil
}

func (f *frameReader) Close() error { return f.conn.Close() }
