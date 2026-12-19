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

// passMachine is a machine a /pass-namespaces found.
type passMachine struct {
	// id tells it from the others, label is what it is called in the menu —
	// the namespace it was reached by — and host its hostname.
	id, label, host string
	// via is the path to it: the namespaces to go through, none for this
	// machine. far names those before the last, for a machine not connected
	// here itself.
	via []string
	far string
	// connected is the namespaces it has connected, by id.
	connected map[string]bool
}

// passSource is a namespace a /pass-namespaces found, which a machine could
// be made to connect.
type passSource struct {
	ns proto.Namespace
	// from is the path to the machine that has it — connected, or, for one
	// of this machine's own (local), as its own.
	from  []string
	local bool
	// host is the id of the machine it lives on, once that machine answered;
	// offline says it couldn't be asked, or didn't answer.
	host    string
	offline bool
}

// passJob is one namespace being passed, and how that went.
type passJob struct {
	src     passSource
	done    bool
	already bool
	err     error
}

// passWalk is a /pass-namespaces under way: what it found, and how far it
// is. It is kept by reference — the answers of many machines fill it in.
type passWalk struct {
	gen int
	// machines is the machines found, this one first, and seen where each is
	// in it, by id; sources is the namespaces found, and have where each is
	// in it, by id.
	machines []passMachine
	seen     map[string]int
	sources  []passSource
	have     map[string]int
	// asked counts the machines asked what they have connected, and answered
	// those that did, or failed to.
	asked, answered int
	// dest is the machine picked to connect namespaces, already how many of
	// those found it has, and jobs what is being passed to it.
	dest    passMachine
	already int
	jobs    []passJob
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
}

// askMachine asks the machine at the end of via which it is and what it has
// connected.
func (m Model) askMachine(via []string) tea.Cmd {
	api, gen := m.api, m.pass.gen

	m.pass.asked++

	return func() tea.Msg {
		machine, err := api.Machine(via)

		return passMachineMsg{gen: gen, via: via, machine: machine, err: err}
	}
}

// showPass opens /pass-namespaces: it starts looking at what the machines in
// reach have connected, from this one, behind a line that says how far it is.
func (m Model) showPass() (tea.Model, tea.Cmd) {
	m.namespaces()

	m.passGen++
	m.pass = &passWalk{gen: m.passGen, seen: map[string]int{}, have: map[string]int{}}
	m.mode = modeProgress
	m.status = ""

	return m, m.askMachine(nil)
}

// passKey handles a key pressed while a /pass-namespaces is waited for: esc
// gives up looking at what there is. A pass under way is waited out — what
// was asked of other machines can't be taken back.
func (m *Model) passKey(msg tea.KeyPressMsg) {
	if msg.String() == keyEsc && m.pass != nil && m.pass.jobs == nil {
		m.pass = nil
		m.showMenu()
	}
}

// onPassMachine takes a machine's answer: the machine and what it has
// connected are noted, and each of those machines not asked yet is asked in
// turn, while the path to it is no longer than proto.MaxHops. Once every
// machine asked has answered, the menu asks which machine is to connect.
func (m Model) onPassMachine(msg passMachineMsg) (tea.Model, tea.Cmd) {
	w := m.pass
	if w == nil || msg.gen != w.gen || w.jobs != nil {
		return m, nil
	}

	w.answered++

	if len(msg.via) == 0 {
		if msg.err != nil {
			m.pass = nil
			m.showMenu()
			m.status = msg.err.Error()

			return m, nil
		}

		m.passLocals(msg.machine.ID)
	}

	var cmds []tea.Cmd

	switch src := m.passReached(msg); {
	case msg.err != nil:
		src.offline = true
	default:
		if src != nil {
			src.host = msg.machine.ID
		}

		cmds = m.passExpand(msg, src)
	}

	if w.answered < w.asked {
		return m, tea.Batch(cmds...)
	}

	m.showPassTo()

	return m, nil
}

// passLocals notes this machine's own namespaces as ones that can be passed:
// they live on the machine with id host.
func (m *Model) passLocals(host string) {
	w := m.pass

	for _, n := range m.nsList {
		if !n.IsRemote() {
			w.have[n.ID] = len(w.sources)
			w.sources = append(w.sources, passSource{ns: n, local: true, host: host})
		}
	}
}

// passReached is the namespace the machine that answered msg was reached by:
// the last of its path, nil for this machine.
func (m *Model) passReached(msg passMachineMsg) *passSource {
	if len(msg.via) == 0 {
		return nil
	}

	return &m.pass.sources[m.pass.have[msg.via[len(msg.via)-1]]]
}

// passExpand notes the machine that answered msg — reached by namespace src,
// nil for this machine — unless it is known, and what it has connected; it
// returns the questions to the machines of those namespaces not seen before.
func (m *Model) passExpand(msg passMachineMsg, src *passSource) []tea.Cmd {
	w := m.pass

	if _, known := w.seen[msg.machine.ID]; known {
		return nil
	}

	mc := passMachine{id: msg.machine.ID, host: msg.machine.Host, via: msg.via, connected: map[string]bool{}}

	if src == nil {
		mc.label = m.nsLabel(m.defaultNamespace())
	} else {
		mc.label = m.passName(src.ns)
		mc.far = m.passPath(msg.via[:len(msg.via)-1])
	}

	var cmds []tea.Cmd

	for _, c := range msg.machine.Connected {
		mc.connected[c.ID] = true

		if _, known := w.have[c.ID]; known {
			continue
		}

		offline := strings.HasPrefix(c.State, proto.StateOffline)

		w.have[c.ID] = len(w.sources)
		w.sources = append(w.sources, passSource{ns: c, from: msg.via, offline: offline})

		if !offline && len(msg.via) < proto.MaxHops {
			cmds = append(cmds, m.askMachine(append(slices.Clone(msg.via), c.ID)))
		}
	}

	w.seen[mc.id] = len(w.machines)
	w.machines = append(w.machines, mc)

	return cmds
}

