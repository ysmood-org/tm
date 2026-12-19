package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/tm/pkg/attach"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
)

// /import-namespaces adds namespaces a connected machine has connected
// itself: with x connected here, and y and z connected on x, it leaves y and
// z connected here too, each on a connection of its own that doesn't pass
// through x — so they stay in reach while x is down. /export-namespaces is
// the same the other way around: it has a connected machine connect
// namespaces that are connected here.
//
// Either asks which machine — to import from, when there is more than one,
// or to export to — then lists the namespaces in a picker that selects
// several (see picker.setMulti), all of them selected: space selects and
// deselects a row, or the range tab turns on, typing filters the rows, and
// enter imports, or exports, what is selected. How it went is said for each
// namespace on a line of its own, which stays in the scrollback.

// direction is the way namespaces go between this machine and another, in
// the words that say so: the verb, what it is once done, and the preposition
// the other machine follows.
type direction struct{ verb, done, prep string }

// The two directions: /import-namespaces and /export-namespaces.
var (
	importing = direction{"import", "imported", "from"}
	exporting = direction{"export", "exported", "to"}
)

// title is the direction's verb as a prompt starts with it.
func (d direction) title() string { return strings.ToUpper(d.verb[:1]) + d.verb[1:] }

// list asks what there is to import from the machine of namespace id, or to
// export to it.
func (d direction) list(api client.API, id string) ([]proto.Imported, error) {
	if d == exporting {
		return api.Exportable(id)
	}

	return api.Importable(id)
}

// run imports namespaces ids from the machine of namespace id, or exports
// them to it.
func (d direction) run(api client.API, id string, ids []string) ([]proto.Imported, error) {
	if d == exporting {
		return api.ExportNamespaces(id, ids)
	}

	return api.ImportNamespaces(id, ids)
}

// notice is the line that stays in the scrollback about namespace name:
// that it was imported from via, or exported to it, or — with a reason —
// that it wasn't.
func (d direction) notice(name, via, reason string) string {
	switch {
	case d == exporting && reason != "":
		return attach.NotExportedNotice(name, via, reason)
	case d == exporting:
		return attach.ExportedNotice(name, via)
	case reason != "":
		return attach.NotImportedNotice(name, via, reason)
	default:
		return attach.ImportedNotice(name, via)
	}
}

// importPlan is an /import-namespaces, or an /export-namespaces, being put
// together.
type importPlan struct {
	dir direction
	// via is the namespace whose machine is imported from, or exported to.
	via nsPayload
	// already is how many of the namespaces the importing machine has
	// connected, which are not listed.
	already int
}

// remotes is the namespaces of other machines: those whose machine an
// /import-namespaces can import from, and an /export-namespaces export to —
// and what it exports.
func (m *Model) remotes() []proto.Namespace {
	var out []proto.Namespace

	for _, n := range m.nsList {
		if n.IsRemote() {
			out = append(out, n)
		}
	}

	return out
}

