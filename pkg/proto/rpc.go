package proto

import "encoding/json"

// Request is an rpc call: Op names it and Args carries its arguments. ID
// matches the Reply to it.
type Request struct {
	ID   uint64          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Reply answers the Request with the same ID: its Result, or Error.
type Reply struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Event is pushed to an rpc stream that subscribed (OpSubscribe): something
// changed, and the client refetches what it shows.
type Event struct {
	// Kind is EventSessions or EventNamespaces.
	Kind string `json:"kind"`
	// NS is the namespace it is about, when that is known: whose sessions
	// changed, or whose state. Empty, it may be any.
	NS string `json:"ns,omitempty"`
	// Reason is the Bye's reason, when Kind is EventBye.
	Reason string `json:"reason,omitempty"`
}

// Event kinds.
const (
	// EventSessions: a session in Event.NS was added, removed or renamed.
	EventSessions = "sessions"
	// EventNamespaces: a namespace was added, removed, renamed, or changed state.
	EventNamespaces = "namespaces"
	// EventBye: the server closed the rpc stream on purpose (see Event.Reason).
	// The client makes it up when the Bye arrives; no server sends it.
	EventBye = "bye"
)

// Rpc operations.
const (
	OpSubscribe = "subscribe"
	// OpWatch tells the server which namespace the menu of the client on the
	// rpc stream shows: Args.NS, AllNamespaces for every one, none for no
	// menu. That is what keeps a namespace of another machine connected. Only
	// for the machine's own clients.
	OpWatch = "watch"

	// OpNamespacesList lists the namespaces. A machine that asks another's says
	// what it is called (Args.Host), for the other to call it by.
	OpNamespacesList   = "namespaces.list"
	OpNamespacesCreate = "namespaces.create"
	OpNamespacesRename = "namespaces.rename"
	OpNamespacesDrop   = "namespaces.drop"
	// OpNamespacesShare shares a local namespace, unless it is already, and
	// returns an address of it to show, a new one each time, which lets one
	// machine in. OpNamespacesUnshare stops sharing it.
	OpNamespacesShare   = "namespaces.share"
	OpNamespacesUnshare = "namespaces.unshare"
	// OpNamespacesMachines lists the machines let into shared namespace Args.ID
	// (a []LetInMachine), and OpNamespacesRemove removes those with ids Args.IDs:
	// each is cut off, and let in no more. Only for the machine's own clients.
	OpNamespacesMachines = "namespaces.machines"
	OpNamespacesRemove   = "namespaces.remove"
	// OpNamespacesConnect adds the remote namespace shared at Args.Addr.
	OpNamespacesConnect = "namespaces.connect"
	// OpNamespacesPing connects namespace Args.ID of another machine, when it
	// isn't, and measures how its machine is reached (a Link). Only for the
	// machine's own clients.
	OpNamespacesPing = "namespaces.ping"
	// OpNamespacesPass has the machine at the end of path Args.To — this one,
	// with no path — connect namespace Args.ID, called Args.Name on Args.Host,
	// which the machine at the end of path Args.From has: connected, or, when
	// it is this machine, as its own. Only for the machine's own clients. It is
	// made of the three below, each of which may be asked of a machine further
	// on: a request with Args.Via is passed on to the machine of the namespace
	// it starts with, which this machine has connected, with the rest of the
	// path, at most MaxHops namespaces in all.
	OpNamespacesPass = "namespaces.pass"
	// OpNamespacesLetIn lets the machine with public key Args.Key into shared
	// namespace Args.ID for good, and returns the namespace's address. A machine
	// let in itself asks it for another; asked of a machine that only connected
	// the namespace, it is passed on to the one sharing it.
	OpNamespacesLetIn = "namespaces.letin"
	// OpNamespacesOffer asks this machine about namespaces Args.IDs, which the
	// caller would have it connect (a []Offer): whether it has each already,
	// and for one it hasn't, the public half of a key it makes to connect it
	// with. OpNamespacesAdopt then has it connect namespace Args.ID, called
	// Args.Name on Args.Host, at Args.Addr with that key, which the caller had
	// the namespace's machine let in.
	OpNamespacesOffer = "namespaces.offer"
	OpNamespacesAdopt = "namespaces.adopt"
	// OpMachine asks which machine this is, and what it has connected from
	// other machines (a Machine).
	OpMachine = "machine"

	OpSessionsList    = "sessions.list"
	OpSessionsGet     = "sessions.get"
	OpSessionsPropose = "sessions.propose"
	OpSessionsCreate  = "sessions.create"
	OpSessionsRename  = "sessions.rename"
	OpSessionsKill    = "sessions.kill"
	OpSessionsClear   = "sessions.clear"
	OpSessionsSwitch  = "sessions.switch"
	OpSessionsReap    = "sessions.reap"
	// OpSessionsDrive types Args.Drive into session Args.ID (a Driven): see
	// drive.go.
	OpSessionsDrive = "sessions.drive"
	// OpSessionsView asks what the screen of session Args.ID shows now (a
	// string): see MsgView.
	OpSessionsView = "sessions.view"
	// OpSessionsHold tells the server a tm runs inside session Args.ID, until
	// OpSessionsRelease or the end of the rpc stream: the terminals attached to
	// the session pass the menu key through to it (see MsgInnerTM).
	OpSessionsHold    = "sessions.hold"
	OpSessionsRelease = "sessions.release"

	// OpDirsKnown asks for the directories the user of namespace Args.NS's
	// machine goes to often (a Dirs), and OpDirsList for what its directory
	// Args.Cwd holds (a DirList): what the directory picker shows for a
	// namespace on another machine.
	OpDirsKnown = "dirs.known"
	OpDirsList  = "dirs.list"
	// OpPortsList asks for the ports something listens on at namespace
	// Args.NS's machine — this one, with none — each with the process that
	// does (a []Port): what /forward-port lists to forward to.
	OpPortsList = "ports.list"
	// OpForwardsAnnounce is a machine that connected a namespace of this one
	// saying which ports it forwards to or from this machine through it, all
	// of them each time (Args.Forwards, its sessions that do), and what it is
	// called (Args.Name). This machine lists them to its own clients among the
	// namespace's sessions until the machine says otherwise or its connection
	// ends. Only through a shared namespace.
	OpForwardsAnnounce = "forwards.announce"

	OpStatus        = "status"
	OpServerStop    = "server.stop"
	OpServerRestart = "server.restart"
	// OpServerUpgrade has a machine install tm's latest release over the tm
	// its server runs from, and restart the server from it (an Upgraded): the
	// machine at the end of path Args.Via — this one, with no path. It is
	// passed on like the requests of a pass (see OpNamespacesPass).
	OpServerUpgrade = "server.upgrade"
	// OpConfigList asks how a machine's tm is set (a []Setting), and OpConfigSet
	// sets its setting Args.Name to Args.Value, "default" for its default (a
	// Configured): the machine at the end of path Args.Via, as for
	// OpServerUpgrade.
	OpConfigList = "config.list"
	OpConfigSet  = "config.set"
	// OpServiceState asks how tm's login service, which starts a machine's
	// server, stands there (a ServiceState), and OpServiceInstall has the machine
	// install it, with Args.Password for its sudo (a ServiceInstalled): the
	// machine at the end of path Args.Via, as for OpServerUpgrade.
	OpServiceState   = "service.state"
	OpServiceInstall = "service.install"
	// OpServerAccess asks what the server's machine lets the server reach (an
	// Access). Only for the machine's own clients.
	OpServerAccess = "server.access"
)

// MaxHops is the most namespaces a request is passed on through: how far
// from a machine /pass-namespaces looks.
const MaxHops = 5

// Args is the argument object rpc operations share: each reads the fields it
// needs.
type Args struct {
	NS     string         `json:"ns,omitempty"`
	ID     string         `json:"id,omitempty"`
	Name   string         `json:"name,omitempty"`
	Cwd    string         `json:"cwd,omitempty"`
	Addr   string         `json:"addr,omitempty"`
	Host   string         `json:"host,omitempty"`
	Key    string         `json:"key,omitempty"`
	IDs    []string       `json:"ids,omitempty"`
	// Via is the namespaces a request is passed on through, each connected on
	// the machine of the one before it (see OpNamespacesPass); From and To
	// are such paths, to the two machines a pass is between.
	Via  []string `json:"via,omitempty"`
	From []string `json:"from,omitempty"`
	To   []string `json:"to,omitempty"`
	Target *SwitchTarget  `json:"target,omitempty"`
	Create *CreateSession `json:"create,omitempty"`
	Drive  *Drive         `json:"drive,omitempty"`
	// Forwards is what an OpForwardsAnnounce says is forwarded.
	Forwards []Session `json:"forwards,omitempty"`
	// Links is whose links an OpStatus measures.
	Links Links `json:"links,omitempty"`
	// By is the machine a request came from, by its public key, as the server
	// that got it knows it: it is never sent, nor taken from what was. Empty for
	// the machine's own clients.
	By string `json:"-"`
	// Value is what an OpConfigSet sets the setting called Name to.
	Value string `json:"value,omitempty"`
	// Password is the user's on the machine an OpServiceInstall is for, for sudo
	// there. It is never logged, and only asked of a machine connected directly:
	// one in between would read it.
	Password string `json:"password,omitempty"`
}

// Links says which of the connected namespaces' links a Status tells, and
// whether they are measured for it: that takes a round trip to the machine,
// which is waited for.
type Links string

const (
	// LinksAll is every one, as last measured, for /status, which lists them:
	// nothing is asked of their machines, and none is connected for it.
	LinksAll Links = ""
	// LinksOwn is that of the namespace asked about alone, measured now.
	LinksOwn Links = "own"
	// LinksNone is none.
	LinksNone Links = "none"
)
