package tui

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// sessFar is a session of another machine.
const sessFar = "remote"

// farSession is a menu in the namespace of another machine, which has the
// session "remote", with one of this machine beside it.
func farSession(g got.G, t *testing.T, change func(*fakeAPI)) Model {
	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{ID: "r", Name: sessFar, Namespace: nsFar, Cwd: farSite}))

	api := newAPI(st)
	api.far = devboxDirs()

	if change != nil {
		change(&api)
	}

	return send(New(api).WithNamespace(nsFar), wide)
}

// header is what the menu's top rule says.
func header(m Model) string {
	head, _, _ := strings.Cut(ansi.Strip(m.View().Content), "\n")

	return strings.Trim(head, ruleGlyph)
}

// What takes long ticks until it is there, with a frame of the dots each time;
// what doesn't is there at once.
func TestPatient(t *testing.T) {
	g := got.T(t)

	g.Eq(patient(func() tea.Msg { return "done" })(), "done")

	done := make(chan tea.Msg)
	wait := await(done, time.Millisecond)

	for range 5 {
		tick, ok := wait().(tickMsg)
		g.True(ok)

		wait = tick.rest
	}

	go func() { done <- "done" }()

	for {
		msg := wait()

		tick, ok := msg.(tickMsg)
		if !ok {
			g.Eq(msg, "done")

			return
		}

		wait = tick.rest
	}
}

// ticks is n ticks, a move of the dots apart.
func ticks(n int) []tea.Msg {
	out := make([]tea.Msg, n)
	at := time.Now()

	for i := range out {
		out[i] = tickMsg{at: at.Add(time.Duration(i) * tickEvery)}
	}

	return out
}

// The dots scroll: they go out to the right and come in from the left, one frame
// after the other, no faster for more than one thing being waited for.
func TestMovingDots(t *testing.T) {
	g := got.T(t)

	var d movingDots

	g.Eq(d.String(), ellipsis)

	at := time.Now()

	for _, want := range []string{" ..", "  .", ".  ", ".. ", ellipsis, " .."} {
		d.tick(at)
		g.Eq(d.String(), want)
		d.tick(at.Add(tickEvery / 2)) // another's
		g.Eq(d.String(), want)

		at = at.Add(tickEvery)
	}
}

// While the machines of a fleet answer, each in its own time and with ticks of its
// own, the dots move once in tickEvery and no sooner: an answer, which moves the
// bar beside them, neither starts them over nor has the next tick move them. Once
// all have answered they stand still.
func TestDotsKeepTheirPace(t *testing.T) {
	g := got.T(t)

	m, cmd := step(typeStr(upgradeMenu(g, t, yards()), "/remote-upgrade"), keyEnterMsg)
	asks, ok := cmd().(tea.BatchMsg)
	g.True(ok)

	said := func(dots string, answered int) {
		g.Helper()
		g.Has(ansi.Strip(m.View().Content), "which machines they are on"+dots)
		g.Has(ansi.Strip(m.View().Content), strconv.Itoa(answered)+" of 4")
	}
	at := time.Now()
	tick := func(after time.Duration) { m = send(m, tickMsg{at: at.Add(after)}) }

	said(ellipsis, 0)
	tick(0)
	said(" ..", 0)

	for i, ask := range asks[:3] {
		m = send(m, ask())

		said(" ..", i+1)
		tick(time.Duration(i+1) * tickEvery / 5) // of another that is waited for
		said(" ..", i+1)
	}

	tick(tickEvery)
	said("  .", 3)
	tick(tickEvery + tickEvery/2)
	said("  .", 3)

	// The machines are asked to upgrade next: the dots go on.
	m, cmd = step(m, asks[3]())
	g.Has(ansi.Strip(m.View().Content), "Upgrading tm on 2 machines  .")

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.dots(), ellipsis)

	// What is waited for next moves them no sooner than they would have.
	tick(tickEvery + tickEvery*3/4)
	g.Eq(m.dots(), ellipsis)
}

// The dots take the same room whichever frame they are at, and none is blank.
func TestDotFramesAreAsWide(t *testing.T) {
	g := got.T(t)

	for _, f := range dotFrames {
		g.Len(f, len(ellipsis))
		g.Eq(strings.Trim(f, " ."), "")
		g.Neq(strings.TrimSpace(f), "")
	}
}

