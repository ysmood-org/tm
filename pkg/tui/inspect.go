package tui

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
)

// /inspect-namespace pages how one namespace is doing, where /status is about
// tm as a whole: which machine it is on and how that is reached, whether it is
// shared, and its sessions. The namespace is picked from a list, which stays
// open, its header saying so, while the server is asked — in the background,
// since one of another machine may have to be connected first. Esc leaves the
// list, and what is learned after that is dropped.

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

	return m, func() tea.Msg {
		ns, err := client.Inspect(api, p.id)

		return inspected{id: p.id, ns: ns, err: err}
	}
}

// onInspected pages what was learned of the namespace picked last, while the
// list it was picked from is still open.
func (m Model) onInspected(msg inspected) (tea.Model, tea.Cmd) {
	if m.mode != modePick || m.pickFor != pickInspectNamespace || m.inspecting != msg.id {
		return m, nil
	}

	m.inspecting = ""

	if msg.err != nil {
		m.status = msg.err.Error()

		return m, nil
	}

	m.namespaces() // it may be called something else since the list opened

	return m.page(m.viewInspection(msg.ns, time.Now()))
}

// NamespacePage is the page /inspect-namespace shows, for a command that
// prints it (see StatusPage).
func NamespacePage(api client.API, n client.Inspection, current string, width int) string {
	m := New(api)
	m.setWidth(width)
	m.curSessionID = current

	return m.viewInspection(n, time.Now())
}

// viewInspection renders the /inspect-namespace page: what there is to say of
// the namespace, then a table of its sessions, as /status has it.
func (m Model) viewInspection(n client.Inspection, now time.Time) string {
	m.stats = stats{ns: n.ID, nsLabel: m.nsLabel(n.ID), rows: m.statRows(n.Sessions)}

	rows := [][2]string{{"name", n.Name}, {"id", n.ID}}
	if n.Default {
		rows = append(rows, [2]string{"default", "yes, it can't be dropped"})
	}

	if n.Remote() {
		rows = append(rows, [2]string{"machine", n.Host}, [2]string{"added", ago(n.CreatedAt, now)})
		rows = append(rows, linkRows(n, now)...)
	} else {
		rows = append(rows, [2]string{"machine", "this one"}, [2]string{"created", ago(n.CreatedAt, now)})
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

	rows = append(rows, [2]string{"sessions", sessions}, [2]string{"disk usage", disk})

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
		rows = append(rows, [2]string{"traffic", humanBytes(n.Sent) + " sent, " + humanBytes(n.Received) + " received"})
	}

	return rows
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
// if any: how each is reached, for how long it has been connected, and what
// went to it and came from it. A machine doesn't say what it is called.
func writePeers(b *strings.Builder, peers []proto.Link, now time.Time) {
	if len(peers) == 0 {
		return
	}

	th := styles()
	cells := [][]string{{"reached", "for", "sent", "received"}}

	for _, p := range peers {
		cells = append(cells, []string{
			cmp.Or(linkPath(p), "-"), uptime(p.Since, now), humanBytes(p.Sent), humanBytes(p.Received),
		})
	}

	lines := columns(cells, func(col int) bool { return col > 0 })
	lines[0] = th.dim.Render(lines[0])

	b.WriteString(th.session.Render("Connected machines") + "\n  " + strings.Join(lines, "\n  ") + "\n\n")
}

// ago is how long ago t was (see uptime).
func ago(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}

	return uptime(t, now) + " ago"
}
