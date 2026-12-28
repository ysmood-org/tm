// Package client is the API every tm client — the menu, the relay — uses to
// reach tm: namespaces, sessions, and the streams that attach to a session or
// page its history. A client never touches tm's files or a session's socket
// itself; whatever implements API does that on its behalf.
//
// Sessions are addressed by their namespace and id together, since a namespace
// may live on another machine.
package client

import (
	"io"

	"github.com/ysmood-org/tm/pkg/proto"
)

// API is everything a client can ask of tm.
type API interface {
	NamespaceAPI
	PassAPI
	SessionAPI
	DirAPI
	PortAPI
	StreamAPI
	ServerAPI
}

// DirAPI looks at the directories of the machine a namespace lives on, for
// one on another machine: a client reads its own machine's itself.
type DirAPI interface {
	// KnownDirs is the directories the user of namespace ns's machine goes to
	// often: where sessions were started there lately, and what zoxide knows.
	KnownDirs(ns string) (proto.Dirs, error)
	// ListDir is what directory dir of namespace ns's machine holds; "~" is
	// the home directory there.
	ListDir(ns, dir string) (proto.DirList, error)
}

// PortAPI looks at what listens on a machine.
type PortAPI interface {
	// Ports is the ports something listens on at namespace ns's machine —
	// this machine, for "" — each with the process that does, as far as that
	// machine's tm may see it.
	Ports(ns string) ([]proto.Port, error)
}

// ServerAPI manages the server itself.
type ServerAPI interface {
	// StopServer stops the server. Its sessions keep running, and the next tm
	// starts it again.
	StopServer() error
	// RestartServer restarts the server from its binary — a new one, after an
	// upgrade. Its sessions keep running, and its clients reconnect.
	RestartServer() error
	// UpgradeMachine has the machine at the end of path via — the namespaces
	// to go through, as for PassAPI.Machine — install tm's latest release and
	// restart its server from it. It returns the release that machine's tm
	// was and is now: the same one when it was the latest already.
	UpgradeMachine(via []string) (proto.Upgraded, error)
	// Config is how tm is set on the machine at the end of path via, and
	// Configure sets its setting name to value, "default" for its default. It
	// returns what the setting was and is now.
	Config(via []string) ([]proto.Setting, error)
	Configure(via []string, name, value string) (proto.Configured, error)
	// ServiceState is how tm's login service, which starts the server by itself,
	// stands on the machine at the end of path via, and InstallService has it
	// installed there, or brought up to date. password is the user's there, for
	// sudo, or empty: it is only sent to a machine connected here itself.
	ServiceState(via []string) (proto.ServiceState, error)
	InstallService(via []string, password string) (proto.ServiceInstalled, error)
}

// NamespaceAPI manages namespaces.
type NamespaceAPI interface {
	// Namespaces lists every namespace, local and remote.
	Namespaces() ([]proto.Namespace, error)
	// CreateNamespace makes a new, empty local namespace.
	CreateNamespace(name string) (proto.Namespace, error)
	// RenameNamespace renames a namespace on the server that hosts it.
	RenameNamespace(id, name string) error
	// DropNamespace drops a namespace. A local one's sessions move to the default
	// namespace; a remote one is only forgotten.
	DropNamespace(id string) error

	// ShareNamespace shares a local namespace over tailcat, unless it is already,
	// and returns an address of it: a new one each time, which lets in the first
	// machine to connect with it, for a few minutes, and no other.
	ShareNamespace(id string) (string, error)
	// LetInMachines lists the machines let into a shared namespace of this
	// machine, in the order they were.
	LetInMachines(id string) ([]proto.LetInMachine, error)
	// RemoveMachines removes the machines with ids machines from those: each is cut
	// off, and refused from then on.
	RemoveMachines(id string, machines []string) error
	// UnshareNamespace stops sharing a namespace, cutting everyone off.
	UnshareNamespace(id string) error
	// Connect adds the remote namespace shared at addr — another machine's,
	// shown there by /share-namespace — and returns it.
	Connect(addr string) (proto.Namespace, error)
	// Ping is how the machine of namespace id, which lives on another one, is
	// reached right now, and the round trip to it: it is connected first when it
	// isn't, and an error says it doesn't answer.
	Ping(id string) (proto.Link, error)
}

// PassAPI has machines connect what another has connected (see
// /pass-namespaces).
type PassAPI interface {
	// Machine asks a machine which it is and what it has connected from other
	// machines: this machine, or the one at the end of path via — the
	// namespaces to go through, each connected on the machine of the one
	// before it.
	Machine(via []string) (proto.Machine, error)
	// PassNamespace has the machine at the end of path p.To connect namespace
	// p.ID, which the one at the end of p.From has; either is this machine
	// with no path. already reports that it had it connected.
	PassNamespace(p proto.Pass) (already bool, err error)
}

// SessionAPI manages sessions.
type SessionAPI interface {
	// Sessions lists the sessions in namespace ns, or every session for
	// proto.AllNamespaces — this machine's and the connected namespaces'.
	// Sessions whose process has died are removed first.
	Sessions(ns string) ([]proto.Session, error)
	// Session looks one session up.
	Session(ns, id string) (proto.Session, error)
	// ProposeName suggests a unique name for a new session in ns started in cwd.
	ProposeName(ns, cwd string) (string, error)
	// CreateSession starts a new session and returns it once its shell runs.
	CreateSession(req proto.CreateSession) (proto.Session, error)
	// RenameSession changes a session's name, which must stay unique in its
	// namespace. The session keeps running.
	RenameSession(ns, id, name string) error
	// KillSession ends a session: its shell is terminated and its files removed.
	KillSession(ns, id string) error
	// ClearHistory wipes a session's recorded history. The session keeps running.
	ClearHistory(ns, id string) error
	// SwitchSession asks the relay attached to session from — the one a tm inside
	// it was launched from — to move to the target session.
	SwitchSession(from string, to proto.SwitchTarget) error
	// Reap restarts the sessions whose process has died, and reports how many it
	// couldn't: those are stopped (see proto.Session.Stopped).
	Reap() (int, error)
	// Status is what /status shows, with the rows of namespace ns.
	Status(ns string, links proto.Links) (proto.Status, error)
}

// StreamAPI opens the streams that carry a session's terminal.
type StreamAPI interface {
	// Attach opens an attach stream to a session: the Attach frame is sent, and
	// the session's output and control frames follow on the returned connection.
	Attach(ns, id string, att proto.Attach) (*proto.Conn, error)
	// History opens a session's recorded history: its log, then what its screen
	// shows now.
	History(ns, id string) (io.ReadCloser, error)
	// HistoryTail opens the recent end of that history — the last tail bytes of
	// the log, then the screen — for a session too far away to wait for all of
	// it. partial reports that older history was left out.
	HistoryTail(ns, id string, tail int) (hist io.ReadCloser, partial bool, err error)
	// Copy opens a copy stream to the machine of connected namespace req.NS
	// (see proto.KindCopy), returning it once that machine accepted the copy:
	// an upload is then sent on it and a download received (see transfer).
	Copy(req proto.CopyReq) (*proto.Conn, proto.CopyStat, error)
}
