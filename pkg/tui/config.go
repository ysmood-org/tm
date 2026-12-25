package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// /configure sets how this machine's tm works, and /remote-configure how that of
// the machine of every connected namespace does: each lists the settings (see
// package settings), then asks for the picked one's value, saying what it is set
// to now. For that /remote-configure asks the machines how they are set, once
// each (see fleetTask), when the first setting is picked: the list is there at
// once. The settings listed are those this tm has; a machine whose tm hasn't one
// says so when it is told to set it.

// configTitle is what the screens of /remote-configure that show how far it is
// are headed.
const configTitle = "tm - remote config"

// configPlan is the /configure or /remote-configure being put together: how this
// machine is set, and the setting picked.
type configPlan struct {
	list    []proto.Setting
	setting proto.Setting
	// remote is set for the other machines: asks is the namespaces they were
	// found by, and jobs those machines, with how each is set, or why it couldn't
	// say. Both are nil until they were asked.
	remote bool
	asks   []fleetAsk
	jobs   []fleetJob
}

// showConfig opens /configure, or with remote /remote-configure.
func (m *Model) showConfig(remote bool) {
	if remote && len(m.remotes()) == 0 {
		m.status = NoFleet

		return
	}

	list, err := m.api.Config(nil)
	if err != nil {
		m.status = err.Error()

		return
	}

	m.conf = configPlan{list: list, remote: remote}
	m.listSettings()
}

// listSettings lists the settings to pick the one to change from.
func (m *Model) listSettings() {
	items := make([]pickerItem, 0, len(m.conf.list))
	for _, s := range m.conf.list {
		items = append(items, pickerItem{label: s.Name, desc: s.Usage, brief: true, payload: s})
	}

	prompt := "Set:"
	if m.conf.remote {
		prompt = "Set on the connected machines:"
	}

	alignDescs(items)
	m.openPicker(pickSetting, prompt, items)
}

// selectSetting asks for the value of setting s, which was picked, once it is
// known what it is set to: the other machines are asked that, behind a line that
// says how far it is, unless they were for one picked before.
func (m Model) selectSetting(s proto.Setting) (tea.Model, tea.Cmd) {
	if !m.conf.remote || m.conf.asks != nil {
		m.askSetting(s)

		return m, nil
	}

	api := m.api

	return m.startFleet(fleetTask{
		title:  configTitle,
		doing:  "Asking how tm is set on",
		footer: giveUpFooter,
		do: func(via []string) (fleetAnswer, error) {
			set, err := api.Config(via)

			return fleetAnswer{set: set}, err
		},
		then: func(m Model, w *fleetWalk) (tea.Model, tea.Cmd) {
			m.conf.asks, m.conf.jobs = w.asks, w.jobs
			m.askSetting(s)

			return m, nil
		},
		giveUp: (*Model).listSettings,
	})
}

// settingNow is what setting s is set to, on the machine that said so.
func settingNow(s proto.Setting) string {
	if s.Value == "" {
		return s.Default + " (default)"
	}

	return s.Value
}

// maxValues is how many values a setting is said to have on the other machines,
// which may each have another: what the menu draws stays short.
const maxValues = 3

// now says what setting s is set to: on this machine, or on the others, those
// that have the same value together. One other machine goes by its name, and
// several by how many they are.
func (c configPlan) now(s proto.Setting) string {
	if !c.remote {
		return settingNow(s)
	}

	var values []string

	on := map[string][]string{}
	add := func(value, machine string) {
		if on[value] == nil {
			values = append(values, value)
		}

		on[value] = append(on[value], machine)
	}

	for _, job := range c.jobs {
		if v, ok := valueOn(job, s.Name); ok {
			add(settingNow(v), job.label)
		}
	}

	const unknown = "not known"

	for _, job := range c.jobs {
		if _, ok := valueOn(job, s.Name); !ok {
			add(unknown, job.label)
		}
	}

	for _, ask := range c.asks {
		if ask.Err != nil {
			add(unknown, ask.Label(ask.NS.Name))
		}
	}

	said := make([]string, 0, maxValues+1)
	more := 0

	for i, v := range values {
		switch {
		case i >= maxValues:
			more += len(on[v])
		case len(on[v]) == 1:
			said = append(said, v+" on "+on[v][0])
		default:
			said = append(said, v+" on "+count(len(on[v]), "machine"))
		}
	}

	if more > 0 {
		said = append(said, "others on "+count(more, "machine"))
	}

	return strings.Join(said, ", ")
}

