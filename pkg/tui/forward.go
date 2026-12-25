package tui

import (
	"cmp"
	"net"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /forward-port forwards a port, TCP and UDP, between this machine and the
// machine of a connected namespace, set up a step at a time: which way and
// which machine, where the port goes — picked from what listens on the
// machine that reaches it, each port with the command line of its process, or
// typed —, the port to listen on, and what to call it. What forwards is a
// session of this machine listed in that namespace (see proto.Session.Forward),
// which the last step starts and attaches to: its screen says whether the port
// is listened on, and what it carries. Esc goes back a step (see back).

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

// forwardTarget is the data attached to a row of /forward-port's second
// step: the address the port goes to.
type forwardTarget struct {
	addr string
}

// showForwardWays opens /forward-port's first step: from which machine's
// port to which machine. A row has the two machines, each by its name, around
// an arrow that points from the one that listens — "laptop -> devbox",
// "devbox -> laptop" — as what a session forwards is written (see
// forward.Describe). Which machine listens is what the row says after, then,
// in a column of its own, what every list says of the other machine's
// namespace (see nsDesc). Its arrow and its "listens" are drawn as in what a
// session forwards (see forwardSpans).
func (m *Model) showForwardWays() {
	targets := m.copyTargets()
	items := make([]pickerItem, 0, 2*len(targets))

	// The widest name of a machine that can listen, which each is padded to.
	names := lipgloss.Width(m.thisMachine())
	for _, n := range targets {
		names = max(names, lipgloss.Width(m.nsLabel(n.ID)))
	}

	for _, n := range targets {
		for _, remote := range []bool{false, true} {
			listens, reaches := m.thisMachine(), m.nsLabel(n.ID)
			if remote {
				listens, reaches = reaches, listens
			}

			label := listens + " -> " + reaches
			desc := "listens on " + listens + strings.Repeat(" ", names-lipgloss.Width(listens)) + descGap

			items = append(items, pickerItem{
				label: label, also: hostOf(n), labelForward: true, descForward: true, brief: true,
				desc: desc + m.nsDesc(n), mark: markOf(n), markAt: -len(desc) - 1,
				payload: forwardWay{ns: n.ID, remote: remote},
			})
		}
	}

	alignDescs(items)
	m.openPicker(pickForwardWay, "Forward a port:", items)
}

// forwardSpans is text in style, with what tells a forwarded port's rows
// apart drawn its own way, on the row the cursor is on too: the arrow between
// its two ends in a color of its own, and underlined the word that says what
// it is — the "proxy" a session that forwards a port is, which tells it from
// one that runs a shell, and the "listens" of /forward-port's first step.
func forwardSpans(text string, style lipgloss.Style) []span {
	th := styles()

	var spans []span

	for text != "" {
		at, word, wordStyle := len(text), "", style

		for _, w := range []struct {
			text  string
			style lipgloss.Style
		}{
			{"->", th.arrow}, {"proxy", th.listen}, {"listens", th.listen},
		} {
			if i := strings.Index(text, w.text); i >= 0 && i < at {
				at, word, wordStyle = i, w.text, w.style
			}
		}

		if at > 0 {
			spans = append(spans, span{text: text[:at], style: style})
		}

		if word == "" {
			break
		}

		spans = append(spans, span{text: word, style: wordStyle.Inherit(style)})
		text = text[at+len(word):]
	}

	return spans
}

// selectForward takes the row picked in one of /forward-port's lists and
// opens the next step: the way, then where the port goes.
func (m *Model) selectForward(payload any) {
	switch p := payload.(type) {
	case forwardWay:
		m.fwd = forwardPlan{ns: p.ns, label: m.nsLabel(p.ns), Remote: p.remote}

		m.showForwardTargets()
	case forwardTarget:
		// The same port of the machine that listens, for that machine alone,
		// unless another was typed already and this is the way back to it.
		if was, _ := forward.ListenAddr(forward.Port(m.fwd.Target)); m.fwd.Listen == "" || m.fwd.Listen == was {
			m.fwd.Listen, _ = forward.ListenAddr(forward.Port(p.addr))
		}

		m.fwd.Target = p.addr
		// What the header said was about the list: that it couldn't be had,
		// or that what was typed is no address.
		m.status = ""

		m.askForward(inputForwardListen)
	}
}

// thisMachine is what this machine is called beside another: what its default
// namespace is, which is named after it.
func (m *Model) thisMachine() string { return m.nsLabel(m.defaultNamespace()) }

// forwardOf says what session s forwards (see forward.Describe), between this
// machine and the other: that of its namespace, or, for one another machine
// said it forwards through this one, that machine.
func (m *Model) forwardOf(s proto.Session) string {
	return forward.Describe(*s.Forward, m.thisMachine(), m.forwardPeer(s))
}

// forwardPeer is what the other machine of forwardOf is called.
func (m *Model) forwardPeer(s proto.Session) string { return cmp.Or(s.Peer, m.nsLabel(s.Namespace)) }

// forwardEnds is where the port is listened on and where it goes to, as the
// prompts say it: each machine by its name.
func (m *Model) forwardEnds() (listens, reaches string) {
	self := "on " + m.thisMachine()
	if m.fwd.Remote {
		return "on " + m.fwd.label, self
	}

	return self, "on " + m.fwd.label
}

// portsAsk is the question of what listens on the machine the port goes to:
// the other machine, or this one for a port listened on there.
func (m *Model) portsAsk() farAsk {
	if m.fwd.Remote {
		return farAsk{ports: true}
	}

	return farAsk{ns: m.fwd.ns, ports: true}
}

// showForwardTargets opens /forward-port's second step: where the port goes,
// picked from the ports something listens on at the machine that reaches it
// (see portItems), which is asked each time the step opens — what listens
// there changes, and the server meant to be forwarded to may have been started
// since. An address typed is taken as it is: the list has only what that
// machine's tm may see, and nothing of the other hosts it reaches.
func (m *Model) showForwardTargets() {
	_, reaches := m.forwardEnds()

	m.far.forget(m.portsAsk())
	m.openPicker(pickForwardTarget, "Port to forward to, "+reaches+":", m.portItems())
	m.pick.setSource(namedTarget)
	m.pick.setExtra(typedTarget)
}

// portItems is the rows of /forward-port's second step: a port a row, with
// the command line of the process that listens on it and what it takes, tcp
// or udp. Until the machine has said them, one row says it is asked.
func (m *Model) portItems() []pickerItem {
	_, reaches := m.forwardEnds()

	a := m.far.get(m.portsAsk())
	if !a.done {
		// Not a row to pick: what listens is known in a moment.
		return []pickerItem{askingRow("looking at what listens " + reaches)}
	}

	items := make([]pickerItem, 0, len(a.ports))

	for _, p := range a.ports {
		port := strconv.Itoa(p.Port)
		addr := net.JoinHostPort(p.Host, port)

		// The port alone says a port of that machine itself, as it does typed.
		label := addr
		if own, _ := forward.TargetAddr(port); own == addr {
			label = port
		}

		var takes []string
		if p.TCP {
			takes = append(takes, "tcp")
		}

		if p.UDP {
			takes = append(takes, "udp")
		}

		items = append(items, pickerItem{
			label: label, text: label + " " + p.Args, desc: p.Args, hint: strings.Join(takes, " "),
			payload: forwardTarget{addr: addr},
		})
	}

	alignDescs(items)

	return items
}

// onPorts lists what a machine said listens on it, when the step that asked
// is still the one open, and says so when it couldn't say: an address can be
// typed all the same.
func (m *Model) onPorts(msg farMsg) {
	if m.mode != modePick || m.pickFor != pickForwardTarget || msg.ask != m.portsAsk() {
		return
	}

	if msg.err != nil {
		_, reaches := m.forwardEnds()
		m.status = "can't list what listens " + reaches + ": " + msg.err.Error()
	}

	m.pick.refresh(m.portItems())
}

// namedTarget leads the rows of /forward-port's second step with the
// address the query names: the port listed for it — "80" is that port, ahead
// of the 8080 it matches as well — or, for a host and a port typed in full,
// which are no letters to match rows with, that address as typed. A port
// alone that is not listed is left to the picker, and comes after what its
// digits match (see typedTarget).
func namedTarget(q string, all []pickerItem) ([]pickerItem, bool) {
	addr, err := forward.TargetAddr(q)
	if err != nil {
		return nil, false
	}

	named := slices.IndexFunc(all, func(it pickerItem) bool { return it.payload == forwardTarget{addr: addr} })

	var rows []pickerItem

	switch {
	case named >= 0:
		rows = []pickerItem{all[named]}
	case strings.Contains(q, ":"):
		rows = typedTarget(q)
	default:
		return nil, false
	}

	for _, i := range rankItems(all, q) {
		if i != named {
			rows = append(rows, all[i])
		}
	}

	return rows, true
}

// typedTarget is the row for an address typed that is not listed: a port of
// the machine that reaches it, or a host:port it can connect to.
func typedTarget(q string) []pickerItem {
	addr, err := forward.TargetAddr(q)
	if err != nil {
		return nil
	}

	return []pickerItem{{label: addr, desc: "as typed", brief: true, payload: forwardTarget{addr: addr}}}
}

// noRow is Enter in a list with no row to take: in /forward-port's second
// step, where what is typed may be an address, it says why this is none.
func (m *Model) noRow() {
	if q := m.pick.input.Value(); m.pickFor == pickForwardTarget && strings.TrimSpace(q) != "" {
		if _, err := forward.TargetAddr(q); err != nil {
			m.status = err.Error()
		}
	}
}

// askForward opens the prompt of one of /forward-port's steps, with what
// the step before made of it — or what was typed there before, on the way
// back — proposed and selected whole.
func (m *Model) askForward(step inputPurpose) {
	listens, _ := m.forwardEnds()

	var prompt, value string

	switch step {
	case inputForwardListen:
		// "at", not "on": the sentence has one already.
		prompt, value = "Port to listen on "+strings.Replace(listens, "on ", "at ", 1)+":", m.fwd.Listen
	case inputForwardName:
		prompt, value = "Name it:", m.forwardName()
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect, inputNameConnected,
		inputExportName, inputSetting, inputSudo:
		return
	}

	m.enterInput(step, prompt, value)
	m.input.selected = value != ""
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

		m.fwd.Listen = addr
		m.status = ""
		m.askForward(inputForwardName)
	case inputForwardName:
		return m.startForward(val)
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect, inputNameConnected,
		inputExportName, inputSetting, inputSudo:
	}

	return m, nil
}

// startForward starts the session that forwards the port, named name, and
// attaches to it, as a new session is attached to: what its screen says first
// is whether the port could be listened on.
func (m Model) startForward(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		m.status = emptyName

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
// proposes drawn selected while it is, over what the step is about: where the
// port goes and what can be typed, while it asks where to listen, and what is
// forwarded after.
func (m Model) viewForward() string {
	th := styles()
	_, reaches := m.forwardEnds()

	var under string

	switch m.inputPurpose {
	case inputForwardListen:
		under = th.dim.Render("to ") + th.desc.Render(m.fwd.Target+" "+reaches) + "\n" +
			th.dim.Render("8080 for that machine alone, :8080 for every address it has; tcp and udp")
	case inputForwardName:
		under = renderSpans(forwardSpans(forward.Describe(m.fwd.Forward, m.thisMachine(), m.fwd.label), th.desc))
	case inputNewSession, inputRenameSession, inputRenameNamespace, inputConnect, inputNameConnected,
		inputExportName, inputSetting, inputSudo:
	}

	return m.headerBox([]string{m.selectableInput() + "\n" + under})
}