// Asking how a session of another machine is doing leaves the menu as it is,
// saying so with moving dots, until the answer is there; the dots stand still
// again after.
func TestInspectFarSessionWaits(t *testing.T) {
	g := got.T(t)

	m, cmd := step(farSession(g, t, nil), ctrlKey('i'))
	g.False(m.quit)
	g.Eq(cursorRow(m), sessFar)
	g.Has(header(m), "| asking about remote... ")

	rest := func() tea.Msg { return "the rest" }

	for i, tick := range ticks(3) {
		tick := tick.(tickMsg)
		tick.rest = rest

		var cmd tea.Cmd

		m, cmd = step(m, tick)
		g.Has(header(m), "asking about remote"+dotFrames[i+1]+" ")
		g.Eq(cmd(), "the rest") // it goes on waiting
	}

	m = send(m, cmd())
	g.Eq(m.Result().Action, ActionPage)
	g.Has(ansi.Strip(m.Result().Page), "Session remote")
}

// Esc, or Ctrl-D, gives up what is asked: the menu is where it was, and the
// answer, once it comes, is dropped. It can be asked again.
func TestGiveUpAsking(t *testing.T) {
	g := got.T(t)

	for _, key := range []tea.KeyPressMsg{keyEscMsg, ctrlKey('d')} {
		m, cmd := step(farSession(g, t, nil), ctrlKey('i'))
		m = send(m, key)
		g.False(m.quit)
		g.Eq(m.pickFor, pickMenu)
		g.Eq(m.status, "")

		g.False(send(m, cmd()).quit)

		again, cmd := step(m, ctrlKey('i'))
		g.Eq(send(again, cmd()).Result().Action, ActionPage)
	}

	// Ctrl-C leaves, as anywhere.
	m, _ := step(farSession(g, t, nil), ctrlKey('i'))
	g.True(send(m, ctrlKey('c')).quit)
}

// One that can't be asked leaves the menu as it is, and says why.
func TestInspectFarSessionFails(t *testing.T) {
	g := got.T(t)

	m := farSession(g, t, func(api *fakeAPI) {
		api.status = func(string) (proto.Status, error) { return proto.Status{}, errors.New("no answer") }
	})
	m = sendFar(m, ctrlKey('i'))
	g.False(m.quit)
	g.Eq(m.status, "no answer")
	g.Eq(cursorRow(m), sessFar)

	m = sendFar(typeStr(m, "/status"), keyEnterMsg)
	g.False(m.quit)
	g.Eq(m.status, "no answer")
}

// What is typed while a name for a new session is asked of another machine is
// typed into the prompt it opens: Enter pressed twice takes the name proposed.
func TestTypeWhileAsked(t *testing.T) {
	g := got.T(t)

	var created []proto.CreateSession

	open := func() (Model, tea.Cmd) {
		created = nil
		m := farSession(g, t, func(api *fakeAPI) {
			api.created = func(req proto.CreateSession) { created = append(created, req) }
		})

		return step(sendFar(m, ctrlKey('t')), keyEnterMsg)
	}

	m, cmd := open()
	g.Eq(m.status, "asking "+nsFar+"...")
	g.Eq(m.mode, modePick)

	m, cmd = step(send(m, keyEnterMsg), cmd())
	g.Eq(m.status, "starting default-name...")
	g.Eq(send(m, cmd()).Result(), Result{Action: ActionAttach, NS: nsFar, ID: "id"})
	g.Len(created, 1)

	m, cmd = open()
	m = send(typeStr(m, "we"), tea.PasteMsg{Content: "b"})
	m = send(m, cmd())
	g.Eq(m.mode, modeInput)
	g.Eq(m.input.Value(), "web")
	g.Len(created, 0)
}