// valueOn is setting name as machine job said it is set there, if it did.
func valueOn(job fleetJob, name string) (proto.Setting, bool) {
	i := slices.IndexFunc(job.set, func(s proto.Setting) bool { return s.Name == name })
	if i < 0 {
		return proto.Setting{}, false
	}

	return job.set[i], true
}

// shared is the value setting s has everywhere it is to be set, as it is typed:
// here, or on every one of the other machines that said. ok is false when they
// differ, or none did.
func (c configPlan) shared(s proto.Setting) (value string, ok bool) {
	if !c.remote {
		return cmp.Or(s.Value, settings.Unset), true
	}

	for _, job := range c.jobs {
		v, said := valueOn(job, s.Name)
		if !said {
			continue
		}

		if ok && cmp.Or(v.Value, settings.Unset) != value {
			return "", false
		}

		value, ok = cmp.Or(v.Value, settings.Unset), true
	}

	return value, ok
}

// configFooter is what the line that says how far a /remote-configure or a
// /copy-settings is has under it.
const configFooter = "each checks the value and goes by it at once; its sessions keep running"

// askSetting asks what to set setting s to. What it is set to is filled in,
// selected whole, unless that isn't the same on every machine asked for.
func (m *Model) askSetting(s proto.Setting) {
	m.conf.setting = s

	prompt := "Set " + s.Name + " to:"
	if m.conf.remote {
		prompt = "Set " + s.Name + " on the connected machines to:"
	}

	value, _ := m.conf.shared(s)
	m.enterInput(inputSetting, prompt, value)
	m.input.selected = value != ""
}

// viewSetting is the prompt of askSetting, over what the setting does, what it
// takes and what it is set to now. On a terminal too short for all of it, what
// can be read elsewhere goes first: the line typed on has to stay.
func (m Model) viewSetting() string {
	th, s := styles(), m.conf.setting
	under := []string{th.dim.Render(s.Usage)}

	if it, err := settings.Find(s.Name); err == nil {
		under = append(under, th.dim.Render("takes "+it.Takes+", or "+settings.Unset+": "+it.Default))
	}

	under = append(under, th.dim.Render("now: ")+th.desc.Render(m.conf.now(s)))

	for {
		view := m.headerBox([]string{m.selectableInput() + "\n" + strings.Join(under, "\n")})

		if len(under) == 1 || m.height <= 0 || lipgloss.Height(view) < m.height {
			return view
		}

		under = under[1:]
	}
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

			m.status = "set " + name + " to " + setTo(done)
			if done.To == done.From {
				m.status = name + " was " + cmp.Or(done.To, settings.Unset) + " already"
			}

			return m, nil
		}
	})
}

// setTo is what a setting was set to, and what it was before.
func setTo(done proto.Configured) string {
	return cmp.Or(done.To, settings.Unset) + " (was " + cmp.Or(done.From, settings.Unset) + ")"
}

// setOnFleet has the machine of every connected namespace set setting name to
// val (see fleetTask): those found as the settings were listed.
func (m Model) setOnFleet(name, val string) (tea.Model, tea.Cmd) {
	api := m.api

	jobs := make([]fleetJob, 0, len(m.conf.jobs))
	for _, job := range m.conf.jobs {
		jobs = append(jobs, fleetJob{label: job.label, via: job.via})
	}

	return m.startJobs(fleetTask{
		title:  configTitle,
		doing:  "Setting " + name + " on",
		footer: configFooter,
		do: func(via []string) (fleetAnswer, error) {
			done, err := api.Configure(via, name, val)

			return fleetAnswer{now: setTo(done), changed: done.To != done.From}, err
		},
		done:   func(machine, now string) string { return attach.ConfiguredNotice(name, machine, now) },
		failed: func(machine, reason string) string { return attach.NotConfiguredNotice(name, machine, reason) },
		status: func(done, failed, same int) string {
			return fleetStatus("set "+name+" on", done, failed, same, "not set", "had it so already")
		},
	}, m.conf.asks, jobs)
}

// settingNames is the settings there are, for /help.
func settingNames() string {
	names := make([]string, 0, len(settings.All))
	for _, s := range settings.All {
		names = append(names, s.Name)
	}

	return strings.Join(names, ", ")
}
