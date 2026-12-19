package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/tm/pkg/attach"
	"github.com/ysmood/tm/pkg/proto"
)

// /remote-upgrade has the machine of every connected namespace upgrade
// its tm, as /self-upgrade does this machine's: each installs the latest
// release itself and restarts its server from it, its sessions running on.
// This machine's tm is left to /self-upgrade.
//
// It first asks the machine of each namespace which it is, so that one with
// several namespaces connected here is upgraded once; then it asks each
// machine to upgrade, all at the same time. Either can take a while — a
// machine that is off is waited for, and a release is downloaded — so the menu
// gives way to a line that says how far it is (see viewProgress). How it went
// is said for each machine that was upgraded, or wasn't, on a line of its own,
// which stays in the scrollback.

// upgradeAsk is a connected namespace whose machine is asked which it is, and
// what it answered.
type upgradeAsk struct {
	ns      proto.Namespace
	done    bool
	machine proto.Machine
	err     error
}

// upgradeJob is one machine being upgraded, and how that went.
type upgradeJob struct {
	// label is what the machine is called — the first of its namespaces, and
	// its host — and via the path to it: that namespace.
	label string
	via   []string
	done  bool
	up    proto.Upgraded
	err   error
}

// upgradeWalk is a /remote-upgrade under way. It is kept by reference —
// the answers of many machines fill it in.
type upgradeWalk struct {
	gen int
	// asks is the connected namespaces, as the menu lists them, and jobs the
	// machines found by them, once every one was asked: nil until then.
	asks []upgradeAsk
	jobs []upgradeJob
}

// upgradeMachineMsg carries which machine a namespace is on back from the
// background: ask at of /remote-upgrade number gen.
type upgradeMachineMsg struct {
	gen, at int
	machine proto.Machine
	err     error
}

// upgradeMachineDone carries how upgrading a machine went back from the
// background: job at of /remote-upgrade number gen.
type upgradeMachineDone struct {
	gen, at int
	up      proto.Upgraded
	err     error
}

// showRemoteUpgrade opens /remote-upgrade: it asks the machine of
// each connected namespace which it is, behind a line that says how far it is.
func (m Model) showRemoteUpgrade() (tea.Model, tea.Cmd) {
	m.namespaces()

	remotes := m.remotes()
	if len(remotes) == 0 {
		m.status = "no namespace of another machine is connected"

		return m, nil
	}

	m.upgradesGen++
	w := &upgradeWalk{gen: m.upgradesGen}
	m.upgrades = w
	m.mode = modeProgress
	m.status = ""

	api := m.api
	cmds := make([]tea.Cmd, 0, len(remotes))

	for at, ns := range remotes {
		w.asks = append(w.asks, upgradeAsk{ns: ns})

		cmds = append(cmds, func() tea.Msg {
			machine, err := api.Machine([]string{ns.ID})

			return upgradeMachineMsg{gen: w.gen, at: at, machine: machine, err: err}
		})
	}

	return m, tea.Batch(cmds...)
}

// upgradesKey handles a key pressed while a /remote-upgrade is waited
// for: esc gives up asking which machines there are. The upgrades under way
// are waited out — what was asked of other machines can't be taken back.
func (m *Model) upgradesKey(msg tea.KeyPressMsg) {
	if msg.String() == keyEsc && m.upgrades != nil && m.upgrades.jobs == nil {
		m.upgrades = nil
		m.showMenu()
	}
}

// onUpgradeMachine notes which machine a namespace is on, and once every one
// has answered, or failed to, asks each machine found to upgrade.
func (m Model) onUpgradeMachine(msg upgradeMachineMsg) (tea.Model, tea.Cmd) {
	w := m.upgrades
	if w == nil || msg.gen != w.gen || w.jobs != nil || msg.at >= len(w.asks) {
		return m, nil
	}

	ask := &w.asks[msg.at]
	ask.done, ask.machine, ask.err = true, msg.machine, msg.err

	if slices.ContainsFunc(w.asks, func(a upgradeAsk) bool { return !a.done }) {
		return m, nil
	}

	return m.upgradeMachines()
}

// upgradeMachines asks each machine the namespaces were found on to upgrade,
// once whichever of its namespaces leads to it — all in the background, behind
// a line that says how far they are. With no machine that answered, it says
// how asking went.
func (m Model) upgradeMachines() (tea.Model, tea.Cmd) {
	w := m.upgrades
	seen := map[string]bool{}
	w.jobs = []upgradeJob{}

	for _, ask := range w.asks {
		if ask.err != nil || seen[ask.machine.ID] {
			continue
		}

		// A machine that doesn't say which it is can't be told from another.
		if ask.machine.ID != "" {
			seen[ask.machine.ID] = true
		}

		w.jobs = append(w.jobs, upgradeJob{label: m.upgradeLabel(ask), via: []string{ask.ns.ID}})
	}

	if len(w.jobs) == 0 {
		return m.upgradesDone()
	}

	api := m.api
	cmds := make([]tea.Cmd, 0, len(w.jobs))

	for at, job := range w.jobs {
		cmds = append(cmds, func() tea.Msg {
			up, err := api.UpgradeMachine(job.via)

			return upgradeMachineDone{gen: w.gen, at: at, up: up, err: err}
		})
	}

	return m, tea.Batch(cmds...)
}

