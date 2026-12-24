package client

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// This file looks at one namespace or one session: how it is doing, for the
// menu's /inspect-namespace and /inspect-session, and `tm namespace inspect`
// and `tm session inspect`.

// settleWait bounds how long a namespace of another machine is waited for
// while it is still connecting.
const settleWait = 20 * time.Second

// Settle returns namespace id once it is known how it is doing: at once for
// one of this machine, and for one of another once it is connected — its State
// is empty then — or can't be. The server connects such a namespace when
// something needs it, which this does, and lets go of it when nothing has for
// a while. One still connecting after settleWait is returned as it is.
func Settle(api interface {
	NamespaceAPI
	SessionAPI
}, id string,
) (proto.Namespace, error) {
	for deadline := time.Now().Add(settleWait); ; time.Sleep(50 * time.Millisecond) {
		ns, err := namespaceByID(api, id)
		if err != nil || !ns.IsRemote() {
			return ns, err
		}

		// Asking for its sessions is what has the server connect it.
		_, _ = api.Sessions(id)

		if ns, err = namespaceByID(api, id); err != nil {
			return ns, err
		}

		waiting := ns.State == proto.StateConnecting || ns.State == proto.StateIdle
		if !waiting || time.Now().After(deadline) {
			return ns, nil
		}
	}
}

// errNamespaceGone is asking after a namespace that was dropped.
var errNamespaceGone = errors.New("the namespace is gone")

func namespaceByID(api NamespaceAPI, id string) (proto.Namespace, error) {
	list, err := api.Namespaces()
	if err != nil {
		return proto.Namespace{}, err
	}

	for _, ns := range list {
		if ns.ID == id {
			return ns, nil
		}
	}

	return proto.Namespace{}, errNamespaceGone
}

// Inspection is how one namespace is doing. It never holds the namespace's
// address.
type Inspection struct {
	// StatusNamespace is what /status says of it: its State is how it is doing,
	// when there is something to say — one of another machine is connected
	// without — and its Host is empty for one of this machine.
	proto.StatusNamespace

	// Default marks the namespace tm starts in, and Shared one of this machine
	// that others can connect.
	Default bool `json:"default,omitempty"`
	Shared  bool `json:"shared,omitempty"`
	// CreatedAt is when it was made, or, for one of another machine, when it
	// was connected here.
	CreatedAt time.Time `json:"createdAt"`
	// Sessions are its sessions, and Disk what they hold on the disk of the
	// machine they run on.
	Sessions []proto.StatusRow `json:"sessions"`
	Disk     int64             `json:"disk"`
}

// Remote reports whether the namespace lives on another machine.
func (n Inspection) Remote() bool { return n.Host != "" }

// Reached reports whether what the namespace holds is known: it is on this
// machine, or connected.
func (n Inspection) Reached() bool { return !n.Remote() || n.State == "" }

// Inspect looks at namespace id, connecting it first when it lives on another
// machine. One that can't be reached is no error: its State says so.
func Inspect(api interface {
	NamespaceAPI
	SessionAPI
}, id string,
) (Inspection, error) {
	ns, err := Settle(api, id)
	if err != nil {
		return Inspection{}, err
	}

	st, err := api.Status(id, proto.LinksOwn)
	if err != nil {
		return Inspection{}, err
	}

	n := Inspection{
		ID: ns.ID, Name: ns.Name, State: ns.State,

		Default: ns.Default, Shared: ns.Shared, CreatedAt: ns.CreatedAt,
		Sessions: append([]proto.StatusRow{}, st.Rows...),
	}

	for _, r := range slices.Concat(st.Remotes, st.Shared) {
		if r.ID == id {
			n.StatusNamespace = r
		}
	}

	if ns.IsRemote() {
		// A machine that didn't say its name is another one all the same.
		n.Host = cmp.Or(ns.Remote.Host, "unknown")
	}

	for _, r := range n.Sessions {
		n.Disk += r.Disk
	}

	return n, nil
}

// SessionInspection is how one session is doing, for the menu's
// /inspect-session and `tm session inspect`.
type SessionInspection struct {
	// Session is the session, its Cwd where its shell works now.
	proto.Session

	// Label is the session's name as the lists show it, and NamespaceName that
	// of its namespace.
	Label         string `json:"label"`
	NamespaceName string `json:"namespaceName"`
	// Host is the machine the session runs on: empty for this one, as for one
	// that forwards a port, which runs here whatever namespace it is in, but
	// one another machine said it forwards through this one (see Peer).
	Host string `json:"host,omitempty"`
	// Disk is what the session's directory holds: mostly its history log.
	Disk int64 `json:"disk"`
}

// Remote reports whether the session runs on another machine.
func (s SessionInspection) Remote() bool { return s.Host != "" }

// InspectSession looks at session id of namespace ns. What it asks of another
// machine it asks at once: the session, and what the namespace holds.
func InspectSession(api interface {
	NamespaceAPI
	SessionAPI
}, ns, id string,
) (SessionInspection, error) {
	status := askStatus(api, ns)

	sess, err := api.Session(ns, id)
	if err != nil {
		return SessionInspection{}, err
	}

	all, err := api.Namespaces()
	if err != nil {
		return SessionInspection{}, err
	}

	at := slices.IndexFunc(all, func(n proto.Namespace) bool { return n.ID == sess.Namespace })
	if at < 0 {
		return SessionInspection{}, errNamespaceGone
	}

	space := all[at]

	s := SessionInspection{Session: sess, NamespaceName: DisplayNames(all)[sess.Namespace]}

	switch {
	case sess.Peer != "":
		// Another machine runs it, and said so (see proto.Session.Peer).
		s.Host = sess.Peer
	case space.IsRemote() && sess.Forward == nil:
		s.Host = cmp.Or(space.Remote.Host, "unknown")
	}

	list, err := api.Sessions(sess.Namespace)
	if err != nil {
		return SessionInspection{}, err
	}

	s.Label = cmp.Or(SessionNames(list)[id], sess.Name)

	if ns != sess.Namespace { // it moved, its own namespace being dropped
		status = askStatus(api, sess.Namespace)
	}

	st, err := status()
	if err != nil {
		return SessionInspection{}, err
	}

	for _, r := range st.Rows {
		if r.ID == id {
			s.Disk = r.Disk
		}
	}

	return s, nil
}

// askStatus asks what namespace ns holds in the background, and returns what
// waits for the answer. No link is measured for it.
func askStatus(api SessionAPI, ns string) (wait func() (proto.Status, error)) {
	type answer struct {
		st  proto.Status
		err error
	}

	got := make(chan answer, 1)

	go func() {
		st, err := api.Status(ns, proto.LinksNone)
		got <- answer{st, err}
	}()

	return func() (proto.Status, error) {
		a := <-got

		return a.st, a.err
	}
}
