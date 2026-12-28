package proto

import "time"

// AllNamespaces is the virtual namespace id that matches every session: this
// machine's, and those of the namespaces connected from other machines. It is a
// view, not a namespace: it has no directory and no sessions of its own.
const AllNamespaces = "*"

// Session describes one shell session.
type Session struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Namespace is the id (a UUID) of the namespace the session belongs to, not
	// its name, so renaming a namespace touches no session.
	Namespace string `json:"namespace"`
	PID       int    `json:"pid"`
	// ShellPID is the session's shell process, a child of the worker (PID); 0
	// until the worker records it.
	ShellPID int    `json:"shellPid,omitempty"`
	Shell    string `json:"shell"`
	// Cwd is where the session's shell started, as stored. A server's session
	// listings replace it with where the shell — or the program it runs in the
	// foreground — is working now, when that can be read (see proc.ForegroundCwd).
	Cwd string `json:"cwd"`
	// Home is the home directory of the user the session runs as, on its own
	// machine, when Cwd is in it, in the form Cwd has it: with symlinks
	// resolved or not. A server's session listings set it, so another machine
	// can show it as "~"; it is never stored.
	Home      string    `json:"home,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// RestartedAt is when the server last restarted the session after its worker
	// died without ending it (see server.Core.Reap); zero if it never has.
	RestartedAt time.Time `json:"restartedAt,omitzero"`
	// Stopped is why the session has no worker: the server couldn't restart it
	// after its worker died. It keeps its history, and attaching to it tries
	// again. Empty for a session that runs.
	Stopped string `json:"stopped,omitempty"`
	// Incompatible marks a session whose worker speaks another worker protocol:
	// an older tm started it, so it can only be killed.
	Incompatible bool `json:"incompatible,omitempty"`
	// Forward is set for a session that forwards a port to or from the machine
	// of its namespace, one connected from another machine, in place of
	// running a shell (see forward.go). The session itself is this machine's.
	Forward *Forward `json:"forward,omitempty"`
	// Traffic is what such a session has carried since it was created, as the
	// machine it is asked of sees it; nil when that isn't known, as with a proxy
	// or a machine whose tm is from before it was counted. A server's session
	// listings set it; it is never stored with the session.
	Traffic *Traffic `json:"traffic,omitempty"`
	// Peer is the machine that runs a session another machine told this one
	// of: one that forwards a port to or from this machine through a namespace
	// shared from here (see OpForwardsAnnounce), whose Forward is as this
	// machine sees it. Such a session can be looked at here, and nothing more.
	Peer string `json:"peer,omitempty"`
}

// CountRunning is how many of list run on the machine that lists them, which a
// stopped session doesn't (see Session.Stopped), nor one another machine runs
// (see Session.Peer).
func CountRunning(list []Session) int {
	n := 0

	for _, s := range list {
		if s.Stopped == "" && s.Peer == "" {
			n++
		}
	}

	return n
}

// Namespace groups sessions. Its id is a UUID that stays the same on every
// machine that sees it; its name is only a label, unique among a server's local
// namespaces and changeable at any time.
type Namespace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Default marks the namespace tm starts in. Exactly one local namespace has it,
	// and it can't be dropped.
	Default   bool      `json:"default"`
	CreatedAt time.Time `json:"createdAt"`
	// Shared is set on a local namespace whose tailcat listener should be up.
	Shared bool `json:"shared"`
	// Remote is set when the namespace lives on another machine's server.
	Remote *Remote `json:"remote,omitempty"`

	// Reach is where a shared namespace is reached, as its server says it to a
	// machine let into it, and to no other. It is never stored: the machine
	// keeps it as its Remote.
	Reach *Reach `json:"reach,omitempty"`

	// State is how a shared or remote namespace is doing right now, as the
	// server reports it; empty when there is nothing to say. It is never stored.
	State string `json:"state,omitempty"`
	// Sessions is how many sessions a remote namespace runs while connected,
	// as the server last heard; 0 when it isn't — it isn't brought up to count
	// them. It is never stored.
	Sessions int `json:"sessions,omitempty"`
}

// Namespace states (see Namespace.State).
const (
	// StateStarting: a shared namespace's listener is coming up.
	StateStarting = "starting"
	// StateLettingIn: a shared namespace lets in the first machine to connect
	// with the address last shown, for a few minutes after it was.
	StateLettingIn = "letting a machine in"
	// StateConnecting: a remote namespace's tunnel is coming up.
	StateConnecting = "connecting"
	// StateOffline: a remote namespace can't be reached.
	StateOffline = "offline"
	// StateIdle: a remote namespace isn't connected, as nothing needs it: it
	// connects when something does.
	StateIdle = "idle"
)

// Machine is a machine as it tells of itself to one that would pass
// namespaces to it, or on from it.
type Machine struct {
	// ID tells the machine from every other: the id of its default namespace,
	// which each installation has one of. Host is its hostname.
	ID   string `json:"id"`
	Host string `json:"host"`
	// Connected is the namespaces it has connected from other machines, with
	// how each is doing there and without its address.
	Connected []Namespace `json:"connected,omitempty"`
}

// Pass is one namespace to pass to a machine (see OpNamespacesPass).
type Pass struct {
	// ID, Name and Host are the namespace: its id, and what it is called on
	// which host, as the machine that has it knows.
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
	// From is the path to the machine that has the namespace, and To the one
	// to the machine that is to connect it; empty, it is this machine.
	From []string `json:"from,omitempty"`
	To   []string `json:"to,omitempty"`
}

// Upgraded is what a machine answers when asked to upgrade its tm (see
// OpServerUpgrade): the release it was, and the one it is now — the same one
// when it was the latest already. With a newer one, its server restarts once
// it has answered.
type Upgraded struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Setting is one of a machine's settings, as it is set there (see package
// settings).
type Setting struct {
	Name string `json:"name"`
	// Value is what it is set to, empty when it has its default, which Default
	// says.
	Value   string `json:"value"`
	Default string `json:"default"`
	Usage   string `json:"usage"`
}

// Configured is what a machine answers when it was asked to set a setting: what
// that was and is now, empty for its default. They are the same when there was
// nothing to change.
type Configured struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ServiceState is how tm's login service stands on a machine (see
// OpServiceState).
type ServiceState struct {
	Installed bool `json:"installed"`
	// OutOfDate says that it isn't as it would be installed now: it was from a tm
	// since moved, or of another version, or with another environment, or it no
	// longer starts by itself.
	OutOfDate bool `json:"outOfDate,omitempty"`
	// LingerOff says that it runs the server only from the user's login to their
	// logout, as lingering is off for them there (Linux only).
	LingerOff bool `json:"lingerOff,omitempty"`
}

// When a login service starts the server (see ServiceInstalled.StartsAt).
const (
	AtLogin = "login"
	AtBoot  = "boot"
)

// ServiceInstalled is what a machine answers when it was asked to install tm's
// login service (see OpServiceInstall).
type ServiceInstalled struct {
	// Already says that it was installed before, as it is now, and nothing
	// changed.
	Already bool `json:"already,omitempty"`
	// Waits says why it isn't installed yet: lingering has to be turned on first.
	Waits string `json:"waits,omitempty"`
	// StartsAt is when the service starts the server: AtLogin or AtBoot.
	StartsAt string `json:"startsAt,omitempty"`
	// LingerOff is ServiceState's: it couldn't be turned on. User is then who it
	// is off for, and Sudo says that sudo there takes their password for it, which
	// Args.Password gives. Refused is what it said to the one it was given.
	LingerOff bool   `json:"lingerOff,omitempty"`
	User      string `json:"user,omitempty"`
	Sudo      bool   `json:"sudo,omitempty"`
	Refused   string `json:"refused,omitempty"`
}

// Offer is what a machine answers about a namespace another would have it
// connect (see OpNamespacesOffer).
type Offer struct {
	ID string `json:"id"`
	// Key is the public half of the key the machine will connect the
	// namespace with, for its machine to let in; empty when it won't connect
	// it: it is its Own, or it has it connected Already.
	Key     string `json:"key,omitempty"`
	Own     bool   `json:"own,omitempty"`
	Already bool   `json:"already,omitempty"`
}

// Remote locates a namespace hosted by another server.
type Remote struct {
	// Addr is the namespace's lasting tailcat address, by which the machines let
	// in reach it, and which the namespace's server says as it lets one in (see
	// Reach). It is a secret: it is stored 0600 and never logged.
	Addr string `json:"addr"`
	// RelayAddr is the namespace's address on the relays its machine is set to
	// use first (its relay setting), empty when it has none: it is tried before
	// Addr, which stays the fallback. The namespace's server says it once the
	// namespace is connected (see Reach), and it is as secret as Addr.
	RelayAddr string `json:"relayAddr,omitempty"`
	// Relay is what the relay region of RelayAddr is called, as in "Tokyo (tok)",
	// which the address doesn't say. Empty when its machine's tm is from before it
	// said so.
	Relay string `json:"relay,omitempty"`
	// Host is the remote server's hostname, from its hello reply.
	Host string `json:"host"`
}

// Reach is the addresses of a shared namespace: on the default relays, and, when
// its machine is set to use others first, on those (see Remote).
type Reach struct {
	Addr      string `json:"addr,omitempty"`
	RelayAddr string `json:"relayAddr,omitempty"`
	Relay     string `json:"relay,omitempty"`
}

// IsRemote reports whether the namespace lives on another server.
func (n Namespace) IsRemote() bool { return n.Remote != nil }

// CreateSession asks for a new session. The shell starts in Cwd with Env and
// Shell when they are set — a local client sends its own, so the session looks
// like it was started from the terminal that created it.
type CreateSession struct {
	// ID picks the new session's id; empty, the server makes a random one.
	ID    string   `json:"id,omitempty"`
	NS    string   `json:"ns"`
	Name  string   `json:"name"`
	Cwd   string   `json:"cwd,omitempty"`
	Env   []string `json:"env,omitempty"`
	Shell string   `json:"shell,omitempty"`
	// Forward makes the session one that forwards a port (see
	// Session.Forward): NS is then a namespace connected from another machine,
	// and the session runs on this one.
	Forward *Forward `json:"forward,omitempty"`
}

// Status is what /status shows: tm as a whole, then the sessions of one
// namespace.
type Status struct {
	// Sessions and Namespaces count across every local namespace, and Disk is
	// everything under the home, so the overview describes tm as a whole however
	// the menu is filtered.
	Sessions   int    `json:"sessions"`
	Namespaces int    `json:"namespaces"`
	Disk       int64  `json:"disk"`
	Home       string `json:"home"`
	// Sockets is the socket directory; empty where there is none (Windows).
	Sockets string `json:"sockets"`
	// Rows are the sessions of the namespace asked about.
	Rows []StatusRow `json:"rows"`

	// ServerPID and ServerStarted are the server process's id and start time.
	ServerPID     int       `json:"serverPid,omitempty"`
	ServerStarted time.Time `json:"serverStarted"`

	// NoFullDiskAccess is Access.NoFullDisk, for this machine's own clients.
	NoFullDiskAccess bool `json:"noFullDiskAccess,omitempty"`

	// Shared and Remotes are the namespaces this server shares, and the remote
	// ones it has connected — never with their addresses.
	Shared  []StatusNamespace `json:"shared,omitempty"`
	Remotes []StatusNamespace `json:"remotes,omitempty"`
}

// Access is what the server's machine lets the server — and so every
// session, which the machine holds the server to account for — reach.
type Access struct {
	// NoFullDisk is set on macOS when the server lacks Full Disk Access: the
	// first program in a session to touch a folder macOS guards has macOS ask,
	// on the machine's own screen, whether tm may, and hangs until it is
	// answered.
	NoFullDisk bool `json:"noFullDisk,omitempty"`
	// Exe is the server's binary, the one access is given to.
	Exe string `json:"exe,omitempty"`
}

// The paths a machine is reached by (see Link.Path).
const (
	PathDirect  = "direct"
	PathRelayed = "relayed"
)

// Link is how a machine is reached over tailcat: the one a connected namespace
// lives on, or one connected to a namespace shared here.
type Link struct {
	// Path is "direct" or "relayed", and Via the ip:port the machine is reached
	// at directly, as this one sees it, or the relay's region (see
	// StatusNamespace.Relay).
	Path string `json:"path,omitempty"`
	Via  string `json:"via,omitempty"`
	// RTT is the round trip over that path; 0 when it wasn't measured.
	RTT time.Duration `json:"rtt,omitempty"`
	// Since is when it connected, and Sent and Received the bytes since: of
	// tm's streams, compressed, for a connected namespace, and of the tunnel
	// that carries them for a machine connected here.
	Since    time.Time `json:"since,omitzero"`
	Sent     int64     `json:"sent,omitempty"`
	Received int64     `json:"received,omitempty"`
}

// StatusNamespace is a shared or remote namespace in /status.
type StatusNamespace struct {
	// Link is how a remote namespace's machine is reached, while it is
	// connected.
	Link

	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state,omitempty"`
	// Host is a remote namespace's machine.
	Host string `json:"host,omitempty"`
	// Relay is the relay region the namespace is reached through, as in "Tokyo
	// (tok)": machines meet there, and go direct from there when they can. For
	// a shared namespace whose machine has relays of its own set, it says both.
	Relay string `json:"relay,omitempty"`
	// LetIn is how many machines a shared namespace has let in, and Peers how
	// each of those connected now is reached.
	LetIn int    `json:"letIn,omitempty"`
	Peers []Peer `json:"peers,omitempty"`
}

