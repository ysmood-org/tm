package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// stats is the snapshot the /status page shows, taken when it opens (see
// showStatus).
type stats struct {
	// total and namespaces count across every namespace, and disk is everything
	// under the tm home, so the overview describes tm as a whole however the menu
	// is filtered.
	total      int
	namespaces int
	disk       int64
	home       string
	sockets    string // the socket directory; empty where there is none (Windows)

	// ns is the namespace the menu is filtered to (its id), nsLabel how it is
	// shown, and rows its sessions — the same ones the menu lists, so the table
	// reads like the list it came from.
	ns      string
	nsLabel string
	rows    []statRow

	// serverPID and serverStarted describe the server; shared and remotes are
	// the namespaces it shares and the remote ones it has connected.
	serverPID     int
	serverStarted time.Time
	// noDiskAccess is set when a macOS server lacks Full Disk Access.
	noDiskAccess bool
	shared       []proto.StatusNamespace
	remotes      []proto.StatusNamespace
}

// statRow is one session in the /status table.
type statRow struct {
	name    string
	ns      string
	pid     int
	current bool
	stopped bool
	created time.Time
	disk    int64
}

// noDiskAccessHint is what /status says of a macOS server without Full Disk
// Access.
const noDiskAccessHint = "not full: macOS may hang a session's program until it is allowed on this Mac's screen"

// showStatus snapshots the sessions (see stats) and pages them (see
// ActionPage). When the server can't say, the menu stays up with the reason in
// its header.
func (m Model) showStatus() (tea.Model, tea.Cmd) {
	api, ns := m.api, m.ns

	// The sessions of a namespace of another machine are asked of that; the rest
	// is known here.
	return m.look(m.remoteNS(ns) != "", "asking about "+m.nsLabel(ns), func() answer {
		st, err := api.Status(ns, proto.LinksAll)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = err.Error()

				return m, nil
			}

			return m.page(m.statusText(st), m.here())
		}
	})
}

// statusText is the /status page for st, what the server says of the namespace
// the menu is in.
func (m Model) statusText(st proto.Status) string {
	s := stats{
		total:      st.Sessions,
		namespaces: st.Namespaces,
		disk:       st.Disk,
		home:       st.Home,
		sockets:    st.Sockets,
		ns:         m.ns,
		nsLabel:    m.nsLabel(m.ns),

		serverPID:     st.ServerPID,
		serverStarted: st.ServerStarted,
		noDiskAccess:  st.NoFullDiskAccess,
		shared:        st.Shared,
		remotes:       st.Remotes,
	}

	s.rows = m.statRows(st.Rows)
	m.stats = s

	return m.viewStatus(time.Now())
}

// statRows is the sessions in rows as a table shows them.
func (m *Model) statRows(rows []proto.StatusRow) []statRow {
	sessions := make([]proto.Session, 0, len(rows))
	for _, r := range rows {
		sessions = append(sessions, r.Session)
	}

	names := client.SessionNames(sessions)
	out := make([]statRow, 0, len(rows))

	for _, r := range rows {
		out = append(out, statRow{
			name:    names[r.ID],
			ns:      m.nsLabel(r.Namespace),
			pid:     r.PID,
			current: r.ID == m.curSessionID,
			stopped: r.Stopped != "",
			created: r.CreatedAt,
			disk:    r.Disk,
		})
	}

	return out
}

// StatusPage is the page /status shows, for a command that prints it: tm as
// a whole, then the sessions of namespace ns — its id, or
// proto.AllNamespaces — drawn width columns wide. current is the session the
// command runs in, if any, which the page marks.
func StatusPage(api client.API, ns, current string, width int) (string, error) {
	m := New(api)
	m.setSize(width, 0)
	m.ns, m.curSessionID = ns, current

	st, err := api.Status(ns, proto.LinksAll)
	if err != nil {
		return "", err
	}

	return m.statusText(st), nil
}

// unknown is why the sessions of the namespace shown aren't known, or "" when they
// are: it is one of another machine that isn't connected, which its state says.
func (s stats) unknown() string {
	for _, n := range s.remotes {
		if n.ID == s.ns {
			return n.State
		}
	}

	return ""
}