// passName is what namespace ns is called in the menu: as its label says,
// for one this machine knows, and by its name there otherwise.
func (m *Model) passName(ns proto.Namespace) string {
	if _, ok := m.nsNames[ns.ID]; ok {
		return m.nsLabel(ns.ID)
	}

	return ns.Name
}

// passPath names the namespaces of path via, in the order they are gone
// through.
func (m *Model) passPath(via []string) string {
	names := make([]string, 0, len(via))

	for _, id := range via {
		names = append(names, m.passName(m.pass.sources[m.pass.have[id]].ns))
	}

	return strings.Join(names, " > ")
}

// showPassTo asks which machine is to connect namespaces: the machine of the
// namespace the menu is in first, then this one, then the others as they
// were found.
func (m *Model) showPassTo() {
	w := m.pass

	order := make([]int, 0, len(w.machines))

	if i, ok := w.have[m.ns]; ok {
		if at, found := w.seen[w.sources[i].host]; found {
			order = append(order, at)
		}
	}

	for i := range w.machines {
		if !slices.Contains(order, i) {
			order = append(order, i)
		}
	}

	items := make([]pickerItem, 0, len(order))

	for _, i := range order {
		mc := w.machines[i]

		hint := "@ " + mc.host
		mark := markOnline

		switch {
		case i == 0:
			hint, mark = "this machine", markNone
		case mc.far != "":
			hint += ", through " + mc.far
		}

		items = append(items, pickerItem{
			label: mc.label, text: mc.label + " " + mc.host, hint: hint, mark: mark, markAt: -1, payload: i,
		})
	}

	m.openPicker(pickPassTo, "Pass namespaces to:", items)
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

	if i, ok := payload.(int); ok && i < len(m.pass.machines) {
		m.showPassNamespaces(m.pass.machines[i])
	}

	return m, nil
}

// showPassNamespaces lists the namespaces found that machine dest hasn't got
// and that aren't its own, every one selected but this machine's own and
// those out of reach; with nothing to list, the header says so.
func (m *Model) showPassNamespaces(dest passMachine) {
	w := m.pass
	w.dest, w.already = dest, 0

	items := make([]pickerItem, 0, len(w.sources))

	for i, src := range w.sources {
		switch {
		case src.host == dest.id:
			continue
		case dest.connected[src.ns.ID]:
			w.already++

			continue
		}

		n := src.ns
		name := m.passName(n)

		item := pickerItem{label: name, text: name, payload: i, checked: !src.local && !src.offline}

		if src.local {
			item.hint = "this machine's, to be shared"
		} else {
			// How the machine that has it reaches it matters only when it can't.
			if n.State = ""; src.offline {
				n.State = proto.StateOffline
			}

			item.text += " " + n.Remote.Host
			item.hint, item.mark, item.markAt = nsHint(n), markOf(n), -1
		}

		items = append(items, item)
	}

	if len(items) == 0 {
		m.pass = nil
		m.showMenu()
		m.status = passStatus(dest.label, 0, 0, w.already)

		return
	}

	m.openPicker(pickPassNamespaces, "Pass to "+dest.label+":", items)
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
		if i, ok := it.payload.(int); ok && i < len(w.sources) {
			jobs = append(jobs, passJob{src: w.sources[i]})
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
		p := proto.Pass{ID: job.src.ns.ID, Name: job.src.ns.Name, From: job.src.from, To: w.dest.via}
		if job.src.ns.Remote != nil {
			p.Host = job.src.ns.Remote.Host
		}

		cmds = append(cmds, func() tea.Msg {
			already, err := api.PassNamespace(p)

			return passDoneMsg{gen: w.gen, at: at, already: already, err: err}
		})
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
		name := job.src.ns.Name
		if job.src.ns.Remote != nil && job.src.ns.Remote.Host != "" {
			name += " @ " + job.src.ns.Remote.Host
		}

		switch {
		case job.already:
			known++
		case job.err != nil:
			failed++

			cmds = append(cmds, m.printNotice(attach.NotPassedNotice(name, w.dest.label, job.err.Error())))
		default:
			passed++

			cmds = append(cmds, m.printNotice(attach.PassedNotice(name, w.dest.label)))
		}
	}

	m.status = passStatus(w.dest.label, passed, failed, known)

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

// viewProgress shows how far a /pass-namespaces is: with looking at what the
// machines in reach have connected, or with passing the namespaces selected.
func (m Model) viewProgress() string {
	w := m.pass
	if w == nil {
		return m.viewPick()
	}

	inner := m.width - boxChrome
	what, done, total := "Asking the machines in reach what they have connected", w.answered, w.asked
	footer := "a machine that is off is waited for; esc gives up"

	if w.jobs != nil {
		what, done, total = "Passing "+count(len(w.jobs), "namespace")+" to "+w.dest.label, 0, len(w.jobs)
		footer = "each is asked of its machine, and of the one it is passed to"

		for _, j := range w.jobs {
			if j.done {
				done++
			}
		}
	}

	bar := progressBar(done, total, max(1, min(barWidth, inner-2))) + " " +
		strconv.Itoa(done) + " of " + strconv.Itoa(total)

	lines := ansi.Wrap(what+ellipsis, inner, "") + "\n" + ansi.Wrap(bar, inner, "")

	return m.box("tm - pass namespaces", []string{lines}) + "\n" + m.footer(footer)
}
