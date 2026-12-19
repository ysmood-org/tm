package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/tm/pkg/attach"
	"github.com/ysmood/tm/pkg/proto"
)

// /import-namespaces adds namespaces a connected machine has connected
// itself: with x connected here, and y and z connected on x, it leaves y and
// z connected here too, each on a connection of its own that doesn't pass
// through x — so they stay in reach while x is down. It asks which machine to
// import from, when there is more than one, then lists what that machine has
// connected in a picker that selects several (see picker.setMulti), all of it
// selected: space selects and deselects a row, or the range tab turns on,
// typing filters the rows, and enter imports what is selected. How it went is said for each namespace on a
// line of its own, which stays in the scrollback.

// importPlan is an /import-namespaces being put together.
type importPlan struct {
	// from is the namespace whose machine is imported from.
	from nsPayload
	// already is how many of that machine's namespaces this one has
	// connected, which are not listed.
	already int
}

// remotes is the namespaces of other machines: those whose machine an
// /import-namespaces can import from.
func (m *Model) remotes() []proto.Namespace {
	var out []proto.Namespace

	for _, n := range m.nsList {
		if n.IsRemote() {
			out = append(out, n)
		}
	}

	return out
}

// showImport opens /import-namespaces: the chooser of the machine to import
// from, or — with one to choose from — what choosing it does.
func (m Model) showImport() (tea.Model, tea.Cmd) {
	m.namespaces()

	list := m.remotes()
	if len(list) == 1 {
		return m.askImportable(nsPayload{id: list[0].ID, label: m.nsLabel(list[0].ID)})
	}

	items := make([]pickerItem, 0, len(list))

	for _, n := range list {
		label := m.nsLabel(n.ID)

		items = append(items, pickerItem{
			label: label, key: nsKey(n.ID), payload: nsPayload{id: n.ID, label: label},
			hint: nsHint(n), mark: markOf(n), markAt: -1,
		})
	}

	m.openPicker(pickImport, "Import namespaces from:", items)

	return m, nil
}

// selectImport takes the row Enter was pressed on in a step of
// /import-namespaces: the machine to import from, whose namespaces are then
// asked for, or — in the list of those, where the row doesn't matter — the
// go-ahead to import what is selected.
func (m Model) selectImport(payload any) (tea.Model, tea.Cmd) {
	if m.pickFor == pickImportNamespaces {
		return m.importSelected()
	}

	if p, ok := payload.(nsPayload); ok {
		return m.askImportable(p)
	}

	return m, nil
}

// importableDone carries what the machine imported from has connected back
// from the background, where it was asked.
type importableDone struct {
	from nsPayload
	list []proto.Imported
	err  error
}

// askImportable asks the machine of namespace p what it has connected, in the
// background: the main menu comes back meanwhile, saying so.
func (m Model) askImportable(p nsPayload) (tea.Model, tea.Cmd) {
	m.showMenu()

	if m.connecting {
		return m, nil
	}

	m.connecting = true
	m.status = "asking " + p.label + ellipsis
	api := m.api

	return m, func() tea.Msg {
		list, err := api.Importable(p.id)

		return importableDone{from: p, list: list, err: err}
	}
}

// onImportable lists what the machine imported from has connected and this
// one hasn't, every namespace selected but those that machine can't reach;
// with nothing to list, the header says so. A user who left the main menu
// meanwhile is left where they are.
func (m Model) onImportable(msg importableDone) (tea.Model, tea.Cmd) {
	m.connecting = false

	if msg.err != nil {
		m.status = msg.from.label + ": " + msg.err.Error()

		return m, nil
	}

	plan := importPlan{from: msg.from}

	var list []proto.Imported

	for _, im := range msg.list {
		if im.Already {
			plan.already++
		} else {
			list = append(list, im)
		}
	}

	if len(list) == 0 {
		m.status = importStatus(msg.from.label, 0, plan.already, 0)

		return m, nil
	}

	if m.mode != modePick || m.pickFor != pickMenu {
		return m, nil
	}

	m.imp = plan
	m.openPicker(pickImportNamespaces, "Import from "+msg.from.label+":", importItems(list))
	m.pick.setMulti()
	m.status = m.pick.multiHint()

	return m, nil
}