// running is how many of the listed sessions run.
func (s stats) running() int {
	n := 0

	for _, r := range s.rows {
		if !r.stopped {
			n++
		}
	}

	return n
}

// viewStatus renders the /status page: an overview of tm as a whole, then a
// table of the sessions in the active namespace.
func (m Model) viewStatus(now time.Time) string {
	s := m.stats

	var b strings.Builder

	running := strconv.Itoa(s.total) + " running"
	if s.ns != proto.AllNamespaces && s.unknown() == "" {
		running += ", " + strconv.Itoa(s.running()) + " in " + s.nsLabel
	}

	overview := [][2]string{
		{"sessions", running},
		{"namespaces", strconv.Itoa(s.namespaces)},
		{rowDisk, humanBytes(s.disk)},
		{"home", s.home},
	}
	if s.sockets != "" {
		overview = append(overview, [2]string{"sockets", s.sockets})
	}

	if s.serverPID > 0 {
		server := "pid " + strconv.Itoa(s.serverPID) + ", up " + uptime(s.serverStarted, now)
		overview = append(overview, [2]string{"server", server})
	}

	if s.noDiskAccess {
		overview = append(overview, [2]string{"disk access", noDiskAccessHint})
	}

	m.writeSection(&b, "Overview", overview)
	m.writeNamespaces(&b)

	title := "Sessions in " + s.nsLabel
	if s.ns == proto.AllNamespaces {
		title = "Sessions in all namespaces"
	}

	m.writeSessions(&b, title, now)

	return m.box("tm - status", []string{b.String()})
}

// writeSessions writes the table of the sessions under title, or that there
// are none, or that they aren't known.
func (m Model) writeSessions(b *strings.Builder, title string, now time.Time) {
	if len(m.stats.rows) == 0 {
		th, said := styles(), "none"
		if state := m.stats.unknown(); state != "" {
			said = "not known: " + state
		}

		b.WriteString(th.session.Render(title) + "\n  " + th.dim.Render(said))

		return
	}

	b.WriteString(m.statusTable(title, now))
}

// statusTable lays the session rows out as a table under title (see table):
// name (and namespace, in the "*" view where names from different namespaces
// sit side by side), the worker's pid, how long the session has been up, and
// what its directory holds on disk. The session this menu is framed inside is
// marked "current", and one that doesn't run "stopped", as in the session
// choosers.
func (m Model) statusTable(title string, now time.Time) string {
	s := m.stats
	allNS := s.ns == proto.AllNamespaces

	head := []string{rowName}
	if allNS {
		head = append(head, "namespace")
	}

	head = append(head, "pid", "up", "disk", "")

	cells := make([][]string, 0, 1+len(s.rows))
	cells = append(cells, head)

	for _, r := range s.rows {
		row := []string{r.name}
		if allNS {
			row = append(row, r.ns)
		}

		pid, up, mark := strconv.Itoa(r.pid), uptime(r.created, now), ""

		switch {
		case r.current:
			mark = renderSpans(keywordSpans(currentHint, lipgloss.NewStyle()))
		case r.stopped:
			pid, up, mark = "-", "-", stoppedHint
		}

		row = append(row, pid, up, humanBytes(r.disk), mark)
		cells = append(cells, row)
	}

	return table(title, cells, "pid", "up", "disk")
}

// columns pads a table's cells into aligned lines, two spaces between columns;
// alignRight picks the columns padded on the left. Trailing space is trimmed,
// so a row's empty last cell leaves nothing behind.
func columns(cells [][]string, alignRight func(col int) bool) []string {
	var widths []int

	for _, row := range cells {
		for i, c := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}

			widths[i] = max(widths[i], lipgloss.Width(c))
		}
	}

	lines := make([]string, len(cells))

	for i, row := range cells {
		var b strings.Builder

		for j, c := range row {
			if j > 0 {
				b.WriteString("  ")
			}

			pad := strings.Repeat(" ", widths[j]-lipgloss.Width(c))
			if alignRight(j) {
				b.WriteString(pad)
				b.WriteString(c)
			} else {
				b.WriteString(c)
				b.WriteString(pad)
			}
		}

		lines[i] = strings.TrimRight(b.String(), " ")
	}

	return lines
}

// sectionKey is the cells a section's labels take, the values lined up after.
const sectionKey = 18