// showImport opens /import-namespaces, or /export-namespaces: the chooser of
// the machine to import from or export to, or — importing, with one machine
// to choose from — what choosing it does.
func (m Model) showImport(d direction) (tea.Model, tea.Cmd) {
	m.namespaces()
	m.imp = importPlan{dir: d}

	list := m.remotes()
	if len(list) == 1 && d == importing {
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

	m.openPicker(pickImport, d.title()+" namespaces "+d.prep+":", items)

	return m, nil
}

// selectImport takes the row Enter was pressed on in a step of
// /import-namespaces or /export-namespaces: the machine, which is then asked
// about the namespaces, or — in the list of those, where the row doesn't
// matter — the go-ahead for what is selected.
func (m Model) selectImport(payload any) (tea.Model, tea.Cmd) {
	if m.pickFor == pickImportNamespaces {
		return m.importSelected()
	}

	if p, ok := payload.(nsPayload); ok {
		return m.askImportable(p)
	}

	return m, nil
}

// importableDone carries what there is to import or export back from the
// background, where the other machine was asked.
type importableDone struct {
	plan importPlan
	list []proto.Imported
	err  error
}

// askImportable asks what there is to import from the machine of namespace
// p, or to export to it, in the background: the main menu comes back
// meanwhile, saying so.
func (m Model) askImportable(p nsPayload) (tea.Model, tea.Cmd) {
	plan := importPlan{dir: m.imp.dir, via: p}
	m.showMenu()

	if m.connecting {
		return m, nil
	}

	m.connecting = true
	m.status = "asking " + p.label + ellipsis
	api := m.api

	return m, func() tea.Msg {
		list, err := plan.dir.list(api, p.id)

		return importableDone{plan: plan, list: list, err: err}
	}
}

// onImportable lists the namespaces the importing machine hasn't connected,
// every one selected but those the machine that has them can't reach; with
// nothing to list, the header says so. A user who left the main menu
// meanwhile is left where they are.
func (m Model) onImportable(msg importableDone) (tea.Model, tea.Cmd) {
	m.connecting = false

	plan := msg.plan

	if msg.err != nil {
		m.status = plan.via.label + ": " + msg.err.Error()

		return m, nil
	}

	var list []proto.Imported

	for _, im := range msg.list {
		if im.Already {
			plan.already++
		} else {
			list = append(list, im)
		}
	}

	if len(list) == 0 {
		m.status = importStatus(plan, 0, 0)

		return m, nil
	}

	if m.mode != modePick || m.pickFor != pickMenu {
		return m, nil
	}

	m.imp = plan
	m.openPicker(pickImportNamespaces, plan.dir.title()+" "+plan.dir.prep+" "+plan.via.label+":", importItems(list))
	m.pick.setMulti()
	m.status = m.pick.multiHint()

	return m, nil
}

// importItems is the rows of the list of namespaces to import or export,
// list: each with the machine it lives on, and selected unless the machine
// that has it connected can't reach it.
func importItems(list []proto.Imported) []pickerItem {
	items := make([]pickerItem, 0, len(list))

	for _, im := range list {
		n := im.Namespace
		offline := strings.HasPrefix(n.State, proto.StateOffline)

		// How the machine that has it reaches it matters only when it can't.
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

// importDone carries the outcome of an /import-namespaces or an
// /export-namespaces back from the background, where it ran: it waits on two
// machines, one behind the other.
type importDone struct {
	plan importPlan
	list []proto.Imported
	err  error
}

// importSelected imports, or exports, the namespaces selected in the list,
// those the filter hides too, in the background: the main menu comes back
// meanwhile, saying so. With none selected the list stays, saying how to
// select one.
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
	m.status = plan.dir.verb + "ing " + count(len(ids), "namespace") + " " + plan.dir.prep + " " +
		plan.via.label + ellipsis
	api := m.api

	return m, func() tea.Msg {
		list, err := plan.dir.run(api, plan.via.id, ids)

		return importDone{plan: plan, list: list, err: err}
	}
}

// onImportDone says how an /import-namespaces or an /export-namespaces went:
// a line in the scrollback for each namespace it connected, and each it
// couldn't, and the count of them in the header.
func (m Model) onImportDone(msg importDone) (tea.Model, tea.Cmd) {
	m.connecting = false

	via := msg.plan.via.label

	if msg.err != nil {
		m.status = via + ": " + msg.err.Error()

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
			continue // it was connected meanwhile
		case t.Error != "":
			failed++
		default:
			added++
		}

		cmds = append(cmds, m.printNotice(msg.plan.dir.notice(name, via, t.Error)))
	}

	m.status = importStatus(msg.plan, added, failed)

	m.namespaces()

	if m.mode == modePick && m.pickFor == pickMenu {
		m.pick.refresh(m.menuItems())
	}

	if len(cmds) == 0 {
		return m, nil
	}

	return m, tea.Sequence(cmds...)
}

// importStatus is what the header says after the /import-namespaces or the
// /export-namespaces plan that connected so many namespaces and failed to
// connect so many, beside those plan found connected already.
func importStatus(plan importPlan, added, failed int) string {
	d, via := plan.dir, plan.via.label

	if added+plan.already+failed == 0 {
		if d == exporting {
			return "no namespaces of other machines are connected here to export to " + via
		}

		return via + "'s machine has connected no namespaces of other machines"
	}

	parts := []string{d.done + " nothing new " + d.prep + " " + via}
	if added > 0 {
		parts[0] = d.done + " " + count(added, "namespace") + " " + d.prep + " " + via
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not "+d.done)
	}

	switch {
	case plan.already > 0 && d == exporting:
		parts = append(parts, strconv.Itoa(plan.already)+" already connected there")
	case plan.already > 0:
		parts = append(parts, strconv.Itoa(plan.already)+" already connected")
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
