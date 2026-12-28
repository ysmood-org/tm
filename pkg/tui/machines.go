package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /share-namespace's "remove machines" lists the machines let into the namespace,
// each with what it says it is called, and cuts off those selected. One of them
// may have let in others, by passing the namespace on: when any of those would
// stay, the menu asks whether they go too. The machines are this one's to know,
// so nothing here waits for another.

// openMachines lists the machines let into the namespace the menu is in, none of
// them selected, or says that there are none.
func (m *Model) openMachines() {
	list, err := m.api.LetInMachines(m.ns)

	switch {
	case err != nil:
		m.status = err.Error()
	case len(list) == 0:
		m.status = "no machine was let in yet: an address lets one in"
	default:
		m.letIn, m.removing = list, nil
		m.showMachines()
	}
}

// showMachines lists the machines openMachines found, those that were selected
// before still selected.
func (m *Model) showMachines() {
	names := client.MachineNames(m.letIn)
	now := time.Now()
	items := make([]pickerItem, 0, len(m.letIn))

	for i, l := range m.letIn {
		items = append(items, pickerItem{
			label: names[l.ID], desc: letInDesc(l, names, now), payload: i, checked: slices.Contains(m.removing, l.ID),
		})
	}

	alignDescs(items)
	m.openPicker(pickMachines, "Remove from "+m.nsLabel(m.ns)+":", items)
	m.pick.setMulti()
	m.status = m.pick.multiHint()
}

// machinesBack opens the step before the list shown (see back): the machines to
// remove, from the question about those they let in, and from those the rows of
// /share-namespace.
func (m *Model) machinesBack() {
	if m.pickFor == pickMachinesToo {
		m.showMachines()
	} else {
		m.showShare()
	}
}

// letInDesc is what the row of machine l says after its name: whether it is
// connected, when it was let in, and by which machine, when it wasn't from here.
// names is what the machines are called.
func letInDesc(l proto.LetInMachine, names map[string]string, now time.Time) string {
	parts := []string{"not connected"}
	if l.Connected {
		parts[0] = "connected"
	}

	if !l.At.IsZero() {
		parts = append(parts, "let in "+ago(l.At, now))
	}

	if l.By != "" {
		by, ok := names[l.By]
		if !ok {
			by = "one removed since"
		}

		parts = append(parts, "by "+by)
	}

	return strings.Join(parts, ", ")
}

// selectMachines goes on with the machines selected: it removes them, or asks
// first about those that they let in and that aren't selected. With none selected
// the list stays, saying how to select one.
func (m Model) selectMachines() (tea.Model, tea.Cmd) {
	m.removing = nil
	for _, i := range m.selectedAt(len(m.letIn)) {
		m.removing = append(m.removing, m.letIn[i].ID)
	}

	if len(m.removing) == 0 {
		m.status = "nothing is selected: space selects a machine"

		return m, nil
	}

	theirs := client.LetInBy(m.letIn, m.removing)
	if len(theirs) == 0 {
		return m.removeMachines(false)
	}

	items := []pickerItem{
		{label: "remove them too", desc: m.machineNames(theirs), payload: true},
		{label: "leave them", desc: "they stay let in", payload: false},
	}

	alignDescs(items)
	m.openPicker(pickMachinesToo, "They let in "+count(len(theirs), "other")+":", items)

	return m, nil
}

// machineNames is what the machines of list, some of those let in, are called.
func (m Model) machineNames(list []proto.LetInMachine) string {
	names := client.MachineNames(m.letIn)
	out := make([]string, 0, len(list))

	for _, l := range list {
		out = append(out, names[l.ID])
	}

	return strings.Join(out, ", ")
}

// removeMachines removes the machines selected, and with too those they let in,
// and returns to the main menu, which says which.
func (m Model) removeMachines(too bool) (tea.Model, tea.Cmd) {
	ids := m.removing
	if too {
		for _, l := range client.LetInBy(m.letIn, ids) {
			ids = append(ids, l.ID)
		}
	}

	gone := slices.DeleteFunc(slices.Clone(m.letIn), func(l proto.LetInMachine) bool {
		return !slices.Contains(ids, l.ID)
	})

	err := m.api.RemoveMachines(m.ns, ids)

	m.showMenu()

	if err != nil {
		m.status = err.Error()
	} else {
		m.status = "removed " + m.machineNames(gone)
	}

	m.letIn, m.removing = nil, nil

	return m, nil
}
