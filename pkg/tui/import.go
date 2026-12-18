package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/tm/pkg/attach"
	"github.com/ysmood/tm/pkg/proto"
)

// /import-namespaces adds every namespace a connected machine has connected
// itself, all at once: with x connected here, and y and z connected on x, it
// leaves y and z connected here too, each on a connection of its own that
// doesn't pass through x — so they stay in reach while x is down. It asks
// which machine to import from, when there is more than one, and then says
// how it went for each namespace on a line of its own, which stays in the
// scrollback.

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
		return m.importNamespaces(nsPayload{id: list[0].ID, label: m.nsLabel(list[0].ID)})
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

// importDone carries the outcome of a /import-namespaces back from the
// background, where it ran: it waits on two machines, one behind the other.
type importDone struct {
	// via is the label of the namespace whose machine was imported from.
	via  string
	list []proto.Imported
	err  error
}

// importNamespaces adds what the machine of namespace p has connected, in the
// background: the main menu comes back meanwhile, saying so.
func (m Model) importNamespaces(p nsPayload) (tea.Model, tea.Cmd) {
	m.showMenu()

	if m.connecting {
		return m, nil
	}

	m.connecting = true
	m.status = "importing namespaces from " + p.label + ellipsis
	api := m.api

	return m, func() tea.Msg {
		list, err := api.ImportNamespaces(p.id)

		return importDone{via: p.label, list: list, err: err}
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
		cmds                   []tea.Cmd
		added, already, failed int
	)

	for _, t := range msg.list {
		name := t.Namespace.Name
		if t.Namespace.Remote != nil && t.Namespace.Remote.Host != "" {
			name += " @ " + t.Namespace.Remote.Host
		}

		switch {
		case t.Already:
			already++
		case t.Error != "":
			failed++

			cmds = append(cmds, m.printNotice(attach.NotImportedNotice(name, msg.via, t.Error)))
		default:
			added++

			cmds = append(cmds, m.printNotice(attach.ImportedNotice(name, msg.via)))
		}
	}

	m.status = importStatus(msg.via, added, already, failed)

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
