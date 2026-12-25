package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// The fleet is the machines of the connected namespaces, for the commands that
// have each of them do something: /remote-upgrade and /remote-configure. What
// /copy-settings and /service's remote-install have the machines picked in them
// do goes the same way, but for the first step: they know them by then.
//
// Such a command first asks the machine of each namespace which it is, so that
// one with several namespaces connected here does it once; then it asks each
// machine, all at the same time. Either can take a while — a machine that is off
// is waited for — so the menu gives way to a line that says how far it is (see
// viewProgress). How it went is said for each machine on a line of its own,
// which stays in the scrollback.

// fleetTask is what a command has each machine do.
type fleetTask struct {
	// title is the box's, doing what the line says while the machines are at it,
	// which says how many they are after it, and footer what else there is to
	// know then.
	title  string
	doing  string
	footer string
	// do asks the machine at the end of path via. It runs off to the side, so it
	// uses nothing of the Model.
	do func(via []string) (fleetAnswer, error)
	// then, when set, goes on with what the machines of w answered, in place of
	// saying how it went: the task only asked something, and can be given up.
	// giveUp then opens the step before.
	then   func(m Model, w *fleetWalk) (tea.Model, tea.Cmd)
	giveUp func(m *Model)
	// done and failed are the lines left in the scrollback for a machine called
	// name that did it, or didn't, and status what the header says after: how
	// many did it, didn't, and had nothing to do.
	done   func(name, now string) string
	failed func(name, reason string) string
	status func(done, failed, same int) string
}

// fleetAnswer is what a machine answered: whether what it was asked changed
// something there, and what that is now — its release, a setting's value — or,
// when it was asked that, how its tm is set.
type fleetAnswer struct {
	now     string
	changed bool
	set     []proto.Setting
	// service is what it answered when it was asked to install its login service.
	service proto.ServiceInstalled
}

// fleetAsk is a connected namespace whose machine is asked which it is, and
// what it answered.
type fleetAsk struct {
	client.MachineAsk

	done bool
}

// fleetJob is one machine that was asked, and how that went.
type fleetJob struct {
	fleetAnswer

	// label is what the machine is called — the first of its namespaces, and
	// its host — and via the path to it: that namespace.
	label string
	via   []string

	answered bool
	err      error
}

// fleetWalk is a fleetTask under way. It is kept by reference — the answers of
// many machines fill it in.
type fleetWalk struct {
	fleetTask

	gen int
	// asks is the connected namespaces, as the menu lists them, and jobs the
	// machines found by them, once every one was asked: nil until then.
	asks []fleetAsk
	jobs []fleetJob
}

// fleetMachineMsg carries which machine a namespace is on back from the
// background: ask at of walk number gen.
type fleetMachineMsg struct {
	gen, at int
	machine proto.Machine
	err     error
}

// fleetDoneMsg carries how asking a machine went back from the background: job
// at of walk number gen.
type fleetDoneMsg struct {
	fleetAnswer

	gen, at int
	err     error
}

// NoFleet is what a command for the fleet says when there is none.
const NoFleet = "no namespace of another machine is connected"

// startFleet has the machine of each connected namespace do task: it asks each
// which it is first, behind a line that says how far it is.
func (m Model) startFleet(task fleetTask) (tea.Model, tea.Cmd) {
	m.namespaces()

	remotes := m.remotes()
	if len(remotes) == 0 {
		m.status = NoFleet

		return m, nil
	}

	m.fleetGen++
	w := &fleetWalk{fleetTask: task, gen: m.fleetGen}
	m.fleet = w
	m.mode = modeProgress
	m.status = ""

	api := m.api
	cmds := make([]tea.Cmd, 0, len(remotes))

	for at, ns := range remotes {
		w.asks = append(w.asks, fleetAsk{NS: ns})

		cmds = append(cmds, patient(func() tea.Msg {
			machine, err := api.Machine([]string{ns.ID})

			return fleetMachineMsg{gen: w.gen, at: at, machine: machine, err: err}
		}))
	}

	return m, tea.Batch(cmds...)
}

// onFleetMachine notes which machine a namespace is on, and once every one has
// answered, or failed to, asks each machine found.
func (m Model) onFleetMachine(msg fleetMachineMsg) (tea.Model, tea.Cmd) {
	w := m.fleet
	if w == nil || msg.gen != w.gen || w.jobs != nil || msg.at >= len(w.asks) {
		return m, nil
	}

	ask := &w.asks[msg.at]
	ask.done, ask.Machine, ask.Err = true, msg.machine, msg.err

	if slices.ContainsFunc(w.asks, func(a fleetAsk) bool { return !a.done }) {
		return m, nil
	}

	return m.askFleet()
}

// askFleet asks each machine the namespaces were found on, once whichever of
// its namespaces leads to it — all in the background, behind a line that says
// how far they are. With no machine that answered, it says how that went.
func (m Model) askFleet() (tea.Model, tea.Cmd) {
	w := m.fleet
	w.jobs = []fleetJob{}

	asks := make([]client.MachineAsk, 0, len(w.asks))
	for _, ask := range w.asks {
		asks = append(asks, ask.MachineAsk)
	}

	for _, mc := range client.Machines(asks, m.nsLabel) {
		w.jobs = append(w.jobs, fleetJob{label: mc.Label, via: mc.Via})
	}

	return m.runFleet()
}