// upgradeLabel is what the machine of the namespace asked about is called:
// the namespace, as the menu labels it, and the machine's host.
func (m *Model) upgradeLabel(ask upgradeAsk) string {
	label, host := m.nsLabel(ask.ns.ID), ask.machine.Host

	if host == "" && ask.ns.Remote != nil {
		host = ask.ns.Remote.Host
	}

	if host == "" {
		return label
	}

	return label + " @ " + host
}

// onUpgradeMachineDone notes how upgrading a machine went, and once every one
// was upgraded, or wasn't, says so.
func (m Model) onUpgradeMachineDone(msg upgradeMachineDone) (tea.Model, tea.Cmd) {
	w := m.upgrades
	if w == nil || msg.gen != w.gen || msg.at >= len(w.jobs) {
		return m, nil
	}

	job := &w.jobs[msg.at]
	job.done, job.up, job.err = true, msg.up, msg.err

	if slices.ContainsFunc(w.jobs, func(j upgradeJob) bool { return !j.done }) {
		return m, nil
	}

	return m.upgradesDone()
}

// upgradesDone ends a /remote-upgrade: a line in the scrollback for each
// machine upgraded, and for each that wasn't — one that couldn't be asked
// which it is among them, by each of its namespaces — and the count of them
// in the header, over the main menu.
func (m Model) upgradesDone() (tea.Model, tea.Cmd) {
	w := m.upgrades

	var (
		cmds                     []tea.Cmd
		upgraded, failed, latest int
	)

	for _, ask := range w.asks {
		if ask.err != nil {
			failed++

			cmds = append(cmds, m.printNotice(attach.NotUpgradedNotice(m.upgradeLabel(ask), ask.err.Error())))
		}
	}

	for _, job := range w.jobs {
		switch {
		case job.err != nil:
			failed++

			cmds = append(cmds, m.printNotice(attach.NotUpgradedNotice(job.label, job.err.Error())))
		case job.up.To == job.up.From:
			latest++
		default:
			upgraded++

			cmds = append(cmds, m.printNotice(attach.UpgradedMachineNotice(job.label, job.up.To)))
		}
	}

	m.upgrades = nil
	m.showMenu()
	m.status = upgradesStatus(upgraded, failed, latest)

	if len(cmds) == 0 {
		return m, nil
	}

	return m, tea.Sequence(cmds...)
}

// upgradesStatus is what the header says after a /remote-upgrade that
// upgraded so many machines, failed to upgrade so many, and found so many on
// the latest release already.
func upgradesStatus(upgraded, failed, latest int) string {
	parts := []string{"upgraded tm on no machine"}
	if upgraded > 0 {
		parts[0] = "upgraded tm on " + count(upgraded, "machine")
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not upgraded")
	}

	if latest > 0 {
		parts = append(parts, strconv.Itoa(latest)+" on the latest release already")
	}

	return strings.Join(parts, ", ")
}

// viewUpgrades shows how far a /remote-upgrade is: with asking which
// machines the connected namespaces are on, or with upgrading them.
func (m Model) viewUpgrades() string {
	w := m.upgrades

	what, done, total := "Asking the connected namespaces which machines they are on", 0, len(w.asks)
	footer := "a machine that is off is waited for; esc gives up"

	for _, a := range w.asks {
		if a.done {
			done++
		}
	}

	if w.jobs != nil {
		what, done, total = "Upgrading tm on "+count(len(w.jobs), "machine"), 0, len(w.jobs)
		footer = "each installs the latest release and restarts its server; its sessions keep running"

		for _, j := range w.jobs {
			if j.done {
				done++
			}
		}
	}

	return m.progressBox("tm - remote upgrade", what, done, total, footer)
}

// progressBox is the screen of something waited for on other machines: a
// line that says what, and a bar that says how far it is, done of total.
func (m Model) progressBox(title, what string, done, total int, footer string) string {
	inner := m.width - boxChrome

	bar := progressBar(done, total, max(1, min(barWidth, inner-2))) + " " +
		strconv.Itoa(done) + " of " + strconv.Itoa(total)

	lines := ansi.Wrap(what+ellipsis, inner, "") + "\n" + ansi.Wrap(bar, inner, "")

	return m.box(title, []string{lines}) + "\n" + m.footer(footer)
}
