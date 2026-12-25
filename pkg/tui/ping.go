package tui

import (
	"cmp"
	"context"
	"strconv"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /ping says whether the machine of a namespace answers, how long that takes, and
// how it is reached: of one picked from those of other machines, or, for "*", of
// every one, all at the same time. A namespace that isn't connected is, first,
// which /status leaves as it is.
//
// It pages a table of them that is there at once and changes as they answer (see
// PageText.Live): each is pinged again pingEvery after it last answered, or was
// given up on, for as long as the page is looked at.

// pingEvery is how long after a machine answered it is pinged again.
const pingEvery = 2 * time.Second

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

// ping pages how namespace id is reached, or every one of another machine for "*",
// once the menu has torn down (see ActionPage).
func (m Model) ping(id string) (tea.Model, tea.Cmd) {
	var list []client.Pinged

	for _, n := range m.remotes() {
		if id == n.ID || id == proto.AllNamespaces {
			list = append(list, client.Pinged{NS: n, Waiting: true})
		}
	}

	m.result = Result{Action: ActionPage, Live: pingLive(m.api.Ping, list, m.viewPinged), Back: m.here()}
	m.quit = true

	return m, tea.Quit
}

// pingLive is the text of /ping's page: list as draw draws it, each of it pinged
// again and again, by itself, so one that doesn't answer holds up no other.
func pingLive(
	ping func(id string) (proto.Link, error), list []client.Pinged, draw func([]client.Pinged) string,
) func(context.Context, func(string)) {
	return func(ctx context.Context, show func(string)) {
		var (
			mu sync.Mutex // the list, and the order it is shown in
			wg sync.WaitGroup
		)

		show(draw(list))

		for i := range list {
			wg.Go(func() {
				for ctx.Err() == nil {
					l, err := ping(list[i].NS.ID)

					mu.Lock()
					list[i].Link, list[i].Err, list[i].Waiting = l, err, false
					show(draw(list))
					mu.Unlock()

					select {
					case <-ctx.Done():
					case <-time.After(pingEvery):
					}
				}
			})
		}

		wg.Wait()
	}
}

// viewPinged is the page of what is pinged.
func (m Model) viewPinged(list []client.Pinged) string {
	answer := 0

	for _, p := range list {
		if !p.Waiting && p.Err == nil {
			answer++
		}
	}

	title := strconv.Itoa(answer) + " of " + strconv.Itoa(len(list)) + " answer, pinged every " + pingEvery.String()
	cells := append([][]string{{rowName, colHost, colRTT, colReached}}, PingCells(list, m.nsLabel)...)

	return m.box("tm - ping", []string{table(title, cells, colRTT)})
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

		switch {
		case p.Waiting:
			rtt, reached = "-", ellipsis
		case p.Err != nil:
			rtt, reached = "-", "no: "+p.Err.Error()
		}

		cells = append(cells, []string{label(p.NS.ID), cmp.Or(host, "-"), rtt, reached})
	}

	return cells
}