// startJobs has each of the machines jobs are for do task, for a command that
// knows which they are: asks is how finding that out went, if it is to be said
// for those that didn't answer.
func (m Model) startJobs(task fleetTask, asks []fleetAsk, jobs []fleetJob) (tea.Model, tea.Cmd) {
	m.fleetGen++
	m.fleet = &fleetWalk{fleetTask: task, gen: m.fleetGen, asks: asks, jobs: jobs}
	m.mode = modeProgress
	m.status = ""

	return m.runFleet()
}

// runFleet asks the machine of each job, all in the background.
func (m Model) runFleet() (tea.Model, tea.Cmd) {
	w := m.fleet

	if len(w.jobs) == 0 {
		return m.fleetDone()
	}

	cmds := make([]tea.Cmd, 0, len(w.jobs))

	for at, job := range w.jobs {
		cmds = append(cmds, patient(func() tea.Msg {
			res, err := w.do(job.via)

			return fleetDoneMsg{fleetAnswer: res, gen: w.gen, at: at, err: err}
		}))
	}

	return m, tea.Batch(cmds...)
}

// onFleetDone notes how asking a machine went, and once every one has answered
// says so.
func (m Model) onFleetDone(msg fleetDoneMsg) (tea.Model, tea.Cmd) {
	w := m.fleet
	if w == nil || msg.gen != w.gen || msg.at >= len(w.jobs) {
		return m, nil
	}

	job := &w.jobs[msg.at]
	job.answered, job.fleetAnswer, job.err = true, msg.fleetAnswer, msg.err

	if slices.ContainsFunc(w.jobs, func(j fleetJob) bool { return !j.answered }) {
		return m, nil
	}

	return m.fleetDone()
}

// fleetDone ends a walk: a line in the scrollback for each machine that did
// what it was asked, and for each that didn't — one that couldn't be asked
// which it is among them, by each of its namespaces — and the count of them in
// the header, over the main menu. A task that asked something goes on with that.
func (m Model) fleetDone() (tea.Model, tea.Cmd) {
	w := m.fleet

	if w.then != nil {
		m.fleet = nil

		return w.then(m, w)
	}

	var (
		cmds               []tea.Cmd
		done, failed, same int
	)

	for _, ask := range w.asks {
		if ask.Err != nil {
			failed++

			cmds = append(cmds, m.printNotice(w.failed(ask.Label(m.nsLabel(ask.NS.ID)), ask.Err.Error())))
		}
	}

	for _, job := range w.jobs {
		switch {
		case job.err != nil:
			failed++

			cmds = append(cmds, m.printNotice(w.failed(job.label, job.err.Error())))
		case !job.changed:
			same++
		default:
			done++

			cmds = append(cmds, m.printNotice(w.done(job.label, job.now)))
		}
	}

	m.fleet = nil
	m.showMenu()
	m.status = w.status(done, failed, same)

	if len(cmds) == 0 {
		return m, nil
	}

	return m, tea.Sequence(cmds...)
}

// fleetStatus is what the header says after a walk: did, as "upgraded tm on",
// so many machines, failedAs so many that didn't, and sameAs so many that had
// nothing to do.
func fleetStatus(did string, done, failed, same int, failedAs, sameAs string) string {
	parts := []string{did + " no machine"}
	if done > 0 {
		parts[0] = did + " " + count(done, "machine")
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" "+failedAs)
	}

	if same > 0 {
		parts = append(parts, strconv.Itoa(same)+" "+sameAs)
	}

	return strings.Join(parts, ", ")
}

// giveUpFooter is under the line that says how far asking the machines something
// is, which changes nothing there.
const giveUpFooter = "a machine that is off is waited for; esc gives up"

// viewFleet shows how far a walk is: with asking which machines the connected
// namespaces are on, or with asking those.
func (m Model) viewFleet() string {
	w := m.fleet

	what, done, total := "Asking the connected namespaces which machines they are on", 0, len(w.asks)
	footer := giveUpFooter

	for _, a := range w.asks {
		if a.done {
			done++
		}
	}

	if w.jobs != nil {
		what, done, total = w.doing+" "+count(len(w.jobs), "machine"), 0, len(w.jobs)
		footer = w.footer

		for _, j := range w.jobs {
			if j.answered {
				done++
			}
		}
	}

	return m.progressBox(w.title, what, done, total, footer)
}

// progressBox is the screen of something waited for on other machines: a
// line that says what, and a bar that says how far it is, done of total.
func (m Model) progressBox(title, what string, done, total int, footer string) string {
	bar := progressBar(done, total, max(1, min(barWidth, m.width-2))) + " " +
		strconv.Itoa(done) + " of " + strconv.Itoa(total)

	lines := ansi.Wrap(what+m.dots(), m.width, "") + "\n" + ansi.Wrap(bar, m.width, "")

	return m.box(title, []string{lines}) + "\n" + m.footer(footer)
}