// What changes something on another machine is waited out: no key, esc among
// them, does anything until it is done, nor is one kept for the main menu,
// which comes next.
func TestChangeIsWaitedOut(t *testing.T) {
	g := got.T(t)

	var killed, cleared []string

	for command, c := range map[string]struct {
		says, notice string
		asked        *[]string
	}{
		"/kill-session":  {"killing remote...", "killed session", &killed},
		"/clear-history": {"clearing the history of remote...", "cleared", &cleared},
	} {
		m := farSession(g, t, func(api *fakeAPI) { api.kill, api.clear = record(&killed), record(&cleared) })

		waiting, cmd := step(send(typeStr(m, command), keyEnterMsg), keyEnterMsg)
		g.Eq(waiting.status, c.says)
		g.Len(*c.asked, 0)

		for _, key := range []tea.Msg{keyEscMsg, keyEnterMsg, ctrlKey('d'), tea.PasteMsg{Content: "x"}} {
			next, more := step(waiting, key)
			g.Nil(more)
			g.Eq(next.status, c.says)

			waiting = next
		}

		done, notice := step(waiting, cmd())

		g.Eq(*c.asked, []string{"r"})
		g.False(done.quit)
		g.Eq(done.pickFor, pickMenu)
		g.Eq(done.status, "")
		g.Eq(done.pick.input.Value(), "")
		g.Has(printedLine(notice), c.notice)
	}

	failing := farSession(g, t, func(api *fakeAPI) { api.kill = boom })
	failing = sendFar(send(typeStr(failing, "/kill-session"), keyEnterMsg), keyEnterMsg)
	g.Eq(failing.status, "failed to kill session: boom")
	g.Eq(failing.pickFor, pickMenu)
}

// A session of another machine is renamed with the prompt open, which stays
// open when the name is refused.
func TestRenameFarSessionWaits(t *testing.T) {
	g := got.T(t)

	waiting, cmd := step(typeStr(send(farSession(g, t, nil), ctrlKey('r')), "-2"), keyEnterMsg)
	g.Eq(waiting.mode, modeInput)
	g.Eq(waiting.status, "renaming remote...")

	done, notice := step(waiting, cmd())
	g.Eq(done.pickFor, pickMenu)
	g.Eq(rows(done)[0], "remote-2")
	g.Has(printedLine(notice), "renamed session")

	refused := sendFar(erase(send(farSession(g, t, nil), ctrlKey('r')), len(sessFar)), keyEnterMsg)
	g.Eq(refused.mode, modeInput)
	g.Neq(refused.status, "")
	g.False(strings.HasSuffix(refused.status, ellipsis))
}

// A row that stands for those another machine is asked for moves its dots, in
// the room it has.
func TestAskingRowMoves(t *testing.T) {
	g := got.T(t)

	m, _ := step(farSession(g, t, nil), ctrlKey('t'))
	g.Eq(rows(m), []string{farSite, ellipsis})

	still := ansi.Strip(m.View().Content)
	g.Has(still, "\n  ...        asking "+nsFar)

	m = send(m, ticks(1)[0])
	g.Eq(ansi.Strip(m.View().Content), strings.Replace(still, "\n  ... ", "\n   .. ", 1))

	// A key pressed leaves them as they are.
	m = send(m, keyDownMsg)
	g.Has(ansi.Strip(m.View().Content), "\n>  ..        asking "+nsFar)
}

// What another machine said while Tab had filled a directory in is listed with
// the next query, in place of the row that said it was asked.
func TestAskedWhileTabbing(t *testing.T) {
	g := got.T(t)

	m, asking := step(farSession(g, t, nil), ctrlKey('t'))
	m = send(m, keyTabMsg)
	g.True(m.tabbing)

	m = deliver(m, asking)
	g.Eq(rows(m), []string{farSite, ellipsis})

	m = send(m, ctrlKey('z'))
	g.Eq(m.pick.input.Value(), "")
	g.Eq(rows(m), []string{farSite, "~", farData, farTools})
}

// The screens that wait for other machines move their dots too.
func TestProgressMoves(t *testing.T) {
	g := got.T(t)

	m, _ := step(typeStr(passMenu(g, t, fleet()), "/pass"), keyEnterMsg)
	g.Has(ansi.Strip(m.View().Content), "what they have connected...")
	g.Has(ansi.Strip(send(m, ticks(1)[0]).View().Content), "what they have connected ..")
}

// A pager whose texts another machine is asked for leaves the terminal as it is
// for a moment, then says that they are loading, and shows them once they are
// there. It can be left meanwhile.
func TestPagerLoads(t *testing.T) {
	open := func(load func() ([]PageText, error)) (*testPager, tea.Cmd) {
		p := newPager()
		p.load, p.texts = load, []*pagerText{{done: true}}

		tp := &testPager{G: got.T(t), p: p}
		tp.Cleanup(p.close)

		cmd := p.Init()

		tp.update(tea.WindowSizeMsg{Width: 60, Height: 5})

		return tp, cmd
	}

	tp, cmd := open(func() ([]PageText, error) {
		return []PageText{{Label: "recent", Open: textOf("line 1\nline 2\n")}, {Label: "all", Open: textOf("zero\n")}}, nil
	})
	tp.Eq(tp.p.View(), tea.View{})

	tp.update(ticks(1)[0])
	tp.True(tp.p.View().AltScreen)

	_, foot := tp.rows()
	tp.Eq(foot, ": loading .. | q: go back")

	tp.press('j', 'G', '\t') // nothing to move in yet
	tp.run(cmd)

	text, _ := tp.rows()
	tp.Eq(text[:2], strings.Split(strings.TrimSpace(numbered(2)), "\n"))
	tp.Has(ansi.Strip(tp.p.View().Content), "tab: all")

	tp, _ = open(func() ([]PageText, error) { return nil, io.EOF })
	tp.press('q')
	tp.True(tp.left)
	tp.Nil(tp.p.failed)

	tp, cmd = open(func() ([]PageText, error) { return nil, errors.New("offline") })
	tp.run(cmd)
	tp.True(tp.left)
	tp.Eq(tp.p.failed.Error(), "offline")
}

