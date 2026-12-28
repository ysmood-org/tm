package tui

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /inspect-namespace pages how one namespace is doing, where /status is about
// tm as a whole: which machine it is on and how that is reached, whether it is
// shared, and its sessions. The namespace is picked from a list, which stays
// open, its header saying so, while the server is asked — in the background,
// since one of another machine may have to be connected first. Esc leaves the
// list, and what is learned after that is dropped. Ctrl-I in /use-namespace's
// list does the same from there. Leaving the page goes back to the list.

// The rows the pages about a namespace, a session and tm as a whole share.
const (
	rowName    = "name"
	rowState   = "state"
	rowMachine = "machine"
	rowDisk    = "disk usage"
)

// inspected carries how namespace id is doing back from the background.
type inspected struct {
	id  string
	ns  client.Inspection
	err error
}

// inspectNamespace asks how the namespace picked is doing.
func (m Model) inspectNamespace(p nsPayload) (tea.Model, tea.Cmd) {
	if m.inspecting == p.id {
		return m, nil // asked already
	}

	m.inspecting = p.id
	m.status = "asking about " + p.label + ellipsis
	api := m.api

	return m, patient(func() tea.Msg {
		ns, err := client.Inspect(api, p.id)

		return inspected{id: p.id, ns: ns, err: err}
	})
}

// onInspected pages what was learned of the namespace picked last, while the
// list it was picked from is still open.
func (m Model) onInspected(msg inspected) (tea.Model, tea.Cmd) {
	listed := m.pickFor == pickInspectNamespace || m.pickFor == pickUseNamespace
	if m.mode != modePick || !listed || m.inspecting != msg.id {
		return m, nil
	}

	m.inspecting = ""

	if msg.err != nil {
		m.status = msg.err.Error()

		return m, nil
	}

	// It may be called something else since the list opened, and the cursor may
	// have moved on from it.
	m.namespaces()
	m.noteCursor(nsKey(msg.id))

	return m.page(m.viewInspection(msg.ns, time.Now()), m.here())
}

// NamespacePage is the page /inspect-namespace shows, for a command that
// prints it (see StatusPage).
func NamespacePage(api client.API, n client.Inspection, current string, width int) string {
	m := New(api)
	m.setSize(width, 0)
	m.curSessionID = current

	return m.viewInspection(n, time.Now())
}

// viewInspection renders the /inspect-namespace page: what there is to say of
// the namespace, then a table of its sessions, as /status has it.
func (m Model) viewInspection(n client.Inspection, now time.Time) string {
	m.stats = stats{ns: n.ID, nsLabel: m.nsLabel(n.ID), rows: m.statRows(n.Sessions)}

	rows := [][2]string{{rowName, n.Name}, {"id", n.ID}}
	if n.Default {
		rows = append(rows, [2]string{"default", "yes, it can't be dropped"})
	}

	if n.Remote() {
		rows = append(rows, [2]string{rowMachine, n.Host}, [2]string{"added", ago(n.CreatedAt, now)})
		rows = append(rows, linkRows(n, now)...)
	} else {
		rows = append(rows, [2]string{rowMachine, "this one"}, [2]string{"created", ago(n.CreatedAt, now)})
		rows = append(rows, shareRows(n)...)
	}

	const unknown = "not known: its machine can't be reached"

	sessions, disk := unknown, unknown

	if n.Reached() {
		running := m.stats.running()
		sessions, disk = strconv.Itoa(running)+" running", humanBytes(n.Disk)

		if stopped := len(m.stats.rows) - running; stopped > 0 {
			sessions += ", " + strconv.Itoa(stopped) + " stopped"
		}
	}

	rows = append(rows, [2]string{"sessions", sessions}, [2]string{rowDisk, disk})

	var b strings.Builder

	m.writeSection(&b, "Namespace "+m.stats.nsLabel, rows)
	writePeers(&b, n.Peers, now)
	m.writeSessions(&b, "Sessions", now)

	return m.box("tm - namespace", []string{b.String()})
}

// linkRows is how the machine of a namespace that lives on another one is
// reached, or why it isn't: only what is known has a row.
func linkRows(n client.Inspection, now time.Time) [][2]string {
	if n.State != "" {
		return [][2]string{{"connection", n.State}}
	}

	conn := "connected"
	if !n.Since.IsZero() {
		conn += " " + ago(n.Since, now)
	}

	if n.Path != "" {
		conn += ", " + linkPath(n.Link)
	}

	rows := [][2]string{{"connection", conn}}

	if n.RTT > 0 {
		rows = append(rows, [2]string{"round trip", roundTrip(n.RTT)})
	}

	if n.Relay != "" {
		rows = append(rows, [2]string{"relay", n.Relay})
	}

	if n.Sent+n.Received > 0 {
		rows = append(rows, trafficRow(n.Sent, n.Received))
	}

	return rows
}

// trafficRow is how much went to another machine, and came from it.
func trafficRow(sent, received int64) [2]string {
	return [2]string{"traffic", humanBytes(sent) + " sent, " + humanBytes(received) + " received"}
}

