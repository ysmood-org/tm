package tui

import (
	"cmp"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// /configure sets how this machine's tm works, and /remote-configure how that of the
// machine of every connected namespace does: each lists the settings (see
// package settings), then asks for the picked one's value. The settings this
// menu lists are those this tm has; the machines are told a name and a value,
// and one whose tm hasn't the setting says so.

// configPlan is the /configure or /remote-configure being put together: whether it is
// for the other machines, and the setting picked.
type configPlan struct {
	remote  bool
	setting proto.Setting
}

// showConfig opens /configure, or with remote /remote-configure: the settings, each
// with what it is set to here in the first.
func (m *Model) showConfig(remote bool) {
	if remote && len(m.remotes()) == 0 {
		m.status = NoFleet

		return
	}

	var list []proto.Setting

	if remote {
		for _, s := range settings.All {
			list = append(list, proto.Setting{Name: s.Name, Default: s.Default, Usage: s.Usage})
		}
	} else {
		var err error
		if list, err = m.api.Config(nil); err != nil {
			m.status = err.Error()

			return
		}
	}

	m.conf = configPlan{remote: remote}

	items := make([]pickerItem, 0, len(list))

	for _, s := range list {
		it := pickerItem{label: s.Name, desc: s.Usage, brief: true, payload: s}
		if !remote {
			it.desc += ": " + cmp.Or(s.Value, s.Default)
		}

		items = append(items, it)
	}

	prompt := "Set:"
	if remote {
		prompt = "Set on the connected machines:"
	}

	alignDescs(items)
	m.openPicker(pickSetting, prompt, items)
}

// askSetting asks what to set setting s to. What it is set to here is filled in,
// selected whole; on the other machines it may be anything, so nothing is.
func (m *Model) askSetting(s proto.Setting) {
	m.conf.setting = s

	if m.conf.remote {
		m.enterInput(inputSetting, "Set "+s.Name+" on the connected machines to:", "")

		return
	}

	m.enterInput(inputSetting, "Set "+s.Name+" to:", cmp.Or(s.Value, settings.Unset))
	m.input.selected = true
}

// viewSetting is the prompt of askSetting, over what the setting does and what
// it takes.
func (m Model) viewSetting() string {
	th, s := styles(), m.conf.setting
	under := th.dim.Render(s.Usage)

	if it, err := settings.Find(s.Name); err == nil {
		under += "\n" + th.dim.Render("takes "+it.Takes+", or "+settings.Unset+": "+it.Default)
	}

	return m.headerBox([]string{m.selectableInput() + "\n" + under})
}

// submitSetting sets the setting to what was typed. What it doesn't take keeps
// the prompt open, with the reason in the header, and so does what this machine
// finds it can't use.
func (m Model) submitSetting(val string) (tea.Model, tea.Cmd) {
	api, name := m.api, m.conf.setting.Name

	if it, err := settings.Find(name); err != nil {
		m.status = err.Error()

		return m, nil
	} else if _, err := it.Parse(val); err != nil {
		m.status = err.Error()

		return m, nil
	}

	if m.conf.remote {
		return m.setOnFleet(name, val)
	}

	// Checking it may take asking another machine: a relay list is fetched.
	return m.change(true, "setting "+name, func() answer {
		done, err := api.Configure(nil, name, val)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				m.status = err.Error()

				return m, nil
			}

			m.showMenu()

			m.status = "set " + name + " to " + cmp.Or(done.To, settings.Unset)
			if done.To == done.From {
				m.status = name + " was " + cmp.Or(done.To, settings.Unset) + " already"
			}

			return m, nil
		}
	})
}

// setOnFleet has the machine of every connected namespace set setting name to
// val (see fleetTask).
func (m Model) setOnFleet(name, val string) (tea.Model, tea.Cmd) {
	api := m.api

	return m.startFleet(fleetTask{
		title:  "tm - remote config",
		doing:  "Setting " + name + " on",
		footer: "each checks the value and goes by it at once; its sessions keep running",
		do: func(via []string) (string, bool, error) {
			done, err := api.Configure(via, name, val)

			return cmp.Or(done.To, settings.Unset), done.To != done.From, err
		},
		done:   func(machine, now string) string { return attach.ConfiguredNotice(name, machine, now) },
		failed: func(machine, reason string) string { return attach.NotConfiguredNotice(name, machine, reason) },
		status: func(done, failed, same int) string { return configStatus(name, done, failed, same) },
	})
}

// configStatus is what the header says after a /remote-configure that set setting
// name on so many machines, failed to on so many, and found it set so on so
// many already.
func configStatus(name string, done, failed, same int) string {
	parts := []string{"set " + name + " on no machine"}
	if done > 0 {
		parts[0] = "set " + name + " on " + count(done, "machine")
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not set")
	}

	if same > 0 {
		parts = append(parts, strconv.Itoa(same)+" had it so already")
	}

	return strings.Join(parts, ", ")
}

// settingNames is the settings there are, for /help.
func settingNames() string {
	names := make([]string, 0, len(settings.All))
	for _, s := range settings.All {
		names = append(names, s.Name)
	}

	return strings.Join(names, ", ")
}
