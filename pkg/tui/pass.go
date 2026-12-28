package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /pass-namespaces has a machine connect namespaces another machine has, so
// that it reaches them without the machines in between: with x connected
// here, and y connected on x, it leaves y connected here too — or on any other
// machine in reach — on a connection of its own that works while x is down.
//
// It first looks at what there is: this machine says what it has connected,
// then each of those machines is asked the same through it, and theirs in
// turn, proto.MaxHops machines far (see passWalk). That can take a while —
// a machine wakes its connections to answer, and one that is off is waited
// for — so the menu gives way to a line that says how far it is. Then it asks
// which machine is to connect — the one of the namespace the menu is in comes
// first — and lists the namespaces that machine hasn't got, in a picker that
// selects several (see picker.setMulti): all selected but this machine's own,
// which passing shares, and those out of reach. Enter passes what is
// selected, again behind a line that says how far it is, and how it went is
// said for each namespace on a line of its own, which stays in the scrollback.
// Esc goes back a step (see back): from the namespaces to the machines.

// passJob is one namespace being passed, and how that went.
type passJob struct {
	src     client.ReachSource
	done    bool
	already bool
	err     error
}

// passWalk is a /pass-namespaces under way: what it found, and how far it
// is. It is kept by reference — the answers of many machines fill it in.
type passWalk struct {
	// Reach is the machines found, this one first, and the namespaces found
	// (see client.Reach).
	*client.Reach

	// labels is what each namespace found is shown as, by its id (see
	// relabel).
	labels map[string]string

	gen int
	// asked counts the machines asked what they have connected, and answered
	// those that did, or failed to.
	asked, answered int
	// dest is the machine picked to connect namespaces, already how many of
	// those found it has, and jobs what is being passed to it.
	dest    client.ReachMachine
	already int
	jobs    []passJob
	// copying is set when it is a /copy-settings that looks for the machines
	// (see copysettings.go), and installing when it is /service's remote-install
	// (see remoteservice.go).
	copying    *settingsCopy
	installing bool
	// services is how the login service stands on each machine that installing
	// asked, by the path to it.
	services map[string]serviceFound
	// others is the machines those list to select from (see showOthers).
	others []client.ReachTarget
}

// relabel names what was found, once all of it is, so that no two rows read
// the same: namespaces that share a name, wherever they were found, carry the
// start of their ids (see client.DisplayNames), and so do the machines called
// by them.
func (w *passWalk) relabel() {
	list := make([]proto.Namespace, 0, len(w.Sources))
	for _, src := range w.Sources {
		list = append(list, src.NS)
	}

	w.labels = client.DisplayNames(list)

	for i := range w.Machines {
		mc := &w.Machines[i]

		if len(mc.Via) == 0 {
			if def, ok := client.DefaultNamespace(list); ok {
				mc.Label = w.labels[def.ID]
			}

			continue
		}

		path := make([]string, 0, len(mc.Via))
		for _, id := range mc.Via {
			path = append(path, w.labels[id])
		}

		last := len(path) - 1
		mc.Label, mc.Far = path[last], strings.Join(path[:last], " > ")
	}
}

// remotes is the namespaces of other machines.
func (m *Model) remotes() []proto.Namespace {
	var out []proto.Namespace

	for _, n := range m.nsList {
		if n.IsRemote() {
			out = append(out, n)
		}
	}

	return out
}

// passMachineMsg carries what a machine answered about itself back from the
// background: the one at the end of via, asked by /pass-namespaces number gen.
type passMachineMsg struct {
	gen     int
	via     []string
	machine proto.Machine
	err     error
	// service is how its login service stands, when that is asked too.
	service *serviceFound
}

// askMachine asks the machine at the end of via which it is and what it has
// connected, and how its login service stands when that is to be installed.
func (m Model) askMachine(via []string) tea.Cmd {
	api, gen, installing := m.api, m.pass.gen, m.pass.installing && len(via) > 0

	m.pass.asked++

	return patient(func() tea.Msg {
		machine, err := api.Machine(via)
		msg := passMachineMsg{gen: gen, via: via, machine: machine, err: err}

		if err == nil && installing {
			state, err := api.ServiceState(via)
			msg.service = &serviceFound{state, err}
		}

		return msg
	})
}