// importItems is the rows of the list of namespaces to import, list: each
// with the machine it lives on, and selected unless the machine imported from
// can't reach it.
func importItems(list []proto.Imported) []pickerItem {
	items := make([]pickerItem, 0, len(list))

	for _, im := range list {
		n := im.Namespace
		offline := strings.HasPrefix(n.State, proto.StateOffline)

		// How the machine imported from reaches it matters only when it can't.
		if !offline {
			n.State = ""
		}

		host := ""
		if n.Remote != nil {
			host = n.Remote.Host
		}

		items = append(items, pickerItem{
			label: n.Name, text: n.Name + " " + host, payload: nsPayload{id: n.ID, label: n.Name},
			hint: nsHint(n), mark: markOf(n), markAt: -1, checked: !offline,
		})
	}

	return items
}

// importDone carries the outcome of an /import-namespaces back from the
// background, where it ran: it waits on two machines, one behind the other.
type importDone struct {
	// via is the label of the namespace whose machine was imported from, and
	// already how many of its namespaces were connected here before.
	via     string
	already int
	list    []proto.Imported
	err     error
}

// importSelected imports the namespaces selected in the list, those the
// filter hides too, in the background: the main menu comes back meanwhile,
// saying so. With none selected the list stays, saying how to select one.
func (m Model) importSelected() (tea.Model, tea.Cmd) {
	var ids []string

	for _, it := range m.pick.checked() {
		if p, ok := it.payload.(nsPayload); ok {
			ids = append(ids, p.id)
		}
	}

	if len(ids) == 0 {
		m.status = "nothing is selected: space selects a namespace"

		return m, nil
	}

	plan := m.imp
	m.imp = importPlan{}
	m.showMenu()

	if m.connecting {
		return m, nil
	}

	m.connecting = true
	m.status = "importing " + count(len(ids), "namespace") + " from " + plan.from.label + ellipsis
	api := m.api

	return m, func() tea.Msg {
		list, err := api.ImportNamespaces(plan.from.id, ids)

		return importDone{via: plan.from.label, already: plan.already, list: list, err: err}
	}
}

// onImportDone says how a /import-namespaces went: a line in the scrollback
// for each namespace it added, and each it couldn't, and the count of them in
// the header.
func (m Model) onImportDone(msg importDone) (tea.Model, tea.Cmd) {
	m.connecting = false

	if msg.err != nil {
		m.status = msg.via + ": " + msg.err.Error()

		return m, nil
	}

	var (
		cmds          []tea.Cmd
		added, failed int
	)

	for _, t := range msg.list {
		name := t.Namespace.Name
		if t.Namespace.Remote != nil && t.Namespace.Remote.Host != "" {
			name += " @ " + t.Namespace.Remote.Host
		}

		switch {
		case t.Already:
			// It was connected meanwhile.
		case t.Error != "":
			failed++

			cmds = append(cmds, m.printNotice(attach.NotImportedNotice(name, msg.via, t.Error)))
		default:
			added++

			cmds = append(cmds, m.printNotice(attach.ImportedNotice(name, msg.via)))
		}
	}

	m.status = importStatus(msg.via, added, msg.already, failed)

	m.namespaces()

	if m.mode == modePick && m.pickFor == pickMenu {
		m.pick.refresh(m.menuItems())
	}

	if len(cmds) == 0 {
		return m, nil
	}

	return m, tea.Sequence(cmds...)
}

// importStatus is what the header says after an /import-namespaces from via
// that added so many namespaces, found so many connected already, and failed
// to add so many.
func importStatus(via string, added, already, failed int) string {
	if added+already+failed == 0 {
		return via + "'s machine has connected no namespaces of other machines"
	}

	parts := []string{"imported nothing new from " + via}
	if added > 0 {
		parts[0] = "imported " + count(added, "namespace") + " from " + via
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not imported")
	}

	if already > 0 {
		parts = append(parts, strconv.Itoa(already)+" already connected")
	}

	return strings.Join(parts, ", ")
}

// count is n things: "1 namespace", "2 namespaces".
func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}

	return strconv.Itoa(n) + " " + thing + "s"
}
