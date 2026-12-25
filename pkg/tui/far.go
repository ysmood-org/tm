package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// The directory picker reads this machine's directories itself, as it is
// typed in. Those of a namespace on another machine it has to ask that machine
// for, which takes a round trip — through a relay, a long one — so it asks in
// the background and lists what it has heard: each answer is kept for as long
// as the menu is open, and a directory asked about once is browsed and
// filtered from there, with no wait for a key.
//
// /forward-port asks the same way what listens on a machine, this one too:
// finding out takes a moment anywhere (see showForwardTargets).

// farAsk is one question to another machine: what the directory dir of
// namespace ns's machine holds, or — known — which directories its user goes
// to often, or — ports — what listens there, which is asked of this machine
// too, with no namespace.
type farAsk struct {
	ns    string
	dir   string
	known bool
	ports bool
}

// farAnswer is what is known of a farAsk: nothing until it is done, then what
// came back or why nothing did.
type farAnswer struct {
	done  bool
	err   error
	dirs  proto.Dirs
	list  proto.DirList
	ports []proto.Port
	asked bool
}

// farDirs is what the menu has heard of other machines' directories, and the
// questions it has yet to send. Every copy of the Model shares one: a picker's
// row source is bound to the Model that opened it, and an answer arrives at a
// later one.
type farDirs struct {
	answers map[farAsk]*farAnswer
	asks    []farAsk
	// homes is the home directories the sessions of a namespace said they are
	// in (see learnHomes).
	homes map[string][]string
}

func newFarDirs() *farDirs {
	return &farDirs{answers: map[farAsk]*farAnswer{}, homes: map[string][]string{}}
}

// learnHomes keeps which home directory the sessions of ns are in: it is known
// at once, where the machine is yet to be asked for its own, and in the form
// their directories have it (see proto.Session.Home).
func (f *farDirs) learnHomes(ns string, sessions []proto.Session) {
	for _, s := range sessions {
		// One that forwards a port runs on this machine.
		if s.Forward == nil && s.Home != "" && !slices.Contains(f.homes[ns], s.Home) {
			f.homes[ns] = append(f.homes[ns], s.Home)
		}
	}
}

// homesOf is what is known of the home directory on ns's machine, in each form
// it has.
func (f *farDirs) homesOf(ns string) []string {
	return append(slices.Clone(f.homes[ns]), f.peek(farAsk{ns: ns, known: true}).dirs.Home)
}

// get is what is known of ask, which is asked — once — when nothing is.
func (f *farDirs) get(ask farAsk) farAnswer {
	a := f.answers[ask]
	if a == nil {
		a = &farAnswer{}
		f.answers[ask] = a
	}

	if !a.done && !a.asked {
		a.asked = true

		f.asks = append(f.asks, ask)
	}

	return *a
}

// waiting reports whether an answer is yet to come.
func (f *farDirs) waiting() bool {
	for _, a := range f.answers {
		if a.asked && !a.done {
			return true
		}
	}

	return false
}

// peek is get without asking.
func (f *farDirs) peek(ask farAsk) farAnswer {
	if a := f.answers[ask]; a != nil {
		return *a
	}

	return farAnswer{}
}

// forget drops what is known of ask, so it is asked again: what listens on a
// machine changes.
func (f *farDirs) forget(ask farAsk) { delete(f.answers, ask) }

// retry forgets the questions that failed, so the picker opening now asks
// them again: the other machine may be back.
func (f *farDirs) retry() {
	for ask, a := range f.answers {
		if a.done && a.err != nil {
			delete(f.answers, ask)
		}
	}
}

// farMsg carries the answer to a farAsk back into the menu.
type farMsg struct {
	ask   farAsk
	dirs  proto.Dirs
	list  proto.DirList
	ports []proto.Port
	err   error
}

// send is the command that asks what has yet to be asked, or nil.
func (f *farDirs) send(api client.API) tea.Cmd {
	if len(f.asks) == 0 {
		return nil
	}

	cmds := make([]tea.Cmd, 0, len(f.asks))

	for _, ask := range f.asks {
		cmds = append(cmds, patient(func() tea.Msg {
			msg := farMsg{ask: ask}

			switch {
			case ask.ports:
				msg.ports, msg.err = api.Ports(ask.ns)
			case ask.known:
				msg.dirs, msg.err = api.KnownDirs(ask.ns)
			default:
				msg.list, msg.err = api.ListDir(ask.ns, ask.dir)
			}

			return msg
		}))
	}

	f.asks = nil

	return tea.Batch(cmds...)
}

// onFar takes the answer to a question a picker asked, and lists it when
// that picker is still the one open. While Tab steps through the directory
// picker's rows they stay as they are; what was learned is there for the next
// query.
func (m Model) onFar(msg farMsg) (tea.Model, tea.Cmd) {
	a := m.far.answers[msg.ask]
	if a == nil {
		return m, nil
	}

	a.done, a.err, a.dirs, a.list, a.ports = true, msg.err, msg.dirs, msg.list, msg.ports

	if msg.ask.ports {
		m.onPorts(msg)

		return m, nil
	}

	if m.mode != modePick || !m.dirPicking() || m.dirNS != msg.ask.ns {
		return m, nil
	}

	all := m.pick.all
	if msg.ask.known {
		all = m.dirItems()
	}

	if m.tabbing {
		m.pick.all = m.pick.withRecency(all)
	} else {
		m.pick.refresh(all)
	}

	return m, nil
}