// showPass opens /pass-namespaces: it starts looking at what the machines in
// reach have connected, from this one, behind a line that says how far it is.
func (m Model) showPass() (tea.Model, tea.Cmd) { return m.lookAround(passWalk{}) }

// lookAround starts w, a look at the machines in reach for what it says it is
// for.
func (m Model) lookAround(w passWalk) (tea.Model, tea.Cmd) {
	m.namespaces()

	m.passGen++
	w.gen, w.Reach = m.passGen, client.NewReach(m.nsList)
	m.pass = &w
	m.mode = modeProgress
	m.status = ""

	return m, m.askMachine(nil)
}

// onPassMachine takes a machine's answer: the machine and what it has
// connected are noted, and each of those machines not asked yet is asked in
// turn, while the path to it is no longer than proto.MaxHops. Once every
// machine asked has answered, the menu asks which machine is to connect, for a
// /copy-settings whose settings to copy, or where to install the service.
func (m Model) onPassMachine(msg passMachineMsg) (tea.Model, tea.Cmd) {
	w := m.pass
	if w == nil || msg.gen != w.gen || w.jobs != nil {
		return m, nil
	}

	w.answered++

	if msg.service != nil {
		w.services[pathKey(msg.via)] = *msg.service
	}

	if len(msg.via) == 0 && msg.err != nil {
		m.pass = nil
		m.showMenu()
		m.status = msg.err.Error()

		return m, nil
	}

	var cmds []tea.Cmd

	for _, via := range w.Answer(msg.via, msg.machine, msg.err) {
		cmds = append(cmds, m.askMachine(via))
	}

	if w.answered < w.asked {
		return m, tea.Batch(cmds...)
	}

	w.relabel()

	switch {
	case w.copying != nil:
		m.showCopyFrom()
	case w.installing:
		m.showInstallOn()
	default:
		m.showPassTo()
	}

	return m, nil
}

// leavePass gives up what was found in reach, or looking for it, and goes back to
// where that was started: the main menu, or /service's list. The next look finds
// what there is anew.
func (m *Model) leavePass() {
	installing := m.pass != nil && m.pass.installing
	m.pass = nil
	m.showMenu()

	if installing {
		m.showService()
	}
}

// showPassTo asks which machine is to connect namespaces: the machine of the
// namespace the menu is in first, then this one, then the others as they
// were found.
func (m *Model) showPassTo() {
	w := m.pass
	if w == nil {
		m.showMenu()

		return
	}

	order := make([]int, 0, len(w.Machines))

	if at, found := w.MachineOf(m.ns); found {
		order = append(order, at)
	}

	for i := range w.Machines {
		if !slices.Contains(order, i) {
			order = append(order, i)
		}
	}

	items := make([]pickerItem, 0, len(order))

	for _, i := range order {
		items = append(items, machineRow(w.Machines[i], markOnline, i))
	}

	alignDescs(items)
	m.openPicker(pickPassTo, "Pass namespaces to:", items)
}

// machineRow is the row of machine mc, marked with how it is doing, in a list to
// pick machines from: as a namespace's has it (see nsDesc).
func machineRow(mc client.ReachMachine, mark remoteMark, payload any) pickerItem {
	desc := mark.glyph() + " " + mc.Host

	switch {
	case len(mc.Via) == 0:
		desc, mark = "this machine", markNone
	case mc.Far != "":
		desc += ", through " + mc.Far
	}

	return pickerItem{
		label: mc.Label, also: []string{mc.Host}, desc: desc, mark: mark, markAt: -1, payload: payload,
	}
}

// showOthers lists the machines in reach but from, for purpose under prompt, to
// have those selected do something (see startSelected): every one is but those
// out of reach. tell, when set, says more in the row of one that isn't, or
// deselects it.
func (m *Model) showOthers(
	from client.ReachMachine, purpose pickPurpose, prompt string, tell func(via []string, row *pickerItem),
) {
	w := m.pass
	w.others = w.Others(from)

	items := make([]pickerItem, 0, len(w.others))

	for i := range w.others {
		t := &w.others[i]
		mark := markOnline

		if t.Offline {
			// Its namespace is what names it: no machine answered by it.
			t.Label, mark = w.labels[t.Via[len(t.Via)-1]], markOffline
		}

		it := machineRow(t.ReachMachine, mark, i)
		it.checked = !t.Offline

		if tell != nil && !t.Offline {
			tell(t.Via, &it)
		}

		items = append(items, it)
	}

	if len(items) == 0 {
		m.pass = nil
		m.showMenu()
		m.status = "no other machine is in reach"

		return
	}

	alignDescs(items)
	m.openPicker(purpose, prompt, items)
	m.pick.setMulti()
	m.status = m.pick.multiHint()
}