// shareRows is whether a namespace of this machine is shared, and with how
// many machines.
func shareRows(n client.Inspection) [][2]string {
	if !n.Shared {
		return [][2]string{{"shared", "no"}}
	}

	rows := [][2]string{{"shared", strings.TrimSuffix("yes, "+n.State, ", ")}}

	if n.Relay != "" {
		rows = append(rows, [2]string{"relay", n.Relay})
	}

	return append(rows, [2]string{"let in", count(n.LetIn, "machine") + ", " + strconv.Itoa(len(n.Peers)) + " connected"})
}

// writePeers writes the table of the machines connected to a shared namespace,
// if any: what each is called, how it is reached, for how long it has been
// connected, and what went to it and came from it.
func writePeers(b *strings.Builder, peers []proto.Peer, now time.Time) {
	if len(peers) == 0 {
		return
	}

	list := make([]proto.LetInMachine, 0, len(peers))
	for _, p := range peers {
		list = append(list, proto.LetInMachine{ID: p.ID, Name: p.Name})
	}

	names := client.MachineNames(list)
	cells := [][]string{{rowName, colReached, "for", "sent", "received"}}

	for _, p := range peers {
		cells = append(cells, []string{
			names[p.ID], cmp.Or(linkPath(p.Link), "-"), uptime(p.Since, now), humanBytes(p.Sent), humanBytes(p.Received),
		})
	}

	b.WriteString(table("Connected machines", cells, "for", "sent", "received") + "\n\n")
}

// ago is how long ago t was (see uptime).
func ago(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}

	return uptime(t, now) + " ago"
}

// /inspect-session pages how one session is doing, picked from the sessions
// of the namespace the menu is in, as /history's is, or with Ctrl-I on the main
// menu. Leaving the page goes back to where it was picked.

// inspectSession pages how the session picked is doing. The server is asked how
// its namespace is doing too, which has it look at the machines of all that are
// connected (see proto.Status), so with any of those it may take a while for a
// session of this machine as well.
func (m Model) inspectSession(p sessPayload) (tea.Model, tea.Cmd) {
	api := m.api

	return m.look(len(m.remotes()) > 0, "asking about "+p.label, func() answer {
		s, err := client.InspectSession(api, p.ns, p.id)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = err.Error()

				return m, nil
			}

			return m.page(m.viewSessionInspection(s, time.Now()), m.here())
		}
	})
}

// SessionPage is the page /inspect-session shows, for a command that prints
// it (see StatusPage).
func SessionPage(api client.API, s client.SessionInspection, current string, width int) string {
	m := New(api)
	m.setSize(width, 0)
	m.curSessionID = current

	return m.viewSessionInspection(s, time.Now())
}

// viewSessionInspection renders the /inspect-session page: one section, a row
// for each thing known of the session.
func (m Model) viewSessionInspection(s client.SessionInspection, now time.Time) string {
	machine := "this one"
	if s.Remote() {
		machine = s.Host
	}

	rows := [][2]string{
		{rowName, s.Name}, {"id", s.ID}, {rowState, m.sessionState(s.Session)},
		{"namespace", m.nsLabel(s.Namespace)}, {rowMachine, machine},
	}

	if s.Forward != nil {
		rows = append(rows, [2]string{
			"forwards", forward.DescribeFull(*s.Forward, m.thisMachine(), m.forwardPeer(s.Session)),
		})

		if s.Traffic != nil {
			rows = append(rows, trafficRow(s.Traffic.Sent, s.Traffic.Received))
		}
	} else {
		rows = append(rows, [2]string{"shell", cmp.Or(s.Shell, "-")}, [2]string{"directory", cmp.Or(s.Cwd, "-")})
	}

	if s.Stopped == "" {
		rows = append(rows, [2]string{"processes", processes(s.Session)})
	}

	rows = append(rows, [2]string{"started", ago(s.CreatedAt, now)})

	if !s.RestartedAt.IsZero() {
		rows = append(rows, [2]string{"restarted", ago(s.RestartedAt, now) + ", after its worker died"})
	}

	// What one of another machine holds is on that machine's disk.
	if s.Peer == "" {
		rows = append(rows, [2]string{rowDisk, humanBytes(s.Disk)})
	}

	var b strings.Builder

	m.writeSection(&b, "Session "+s.Label, rows)

	return m.box("tm - session", []string{strings.TrimRight(b.String(), "\n")})
}

// sessionState is whether s runs, and what else there is to say of that.
func (m Model) sessionState(s proto.Session) string {
	switch {
	case s.Stopped != "":
		return "stopped: " + s.Stopped + "; attaching to it tries again"
	case s.Incompatible:
		return "running, started by an older tm: it can only be killed"
	case s.ID == m.curSessionID:
		return "running, the current one"
	}

	return "running"
}

// processes is the session's worker and what it runs, as far as they are
// known: its shell, or, for one that forwards a port, the proxy that does.
func processes(s proto.Session) string {
	out := "worker pid " + strconv.Itoa(s.PID)

	child := "shell"
	if s.Forward != nil {
		child = "proxy"
	}

	if s.ShellPID > 0 {
		out += ", " + child + " pid " + strconv.Itoa(s.ShellPID)
	}

	return out
}