// Peer is a machine connected to a shared namespace: which it is (see
// LetInMachine), and how it is reached.
type Peer struct {
	Link

	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// LetInMachine is a machine that was let into a shared namespace.
type LetInMachine struct {
	// ID tells it from the others: it is made of the key the machine proves who it
	// is with. Name is what it says it is called, which nothing proves; empty until
	// it said so.
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// At is when it was let in, zero when that was before it was noted, and By the
	// id of the machine that had it let in, passing the namespace on (see
	// OpNamespacesLetIn): empty when it was let in from here.
	At time.Time `json:"at,omitzero"`
	By string    `json:"by,omitempty"`
	// Connected is set while it is.
	Connected bool `json:"connected"`
}

// StatusRow is one session in the /status table.
type StatusRow struct {
	Session

	// Disk is what the session's directory holds: mostly its history log.
	Disk int64 `json:"disk"`
}

// Dirs is the directories the user of a machine goes to often, for the
// directory picker of a namespace that lives there. Every one is a directory
// on that machine, in that machine's form.
type Dirs struct {
	// Home is the user's home directory, shown as "~".
	Home string `json:"home"`
	// Recent is the directories sessions were started in lately, most recent
	// first, and Often what zoxide knows, most used first.
	Recent []string `json:"recent,omitempty"`
	Often  []string `json:"often,omitempty"`
}

// DirList is what one directory of a machine holds.
type DirList struct {
	// Path is the directory, absolute: a "~" asked for is the home directory.
	Path string `json:"path"`
	// Dirs is the names of its subdirectories, a link to a directory among
	// them, and Files of everything else.
	Dirs  []string `json:"dirs,omitempty"`
	Files []string `json:"files,omitempty"`
	// More says the directory holds more than is listed.
	More bool `json:"more,omitempty"`
}