// A text that is slow to come says that it is loading, until some of it is
// there.
func TestPagerSlowText(t *testing.T) {
	r, w := io.Pipe()
	tp := &testPager{G: got.T(t), p: newPager(PageText{Open: func() (io.ReadCloser, error) { return r, nil }})}
	tp.Cleanup(tp.p.close)

	read := tp.p.Init()
	tp.update(tea.WindowSizeMsg{Width: 100, Height: 4})

	_, foot := tp.rows()
	tp.True(strings.HasPrefix(foot, ": more"))

	tp.update(ticks(1)[0])

	_, foot = tp.rows()
	tp.Eq(foot, ": loading .. | q: go back")

	go func() {
		_, _ = io.WriteString(w, numbered(1))
		_ = w.Close()
	}()

	tp.run(read)

	text, _ := tp.rows()
	tp.Eq(text[0], "line 1")
	tp.False(strings.Contains(ansi.Strip(tp.p.View().Content), "loading"))
}

// askedAPI notes the requests that may be another machine's to answer made
// while handling is set.
type askedAPI struct {
	fakeAPI

	handling *bool
	stuck    *[]string
}

func (a askedAPI) note(op, ns string) {
	if *a.handling && ns != nsDefault {
		*a.stuck = append(*a.stuck, op)
	}
}

func (a askedAPI) Session(ns, id string) (proto.Session, error) {
	a.note("Session", ns)

	return a.fakeAPI.Session(ns, id)
}

func (a askedAPI) Status(ns string, links proto.Links) (proto.Status, error) {
	switch {
	case links == proto.LinksOwn:
		a.note("Status", "") // it measures the one asked about
	case ns != proto.AllNamespaces:
		a.note("Status", ns)
	}

	return a.fakeAPI.Status(ns, links)
}

func (a askedAPI) ProposeName(ns, dir string) (string, error) {
	a.note("ProposeName", ns)

	return a.fakeAPI.ProposeName(ns, dir)
}

func (a askedAPI) CreateSession(req proto.CreateSession) (proto.Session, error) {
	if req.Forward == nil { // a session that forwards a port runs on this machine
		a.note("CreateSession", req.NS)
	}

	return a.fakeAPI.CreateSession(req)
}

func (a askedAPI) RenameSession(ns, id, name string) error {
	a.note("RenameSession", ns)

	return a.fakeAPI.RenameSession(ns, id, name)
}

func (a askedAPI) KillSession(ns, id string) error {
	a.note("KillSession", ns)

	return a.fakeAPI.KillSession(ns, id)
}

func (a askedAPI) ClearHistory(ns, id string) error {
	a.note("ClearHistory", ns)

	return a.fakeAPI.ClearHistory(ns, id)
}

func (a askedAPI) RenameNamespace(id, name string) error {
	a.note("RenameNamespace", id)

	return a.fakeAPI.RenameNamespace(id, name)
}

func (a askedAPI) KnownDirs(ns string) (proto.Dirs, error) {
	a.note("KnownDirs", ns)

	return a.fakeAPI.KnownDirs(ns)
}

func (a askedAPI) ListDir(ns, dir string) (proto.DirList, error) {
	a.note("ListDir", ns)

	return a.fakeAPI.ListDir(ns, dir)
}

func (a askedAPI) Ports(ns string) ([]proto.Port, error) {
	a.note("Ports", ns)

	return a.fakeAPI.Ports(ns)
}

func (a askedAPI) Machine(via []string) (proto.Machine, error) {
	a.note("Machine", "")

	return a.fakeAPI.Machine(via)
}