// startSelected has the machines selected in the list of showOthers do task,
// those the filter hides too. With none selected the list stays, saying how to
// select one.
func (m Model) startSelected(task fleetTask) (tea.Model, tea.Cmd) {
	selected := m.selectedAt(len(m.pass.others))
	jobs := make([]fleetJob, 0, len(selected))

	for _, i := range selected {
		t := m.pass.others[i]
		label := t.Label

		if len(t.Via) > 0 {
			label += " @ " + t.Host
		}

		jobs = append(jobs, fleetJob{label: label, via: t.Via})
	}

	if len(jobs) == 0 {
		m.status = "nothing is selected: space selects a machine"

		return m, nil
	}

	m.pass = nil

	return m.startJobs(task, nil, jobs)
}

// selectedAt is where the rows selected in a list of n things are, by the
// places their payloads say.
func (m Model) selectedAt(n int) []int {
	var out []int

	for _, it := range m.pick.checked() {
		if i, ok := it.payload.(int); ok && i < n {
			out = append(out, i)
		}
	}

	return out
}

// selectPass takes the row Enter was pressed on in a step of
// /pass-namespaces: the machine that is to connect, for which the namespaces
// are then listed, or — in that list, where the row doesn't matter — the
// go-ahead to pass what is selected.
func (m Model) selectPass(payload any) (tea.Model, tea.Cmd) {
	if m.pass == nil {
		m.showMenu()

		return m, nil
	}

	if m.pickFor == pickPassNamespaces {
		return m.passSelected()
	}

	if i, ok := payload.(int); ok && i < len(m.pass.Machines) {
		m.showPassNamespaces(m.pass.Machines[i])
	}

	return m, nil
}

// showPassNamespaces lists the namespaces found that machine dest hasn't got
// and that aren't its own, every one selected but this machine's own and
// those out of reach; with nothing to list, the header says so.
func (m *Model) showPassNamespaces(dest client.ReachMachine) {
	w := m.pass
	w.dest, w.already = dest, 0

	items := make([]pickerItem, 0, len(w.Sources))

	for i, src := range w.Sources {
		switch {
		case src.Host == dest.ID:
			continue
		case dest.Connected[src.NS.ID]:
			w.already++

			continue
		}

		n := src.NS
		name := w.labels[n.ID]

		item := pickerItem{label: name, text: name, also: hostOf(n), payload: i, checked: !src.Local && !src.Offline}

		if src.Local {
			item.desc = "this machine's, to be shared"
		} else {
			// How the machine that has it reaches it matters only when it can't.
			if n.State = ""; src.Offline {
				n.State = proto.StateOffline
			}

			item.desc, item.mark, item.markAt = m.nsDesc(n), markOf(n), -1
		}

		items = append(items, item)
	}

	if len(items) == 0 {
		m.pass = nil
		m.showMenu()
		m.status = passStatus(dest.Label, 0, 0, w.already)

		return
	}

	alignDescs(items)
	m.openPicker(pickPassNamespaces, "Pass to "+dest.Label+":", items)
	m.pick.setMulti()
	m.status = m.pick.multiHint()
}

// passDoneMsg carries how passing a namespace went back from the background:
// job at of /pass-namespaces number gen.
type passDoneMsg struct {
	gen, at int
	already bool
	err     error
}