// writeSection writes a titled block of label/value rows, the layout the /help
// and /status pages share, followed by a blank line. A value too long for the
// page's width wraps, its lines lined up under its first, rather than being
// cut at the page's edge.
func (m Model) writeSection(b *strings.Builder, title string, rows [][2]string) {
	th := styles()
	key := th.cmd.Width(sectionKey)
	indent := strings.Repeat(" ", 2+sectionKey)
	width := max(minDesc, m.width-len(indent))

	b.WriteString(th.session.Render(title))
	b.WriteString("\n")

	for _, r := range rows {
		b.WriteString("  ")
		b.WriteString(key.Render(r[0]))

		for i, line := range strings.Split(ansi.Wrap(r[1], width, ""), "\n") {
			if i > 0 {
				b.WriteString("\n" + indent)
			}

			b.WriteString(strings.TrimRight(line, " "))
		}

		b.WriteString("\n")
	}

	b.WriteString("\n")
}

// HumanBytes renders a byte count the way the README talks about sizes, in
// binary units: "512 B", "4.0 KiB", "1.2 MiB".
func HumanBytes(n int64) string { return humanBytes(n) }

func humanBytes(n int64) string {
	const unit = 1024

	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}

	div, exp := int64(unit), 0
	for q := n / unit; q >= unit && exp < len("KMGTPE")-1; q /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// uptime renders how long ago created was, to the two largest units: "42s",
// "5m", "2h 3m", "4d 1h". A session with no recorded creation time (one written
// by an older tm) reads "-".
func uptime(created, now time.Time) string {
	if created.IsZero() {
		return "-"
	}

	d := max(0, now.Sub(created))

	const day = 24 * time.Hour

	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < day:
		return fmt.Sprintf("%dh %dm", d/time.Hour, d%time.Hour/time.Minute)
	default:
		return fmt.Sprintf("%dd %dh", d/day, d%day/time.Hour)
	}
}

// writeNamespaces writes the /status sections for the namespaces this machine
// shares and the remote ones it has connected, when there are any. Addresses
// never show here; only /share-namespace shows one.
func (m Model) writeNamespaces(b *strings.Builder) {
	s := m.stats

	if len(s.shared) > 0 {
		cells := make([][]string, 0, 1+len(s.shared))
		cells = append(cells, []string{rowName, rowState})

		for _, n := range s.shared {
			cells = append(cells, []string{m.nsLabel(n.ID), cmp.Or(n.State, "shared")})
		}

		b.WriteString(table("Shared namespaces", cells) + "\n\n")
	}

	if len(s.remotes) > 0 {
		cells := make([][]string, 0, 1+len(s.remotes))
		cells = append(cells, []string{rowName, colHost, rowState, colRTT, colReached})

		// How it is reached, or why it can't be; /inspect-namespace says more.
		for _, n := range s.remotes {
			rtt := "-"
			if n.RTT > 0 {
				rtt = roundTrip(n.RTT)
			}

			cells = append(cells, []string{
				m.nsLabel(n.ID), n.Host, cmp.Or(n.State, "connected"), rtt, cmp.Or(linkPath(n.Link), "-"),
			})
		}

		b.WriteString(table("Remote namespaces", cells, colRTT) + "\n\n")
	}
}

// The columns of the tables that say how machines are reached.
const (
	colHost    = "host"
	colRTT     = "round trip"
	colReached = "reached"
)

// table is a titled table: its cells in aligned columns (see columns), the first
// row, which names them, dim. The columns named by right are aligned there: the
// numbers read best so, their units lined up.
func table(title string, cells [][]string, right ...string) string {
	th := styles()

	lines := columns(cells, func(col int) bool { return slices.Contains(right, cells[0][col]) })
	lines[0] = th.dim.Render(lines[0])

	return th.session.Render(title) + "\n  " + strings.Join(lines, "\n  ")
}

// linkPath is the path a machine is reached by, and via what: "direct via
// 203.0.113.7:41641".
func linkPath(l proto.Link) string {
	if l.Via == "" {
		return l.Path
	}

	return l.Path + " via " + l.Via
}

// roundTrip is a round trip as the pages write it.
func roundTrip(d time.Duration) string { return d.Round(100 * time.Microsecond).String() }