func (a askedAPI) UpgradeMachine(via []string) (proto.Upgraded, error) {
	a.note("UpgradeMachine", "")

	return a.fakeAPI.UpgradeMachine(via)
}

func (a askedAPI) Config(via []string) ([]proto.Setting, error) {
	if len(via) > 0 {
		a.note("Config", "")
	}

	return a.fakeAPI.Config(via)
}

func (a askedAPI) Configure(via []string, name, value string) (proto.Configured, error) {
	a.note("Configure", "") // it may fetch what the value names

	return a.fakeAPI.Configure(via, name, value)
}

func (a askedAPI) ServiceState(via []string) (proto.ServiceState, error) {
	a.note("ServiceState", "")

	return a.fakeAPI.ServiceState(via)
}

func (a askedAPI) InstallService(via []string, password string) (proto.ServiceInstalled, error) {
	a.note("InstallService", "")

	return a.fakeAPI.InstallService(via, password)
}

func (a askedAPI) Ping(id string) (proto.Link, error) {
	a.note("Ping", "")

	return a.fakeAPI.Ping(id)
}

func (a askedAPI) PassNamespace(p proto.Pass) (bool, error) {
	a.note("PassNamespace", "")

	return a.fakeAPI.PassNamespace(p)
}

func (a askedAPI) Connect(addr string) (proto.Namespace, error) {
	a.note("Connect", "")

	return a.fakeAPI.Connect(addr)
}

func (a askedAPI) ShareNamespace(id string) (string, error) {
	a.note("ShareNamespace", "")

	return a.fakeAPI.ShareNamespace(id)
}

// No command has the menu wait for another machine while it handles a key,
// which would leave it stuck, in any of its steps: not in a namespace of
// another machine, nor over a session there.
func TestMenuNeverStuck(t *testing.T) {
	t.Parallel()

	for _, ns := range []string{nsFar, nsDefault, proto.AllNamespaces} {
		for _, over := range []string{"", "r1"} {
			t.Run(ns+" over "+over, func(t *testing.T) {
				t.Parallel()
				neverStuck(t, ns, over)
			})
		}
	}
}

// neverStuck is TestMenuNeverStuck for the menu in namespace ns, over session
// over of the other machine, or over none for "".
func neverStuck(t *testing.T, ns, over string) {
	g := got.T(t)

	var (
		handling bool
		stuck    []string
	)

	newMenu := func() Model {
		st := newStore(g, t)
		g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))

		for _, id := range []string{"r1", "r2"} {
			g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsFar, Cwd: farSite}))
		}

		api := askedAPI{fakeAPI: newAPI(st), handling: &handling, stuck: &stuck}
		api.far = devboxPorts()
		api.rename = func(string, string) error { return nil }

		m := New(api).WithOrigin(Origin{Cwd: dirTree(t)}).WithDirHistory(nil).WithNamespace(ns)
		if over != "" {
			m = m.WithCurrentSession(nsFar, over, over)
		}

		return m
	}

	press := func(m Model, msg tea.Msg) Model {
		for msgs := []tea.Msg{msg}; len(msgs) > 0; msgs = msgs[1:] {
			handling = true
			next, cmd := m.Update(msgs[0])
			handling = false
			m = next.(Model)

			for cmds := []tea.Cmd{cmd}; len(cmds) > 0; cmds = cmds[1:] {
				if cmds[0] == nil {
					continue
				}

				switch msg := cmds[0]().(type) {
				case tea.BatchMsg:
					cmds = append(cmds, msg...)
				default:
					msgs = append(msgs, msg)
				}
			}
		}

		return m
	}

	keys := map[string]tea.Msg{"ctrl+i": ctrlKey('i'), "ctrl+r": ctrlKey('r')}
	for _, command := range Commands() {
		keys[command] = keyEnterMsg
	}

	for command, key := range keys {
		stuck = nil
		handling = true
		m := newMenu()
		handling = false

		m = press(m, wide)
		if key == keyEnterMsg {
			m = press(m, tea.PasteMsg{Content: command})
		}

		m = press(m, key)

		// Through its steps, by what each proposes, and by something typed.
		for range 6 {
			if !m.quit {
				m = press(press(m, tea.PasteMsg{Content: "2"}), keyEnterMsg)
			}

			if !m.quit {
				m = press(press(m, ctrlKey('z')), keyEnterMsg)
			}
		}

		g.Desc("%s", command).Eq(stuck, []string(nil))
	}
}
