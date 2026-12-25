package tui

import (
	"cmp"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /ping says whether the machine of a namespace answers, how long that takes, and
// how it is reached: of one picked from those of other machines, or, for "*", of
// every one, all at the same time. A namespace that isn't connected is, first,
// which /status leaves as it is. It can take a while, for one whose machine is
// off, so the menu gives way to a line that says how far it is (see fleetTask),
// and then to a page with a table of them.

// pingTitle is what the screens of /ping are headed.
const pingTitle = "tm - ping"

// showPing opens /ping: "*" on top, then the namespaces of other machines.
func (m *Model) showPing() {
	m.namespaces()

	remotes := m.remotes()
	if len(remotes) == 0 {
		m.status = NoFleet

		return
	}

	items := []pickerItem{{
		label: proto.AllNamespaces, text: "* every", payload: proto.AllNamespaces, brief: true,
		desc: "every one: " + count(len(remotes), "namespace"),
	}}

	for _, n := range remotes {
		items = append(items, pickerItem{
			label: m.nsLabel(n.ID), also: hostOf(n), payload: n.ID, desc: m.nsDesc(n), mark: markOf(n), markAt: -1,
		})
	}

	alignDescs(items)
	m.openPicker(pickPing, "Ping namespace:", items)
}

// ping pings namespace id, or every one of another machine for "*", and pages how
// each is reached.
func (m Model) ping(id string) (tea.Model, tea.Cmd) {
	var (
		list []proto.Namespace
		jobs []fleetJob
	)

	for _, n := range m.remotes() {
		if id == n.ID || id == proto.AllNamespaces {
			list = append(list, n)
			jobs = append(jobs, fleetJob{label: m.nsLabel(n.ID), via: []string{n.ID}})
		}
	}

	api := m.api

	return m.startJobs(fleetTask{
		title:  pingTitle,
		doing:  "Pinging",
		noun:   "namespace",
		footer: giveUpFooter,
		do: func(via []string) (fleetAnswer, error) {
			l, err := api.Ping(via[0])

			return fleetAnswer{link: l}, err
		},
		then: func(m Model, w *fleetWalk) (tea.Model, tea.Cmd) {
			pinged := make([]client.Pinged, 0, len(list))
			for i, job := range w.jobs {
				pinged = append(pinged, client.Pinged{NS: list[i], Link: job.link, Err: job.err})
			}

			m.showPing()
			m.restoreCursor()

			return m.page(m.viewPinged(pinged), m.here())
		},
		giveUp: (*Model).showPing,
	}, nil, jobs)
}

// viewPinged is the page of what was pinged.
func (m Model) viewPinged(list []client.Pinged) string {
	cells := append([][]string{{rowName, colHost, colRTT, colReached}}, PingCells(list, m.nsLabel)...)

	return m.box(pingTitle, []string{table("Pinged namespaces", cells, colRTT)})
}

// PingCells is a row of a table for each namespace pinged: what label calls it,
// its machine, the round trip to that, and how it is reached, or why it isn't.
func PingCells(list []client.Pinged, label func(id string) string) [][]string {
	cells := make([][]string, 0, len(list))

	for _, p := range list {
		host := ""
		if p.NS.Remote != nil {
			host = p.NS.Remote.Host
		}

		rtt, reached := roundTrip(p.RTT), linkPath(p.Link)
		if p.Err != nil {
			rtt, reached = "-", "no: "+p.Err.Error()
		}

		cells = append(cells, []string{label(p.NS.ID), cmp.Or(host, "-"), rtt, reached})
	}

	return cells
}