// passSelected passes the namespaces selected in the list, those the filter
// hides too, to the machine picked — each asked for in the background, behind
// a line that says how far they are. With none selected the list stays,
// saying how to select one.
func (m Model) passSelected() (tea.Model, tea.Cmd) {
	w := m.pass

	var jobs []passJob

	for _, it := range m.pick.checked() {
		if i, ok := it.payload.(int); ok && i < len(w.Sources) {
			jobs = append(jobs, passJob{src: w.Sources[i]})
		}
	}

	if len(jobs) == 0 {
		m.status = "nothing is selected: space selects a namespace"

		return m, nil
	}

	w.jobs = jobs
	m.mode = modeProgress
	m.status = ""

	api := m.api
	cmds := make([]tea.Cmd, 0, len(jobs))

	for at, job := range jobs {
		p := client.PassOf(job.src, w.dest)

		cmds = append(cmds, patient(func() tea.Msg {
			already, err := api.PassNamespace(p)

			return passDoneMsg{gen: w.gen, at: at, already: already, err: err}
		}))
	}

	return m, tea.Batch(cmds...)
}

// onPassDone notes how passing a namespace went, and once all of them were
// passed, or weren't, says so: a line in the scrollback for each, and the
// count of them in the header, over the main menu.
func (m Model) onPassDone(msg passDoneMsg) (tea.Model, tea.Cmd) {
	w := m.pass
	if w == nil || msg.gen != w.gen || msg.at >= len(w.jobs) {
		return m, nil
	}

	w.jobs[msg.at].done, w.jobs[msg.at].already, w.jobs[msg.at].err = true, msg.already, msg.err

	if slices.ContainsFunc(w.jobs, func(j passJob) bool { return !j.done }) {
		return m, nil
	}

	m.pass = nil
	m.showMenu()

	var (
		cmds                  []tea.Cmd
		passed, failed, known int
	)

	known = w.already

	for _, job := range w.jobs {
		name := client.PassedName(job.src)

		switch {
		case job.already:
			known++
		case job.err != nil:
			failed++

			cmds = append(cmds, m.printNotice(attach.NotPassedNotice(name, w.dest.Label, job.err.Error())))
		default:
			passed++

			cmds = append(cmds, m.printNotice(attach.PassedNotice(name, w.dest.Label)))
		}
	}

	m.status = passStatus(w.dest.Label, passed, failed, known)

	if len(cmds) == 0 {
		return m, nil
	}

	return m, tea.Sequence(cmds...)
}

// passStatus is what the header says after a /pass-namespaces to the machine
// called to that passed so many namespaces, failed to pass so many, and found
// so many connected there already.
func passStatus(to string, passed, failed, already int) string {
	if passed+failed+already == 0 {
		return "there are no namespaces to pass to " + to
	}

	parts := []string{"passed nothing new to " + to}
	if passed > 0 {
		parts[0] = "passed " + count(passed, "namespace") + " to " + to
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not passed")
	}

	if already > 0 {
		parts = append(parts, strconv.Itoa(already)+" already connected there")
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

// barWidth is the most cells the bar of a progress line takes.
const barWidth = 30

// progressBar is a bar that is full once done of total are: "[####----]".
func progressBar(done, total, width int) string {
	full := 0
	if total > 0 {
		full = min(width, done*width/total)
	}

	return "[" + strings.Repeat("#", full) + strings.Repeat("-", width-full) + "]"
}

// viewProgress shows how far what is waited for on other machines is: a
// /remote-upgrade, a /remote-configure, the copying of a /copy-settings or the
// installing of /service's remote-install (see viewFleet), or a /pass-namespaces
// — with looking at what the machines in reach have connected, as the last two
// do too, or with passing the namespaces selected.
func (m Model) viewProgress() string {
	if m.fleet != nil {
		return m.viewFleet()
	}

	w := m.pass
	if w == nil {
		return m.viewPick()
	}

	what, done, total := "Asking the machines in reach what they have connected", w.answered, w.asked
	footer := giveUpFooter

	if w.jobs != nil {
		what, done, total = "Passing "+count(len(w.jobs), "namespace")+" to "+w.dest.Label, 0, len(w.jobs)
		footer = "each is asked of its machine, and of the one it is passed to"

		for _, j := range w.jobs {
			if j.done {
				done++
			}
		}
	}

	title := "tm - pass namespaces"

	switch {
	case w.copying != nil:
		title = copyTitle
	case w.installing:
		title = installTitle
	}

	return m.progressBox(title, what, done, total, footer)
}
