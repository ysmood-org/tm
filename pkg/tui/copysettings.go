package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /copy-settings copies how one machine's tm is set to others: from any machine
// in reach to any of the rest. It looks for them as /pass-namespaces does (see
// passWalk), then asks, a step at a time: whose settings, this machine's on top;
// which of them, in a picker that selects several, those changed from their
// defaults being selected; and to which machines, in another, where every one is
// selected but those out of reach. Enter there copies them, behind a line that
// says how far it is (see fleetTask). Esc goes back a step.

// copyTitle is what the screens of /copy-settings that show how far it is are
// headed.
const copyTitle = "tm - copy settings"

// settingsCopy is the /copy-settings being put together: the machine whose
// settings are copied, how that is set, and those of them to copy.
type settingsCopy struct {
	from client.ReachMachine
	all  []proto.Setting
	list []proto.Setting
}

// showCopySettings opens /copy-settings: it starts looking for the machines in
// reach.
func (m Model) showCopySettings() (tea.Model, tea.Cmd) { return m.lookAround(passWalk{copying: &settingsCopy{}}) }

// showCopyFrom opens /copy-settings's first step: the machine whose settings are
// copied, as they were found, this one first.
func (m *Model) showCopyFrom() {
	items := make([]pickerItem, 0, len(m.pass.Machines))
	for i, mc := range m.pass.Machines {
		items = append(items, machineRow(mc, markOnline, i))
	}

	alignDescs(items)
	m.openPicker(pickCopyFrom, "Copy settings of:", items)
}

// showCopyWhich opens its second step: the settings of that machine, with what
// each is set to, those changed from their defaults selected.
func (m *Model) showCopyWhich() {
	c := m.pass.copying
	items := make([]pickerItem, 0, len(c.all))

	for i, s := range c.all {
		items = append(items, pickerItem{
			label: s.Name, desc: settingNow(s), brief: true, payload: i, checked: s.Value != "",
		})
	}

	alignDescs(items)
	m.openPicker(pickCopyWhich, "Copy of "+c.from.Label+":", items)
	m.pick.setMulti()
	m.status = m.pick.multiHint()
}

// showCopyTo opens its third step: the machines to copy them to, every one
// selected but those out of reach.
func (m *Model) showCopyTo() {
	c := m.pass.copying
	m.showOthers(c.from, pickCopyTo, "Copy "+count(len(c.list), "setting")+" of "+c.from.Label+" to:", nil)
}

// selectCopySettings takes the row Enter was pressed on in a step of
// /copy-settings, or, in those that select several, where the row doesn't
// matter, what is selected.
func (m Model) selectCopySettings(payload any) (tea.Model, tea.Cmd) {
	if m.pass == nil || m.pass.copying == nil {
		m.showMenu()

		return m, nil
	}

	c := m.pass.copying

	switch m.pickFor {
	case pickCopyFrom:
		if i, ok := payload.(int); ok && i < len(m.pass.Machines) {
			return m.askCopied(m.pass.Machines[i])
		}
	case pickCopyWhich:
		c.list = nil
		for _, i := range m.selectedAt(len(c.all)) {
			c.list = append(c.list, c.all[i])
		}

		if len(c.list) == 0 {
			m.status = "nothing is selected: space selects a setting"

			return m, nil
		}

		m.showCopyTo()
	default:
		return m.copySelected()
	}

	return m, nil
}

// copySettingsBack opens the step before the one of /copy-settings shown (see
// back): the machines whose settings there are, or which of those to copy.
func (m *Model) copySettingsBack() {
	if m.pickFor == pickCopyTo {
		m.showCopyWhich()
	} else {
		m.showCopyFrom()
	}
}

// askCopied asks machine from how it is set, and lists that.
func (m Model) askCopied(from client.ReachMachine) (tea.Model, tea.Cmd) {
	api := m.api

	return m.look(len(from.Via) > 0, "asking "+from.Label+" how it is set", func() answer {
		all, err := api.Config(from.Via)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = err.Error()

				return m, nil
			}

			m.pass.copying.from, m.pass.copying.all = from, all
			m.showCopyWhich()

			return m, nil
		}
	})
}

// copySelected copies the settings picked to the machines selected, those the
// filter hides too.
func (m Model) copySelected() (tea.Model, tea.Cmd) {
	api, list := m.api, slices.Clone(m.pass.copying.list)

	return m.startSelected(fleetTask{
		title:  copyTitle,
		doing:  "Copying " + count(len(list), "setting") + " to",
		footer: configFooter,
		do: func(via []string) (fleetAnswer, error) {
			changed, err := client.CopySettings(api, via, list)

			return fleetAnswer{now: client.DescribeSettings(changed), changed: len(changed) > 0}, err
		},
		done:   attach.CopiedSettingsNotice,
		failed: attach.NotCopiedSettingsNotice,
		status: func(done, failed, same int) string {
			return fleetStatus("copied settings to", done, failed, same, "not all copied", "had them already")
		},
	})
}
