package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/tm/pkg/forward"
	"github.com/ysmood/tm/pkg/proto"
)

// /forward-port forwards a port, TCP and UDP, between this machine and the
// machine of a connected namespace, set up a step at a time: which way and
// which machine, the port to listen on, where what reaches it goes, and what
// to call it. What forwards is a session of this machine listed in that
// namespace (see proto.Session.Forward), which the last step starts and
// attaches to: its screen says whether the port is listened on, and what it
// carries. Esc goes back a step.

// forwardPlan is the /forward-port being put together.
type forwardPlan struct {
	proto.Forward

	// ns is the connected namespace whose machine is the other end, and label
	// what that machine is called here (see Copy.Label).
	ns, label string
}

// forwardWay is the data attached to a row of /forward-port's first step: a
// machine, and which of the two listens.
type forwardWay struct {
	ns     string
	remote bool
}

// showForwardWays opens /forward-port's first step: from which machine's
// port to which machine.
func (m *Model) showForwardWays() {
	targets := m.copyTargets()
	items := make([]pickerItem, 0, 2*len(targets))

	for _, n := range targets {
		for _, remote := range []bool{false, true} {
			label := "from here to " + m.nsLabel(n.ID)
			if remote {
				label = "from " + m.nsLabel(n.ID) + " to here"
			}

			items = append(items, pickerItem{
				label: label, hint: nsHint(n), mark: markOf(n), markAt: -1,
				payload: forwardWay{ns: n.ID, remote: remote},
			})
		}
	}

	m.openPicker(pickForwardWay, "Forward a port:", items)
}

// selectForwardWay takes the way picked and asks for the port to listen on.
func (m *Model) selectForwardWay(w forwardWay) {
	m.fwd = forwardPlan{ns: w.ns, label: m.nsLabel(w.ns), Remote: w.remote}

	m.askForward(inputForwardListen)
}

// forwardEnds is where the port is listened on and where it goes to, as the
// prompts say it: this machine, or the other by its name.
func (m *Model) forwardEnds() (listens, reaches string) {
	if m.fwd.Remote {
		return "on " + m.fwd.label, here
	}

	return here, "on " + m.fwd.label
}

// askForward opens the prompt of one of /forward-port's steps, with what
// the step before made of it — or what was typed there before, on the way
// back — proposed and selected whole.
func (m *Model) askForward(step inputPurpose) {
	listens, reaches := m.forwardEnds()

	var prompt, value string

	switch step {
	case inputForwardListen:
		// "at", not "on": the sentence has one already.
		prompt, value = "Port to listen on "+strings.Replace(listens, "on ", "at ", 1)+":", m.fwd.Listen
	case inputForwardTarget:
		prompt, value = "Forward it to, "+reaches+":", m.fwd.Target
	case inputForwardName:
		prompt, value = "Name it:", m.forwardName()
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect:
		return
	}

	m.enterInput(step, prompt, value)
	m.nameSelected = value != ""
}

// forwardName is the name proposed for the session that forwards the port:
// the two ports, the other machine's led by its name.
func (m *Model) forwardName() string {
	from, to := forward.Port(m.fwd.Listen), forward.Port(m.fwd.Target)

	if m.fwd.Remote {
		return m.fwd.label + ":" + from + " -> " + to
	}

	return from + " -> " + m.fwd.label + ":" + to
}

// leaveForward backs out of one of /forward-port's prompts, to the step
// before it.
func (m *Model) leaveForward() {
	switch m.inputPurpose {
	case inputForwardName:
		m.askForward(inputForwardTarget)
	case inputForwardTarget:
		m.askForward(inputForwardListen)
	case inputForwardListen, inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect:
		m.showForwardWays()
	}
}

// submitForward takes what was typed in one of /forward-port's prompts and
// opens the next; the last starts the session and attaches to it. What can't
// be an address keeps the prompt open, with the reason in the header.
func (m Model) submitForward(val string) (tea.Model, tea.Cmd) {
	switch m.inputPurpose {
	case inputForwardListen:
		addr, err := forward.ListenAddr(val)
		if err != nil {
			m.status = err.Error()

			return m, nil
		}

		// The same port of the machine that reaches it, unless one was typed
		// already and this is the way back to it.
		if m.fwd.Target == "" || m.fwd.Target == "localhost:"+forward.Port(m.fwd.Listen) {
			m.fwd.Target = "localhost:" + forward.Port(addr)
		}

		m.fwd.Listen = addr
		m.status = ""
		m.askForward(inputForwardTarget)
	case inputForwardTarget:
		addr, err := forward.TargetAddr(val)
		if err != nil {
			m.status = err.Error()

			return m, nil
		}

		m.fwd.Target = addr
		m.status = ""
		m.askForward(inputForwardName)
	case inputForwardName:
		return m.startForward(val)
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect:
	}

	return m, nil
}

// startForward starts the session that forwards the port, named name, and
// attaches to it, as a new session is attached to: what its screen says first
// is whether the port could be listened on.
func (m Model) startForward(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		m.status = "name cannot be empty"

		return m, nil
	}

	f := m.fwd.Forward

	sess, err := m.api.CreateSession(proto.CreateSession{NS: m.fwd.ns, Name: name, Forward: &f})
	if err != nil {
		m.status = "failed to forward the port: " + err.Error()
		m.showMenu()

		return m, nil
	}

	return m.attach(sess.Namespace, sess.ID)
}

// viewForward is the prompt of one of /forward-port's steps, what it
// proposes drawn selected while it is, over a line that says what the step is
// about: what can be typed in the first, and what is forwarded so far after.
func (m Model) viewForward() string {
	th := styles()
	listens, _ := m.forwardEnds()

	var under string

	switch m.inputPurpose {
	case inputForwardListen:
		under = th.dim.Render("8080 for that machine alone, :8080 for every address it has; tcp and udp")
	case inputForwardTarget:
		under = th.dim.Render("from ") + th.desc.Render(m.fwd.Listen+" "+listens)
	case inputForwardName:
		under = th.dim.Render("forwards ") + th.desc.Render(forward.Describe(m.fwd.Forward, m.fwd.label))
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect:
	}

	return m.headerBox([]string{m.selectableInput() + "\n" + under})
}
