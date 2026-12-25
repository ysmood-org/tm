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
const tickEvery = 400 * time.Millisecond

// dotFrames is what the dots of something waited for look like, one after the
// other: an ellipsis, which they stand still as, that scrolls out to the right
// and in again from the left. Each is as wide as the others, so what is around
// them stays where it is.
var dotFrames = [...]string{ellipsis, " ..", "  .", ".  ", ".. "}

// movingDots is the dots of what is waited for: the one of dotFrames they are
// at, and when they got there.
type movingDots struct {
	frame int
	moved time.Time
}

// tick moves the dots on at the time at. Several things may be waited for at
// once, each with ticks of its own: those that come in between are for nothing,
// so the dots move no faster.
func (d *movingDots) tick(at time.Time) {
	if at.Sub(d.moved) >= tickEvery {
		d.frame, d.moved = (d.frame+1)%len(dotFrames), at
	}
}

// rest puts the dots back where they stand still. When they moved last is kept:
// what is waited for next moves them no sooner after that than they move.
func (d *movingDots) rest() { d.frame = 0 }

func (d movingDots) String() string { return dotFrames[d.frame] }

// tickMsg says that something is still being waited for at the time at. rest
// goes on waiting for it.
type tickMsg struct {
	at   time.Time
	rest tea.Cmd
}

// patient is a command that runs run, which may take a while, with a tickMsg
// for every tickEvery that it does before the message it comes to.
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
		case at := <-tick.C:
			return tickMsg{at: at, rest: await(done, every)}
		}
	}
}

// dots is the dots of what is waited for, as they are now.
func (m Model) dots() string { return m.pick.dots.String() }

// moving is text with the ellipsis it ends with, which says that it is being
// waited for, moving.
func (m Model) moving(text string) string {
	if said, ok := strings.CutSuffix(text, ellipsis); ok {
		return said + m.dots()
	}

	return text
}

// still has the dots stand still once msg brought the last of what was waited
// for. While there is more of it they go on as they were: the answers of many
// machines, each of which draws the menu anew, come at any time between two moves,
// and must neither have the dots start over nor move them sooner. What the user
// does meanwhile, or another tm, leaves them where they are.
func (m *Model) still(msg tea.Msg) {
	switch msg.(type) {
	case tickMsg, tea.KeyPressMsg, tea.PasteMsg, tea.WindowSizeMsg, eventMsg:
	default:
		if !m.waiting() {
			m.pick.dots.rest()
		}
	}
}

// waiting reports whether something is being waited for in the background (see
// patient).
func (m *Model) waiting() bool {
	looking := m.pass != nil && m.mode == modeProgress

	return m.asked != nil || m.fleet != nil || looking || m.connecting || m.renaming || m.inspecting != "" ||
		m.serviceBusy || m.upgradeBusy || m.far.waiting()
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
// background then, the header saying what — "asking about web..." — and the menu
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
