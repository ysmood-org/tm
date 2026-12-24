package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// What is asked of another machine takes a round trip at least — through a
// relay, a long one — and seconds when its connection has to come up first. The
// menu doesn't wait for it while it handles a key, which would freeze it: it
// asks in the background (see look and change), and until the answer is there
// says what it waits for, with the dots after that moving (see dots). What is
// asked of this machine alone is there at once, and is waited for as it is.

// tickEvery is how long something is waited for before the dots that say so
// move, and then before they move again.
const tickEvery = 250 * time.Millisecond

// dotFrames is what the dots of something waited for look like in turn, each as
// wide as the others, so what is around them stays where it is. They stand
// still as an ellipsis.
var dotFrames = [...]string{ellipsis, ".  ", ".. "}

// tickMsg moves the dots of what is waited for to a frame of dotFrames. rest
// goes on waiting for it.
type tickMsg struct {
	frame int
	rest  tea.Cmd
}

// patient is a command that runs run, which may take a while, with a tickMsg
// for every tickEvery that it does before the message it comes to. Several may
// run at once: the clock says which frame it is, whichever of them ticks.
func patient(run func() tea.Msg) tea.Cmd {
	return func() tea.Msg {
		done := make(chan tea.Msg, 1)

		go func() { done <- run() }()

		return await(done, tickEvery)()
	}
}

// await is the command that waits for the message done brings, for every at
// most before it ticks.
func await(done <-chan tea.Msg, every time.Duration) tea.Cmd {
	return func() tea.Msg {
		tick := time.NewTimer(every)
		defer tick.Stop()

		select {
		case msg := <-done:
			return msg
		case now := <-tick.C:
			frame := int(now.UnixMilli()/tickEvery.Milliseconds()) % len(dotFrames)

			return tickMsg{frame: frame, rest: await(done, every)}
		}
	}
}

// dots is the dots of what is waited for, as they are now.
func (m Model) dots() string { return dotFrames[m.pick.frame] }

// moving is text with the ellipsis it ends with, which says that it is being
// waited for, moving.
func (m Model) moving(text string) string {
	if said, ok := strings.CutSuffix(text, ellipsis); ok {
		return said + m.dots()
	}

	return text
}

// askingRow stands in a list for the rows another machine is asked for, desc
// saying so. It is no row to pick: what it stands for is known in a moment.
func askingRow(desc string) pickerItem {
	return pickerItem{label: ellipsis, desc: desc, brief: true, asking: true}
}

// request is something another machine was asked, which the menu waits for
// before it goes on. change says it changes something there.
type request struct{ change bool }

// answer goes on with what a request came to, from the menu as it is by then.
type answer func(m Model) (tea.Model, tea.Cmd)

// answered brings what req came to back from the background.
type answered struct {
	req  *request
	then answer
}

// look asks something, which run does, and goes on as the answer it returns
// says. far says that another machine is asked, or may be: it is asked in the
// background then, the header saying what — "asking about web" — and the menu
// stays as it is meanwhile. Esc gives it up. The other keys wait for the
// answer, and are typed into what it opens: Enter pressed twice still takes
// what is proposed there. run is called off to the side, so it uses nothing of
// the Model.
func (m Model) look(far bool, what string, run func() answer) (tea.Model, tea.Cmd) {
	return m.request(&request{}, far, what, run)
}

// change is look for what changes something. It can't be taken back once it is
// asked, so it is waited out; and it ends on another screen, the main menu
// mostly, where a key pressed for the one shown now would do something else, so
// no key is kept.
func (m Model) change(far bool, what string, run func() answer) (tea.Model, tea.Cmd) {
	return m.request(&request{change: true}, far, what, run)
}

func (m Model) request(req *request, far bool, what string, run func() answer) (tea.Model, tea.Cmd) {
	if !far {
		return run()(m)
	}

	m.asked, m.held = req, nil
	m.status = what + ellipsis

	return m, patient(func() tea.Msg { return answered{req: req, then: run()} })
}

// whileAsked takes a key press or a paste while the menu waits for what it
// asked (see look and change).
func (m Model) whileAsked(msg tea.Msg) Model {
	key := ""
	if k, ok := msg.(tea.KeyPressMsg); ok {
		key = k.String()
	}

	switch {
	case m.asked.change:
	case key == keyEsc || key == keyCtrlD:
		m.asked, m.held = nil, nil
		m.status = ""
	default:
		m.held = append(slices.Clip(m.held), msg)
	}

	return m
}

// onAnswered goes on with what was asked, unless it was given up, and then
// with the keys pressed meanwhile.
func (m Model) onAnswered(msg answered) (tea.Model, tea.Cmd) {
	if m.asked != msg.req {
		return m, nil
	}

	held := m.held
	m.asked, m.held = nil, nil
	m.status = ""

	next, cmd := msg.then(m)
	cmds := []tea.Cmd{cmd}

	for _, key := range held {
		after, ok := next.(Model)
		if !ok || after.quit {
			break
		}

		next, cmd = after.update(key)
		cmds = append(cmds, cmd)
	}

	return next, tea.Batch(cmds...)
}
