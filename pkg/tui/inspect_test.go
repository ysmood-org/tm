package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// inspect opens /inspect-namespace and picks the namespace called name, and
// returns the menu waiting for the answer and what brings it.
func inspect(g got.G, m Model, name string) (Model, tea.Cmd) {
	g.Helper()

	m = send(typeStr(m, "/inspect-namespace"), keyEnterMsg)
	g.Eq(m.pickFor, pickInspectNamespace)
	g.Eq(m.pick.input.Prompt, "Inspect namespace: ")

	return step(typeStr(m, name), keyEnterMsg)
}

// /inspect-namespace pages one namespace, whichever the menu is in: what it
// is, whether it is shared, and its own sessions with what they hold on disk.
func TestInspectNamespace(t *testing.T) {
	g := got.T(t)

	m := send(New(newAPI(statusStore(g, t))).WithCurrentSession("", curID, curName), wide)

	m, cmd := inspect(g, m, nsWork)
	g.Eq(m.mode, modePick) // the list stays while the server is asked
	g.Eq(m.status, "asking about "+nsWork+"...")

	m = send(m, cmd())
	g.Eq(m.Result().Action, ActionPage)

	v := ansi.Strip(m.Result().Page)
	g.Has(v, "tm - namespace")
	g.Has(v, "Namespace "+nsWork)
	g.Has(rowOf(g, v, "  machine"), "this one")
	g.Has(rowOf(g, v, "  shared"), "no")
	g.Has(rowOf(g, v, "  sessions"), "1 running")
	g.Has(rowOf(g, v, sessAPI), "333")
	g.False(strings.Contains(v, sessWeb)) // another namespace's
	g.False(strings.Contains(v, "default"))

	m, cmd = inspect(g, send(New(newAPI(statusStore(g, t))), wide), nsDefault)
	v = ansi.Strip(send(m, cmd()).Result().Page)
	g.Has(v, "yes, it can't be dropped")
	g.Has(rowOf(g, v, "  sessions"), "2 running")
	g.Has(rowOf(g, v, "  disk usage"), "3.0 MiB")
}

// What there is to say of a namespace of another machine is the machine, how
// it is reached, or why it isn't — when what runs there isn't known.
func TestInspectFarNamespace(t *testing.T) {
	g := got.T(t)
	now := time.Now()

	m := send(New(farAPI(g, t)), wide)
	n := client.Inspection{
		ID: nsFar, Name: nsFar, Host: devbox, Path: pathDirect, Via: farAddr,
		RTT: 8 * time.Millisecond, Relay: "Tokyo (tok)",
		Since: now.Add(-4 * time.Minute), Sent: 3 << 10, Received: 5 << 20,
		CreatedAt: now.Add(-3 * time.Hour), Disk: 2 << 20,
		Sessions: []proto.StatusRow{
			{ID: "r1", Name: "distant", Namespace: nsFar, PID: 7, CreatedAt: now},
			{ID: "r2", Name: "broken", Namespace: nsFar, Stopped: "why"},
		},
	}

	v := ansi.Strip(m.viewInspection(n, now))
	g.Has(rowOf(g, v, "  machine"), devbox)
	g.Has(rowOf(g, v, "  connection"), "connected 4m ago, direct via "+farAddr)
	g.Has(rowOf(g, v, "  round trip"), "8ms")
	g.Has(rowOf(g, v, "  relay "), "Tokyo (tok)")
	g.Has(rowOf(g, v, "  traffic"), "3.0 KiB sent, 5.0 MiB received")
	g.Has(rowOf(g, v, "  added"), "3h 0m ago")
	g.Has(rowOf(g, v, "  sessions"), "1 running, 1 stopped")
	g.Has(rowOf(g, v, "  disk usage"), "2.0 MiB")
	g.False(strings.Contains(v, "  shared"))

	n.Path, n.Via = pathRelayed, regionTok
	v = ansi.Strip(m.viewInspection(n, now))
	g.Has(rowOf(g, v, "  connection"), "relayed via "+regionTok)

	// What couldn't be measured is left out.
	v = ansi.Strip(m.viewInspection(client.Inspection{ID: nsFar, Host: devbox}, now))
	g.True(strings.HasSuffix(rowOf(g, v, "  connection"), " connected"))
	g.False(strings.Contains(v, "round trip"))
	g.False(strings.Contains(v, "traffic"))

	off := client.Inspection{ID: nsFar, Name: nsFar, Host: devbox, State: "offline: unshared"}
	v = ansi.Strip(m.viewInspection(off, now))
	g.Has(rowOf(g, v, "  connection"), "offline: unshared")
	g.Has(rowOf(g, v, "  sessions"), "not known")
	g.Has(rowOf(g, v, "  added"), "-")
}

// A namespace shared from here says how that is doing, how many machines it
// let in, and how each of those connected is reached.
func TestInspectSharedNamespace(t *testing.T) {
	g := got.T(t)
	now := time.Now()

	m := send(New(farAPI(g, t)), wide)

	v := ansi.Strip(m.viewInspection(client.Inspection{ID: nsDefault, Shared: true}, now))
	g.Eq(strings.Fields(rowOf(g, v, "  shared")), []string{"shared", "yes"})

	v = ansi.Strip(m.viewInspection(client.Inspection{ID: nsDefault, Shared: true, State: proto.StateLettingIn}, now))
	g.Has(rowOf(g, v, "  shared"), "yes, "+proto.StateLettingIn)
	g.Has(rowOf(g, v, "  let in"), "0 machines, 0 connected")
	g.False(strings.Contains(v, "Connected machines"))

	v = ansi.Strip(m.viewInspection(client.Inspection{
		ID: nsDefault, Shared: true, Relay: "Tokyo (tok)", LetIn: 3,
		Peers: []proto.Peer{
			{ID: "aaaa1", Name: laptop,
				Path: pathDirect, Via: farAddr, Since: now.Add(-time.Hour), Sent: 7 << 20, Received: 1 << 10},
			{ID: "bbbb2", Path: pathRelayed, Via: regionTok, Since: now},
		},
	}, now))
	g.Has(rowOf(g, v, "  relay "), "Tokyo (tok)")
	g.Has(rowOf(g, v, "  let in"), "3 machines, 2 connected")
	g.Has(v, "Connected machines")
	g.Eq(strings.Fields(rowOf(g, v, farAddr)), []string{
		laptop, "direct", "via", farAddr, "1h", "0m", "7.0", "MiB", "1.0", "KiB",
	})
	g.Has(rowOf(g, v, "relayed via "+regionTok), "0s")
	g.Has(rowOf(g, v, "relayed via "+regionTok), "unnamed (bbbb)") // it hasn't said
}

// Leaving the list, or picking another namespace in it, drops the answer
// about the one before; a server that can't say leaves the list open.
func TestInspectLeft(t *testing.T) {
	g := got.T(t)

	m, cmd := inspect(g, New(newAPI(statusStore(g, t))), nsWork)

	next, again := m.Update(keyEnterMsg)
	g.Nil(again) // asked already

	m = send(next.(Model), keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "")
	g.Eq(send(m, cmd()).Result().Action, ActionNone)

	// The list opened anew waits for what is picked in it.
	m = send(typeStr(m, "/inspect-namespace"), keyEnterMsg)
	g.Eq(send(m, cmd()).Result().Action, ActionNone)

	api := newAPI(statusStore(g, t))
	api.status = func(string) (proto.Status, error) { return proto.Status{}, errors.New("no answer") }

	m, cmd = inspect(g, New(api), nsWork)
	m = send(m, cmd())
	g.Eq(m.pickFor, pickInspectNamespace)
	g.Eq(m.status, "no answer")
}

// Ctrl-I in /use-namespace's list, or Tab, which most terminals send for it,
// pages how the namespace the cursor is on is doing, without switching to it,
// and has the menu reopen in that list, with the cursor on that namespace. Esc
// goes on to the main menu.
func TestInspectHighlightedNamespace(t *testing.T) {
	g := got.T(t)

	for _, key := range []tea.KeyPressMsg{ctrlKey('i'), keyTabMsg} {
		api := newAPI(statusStore(g, t))

		m, cmd := step(typeStr(send(send(New(api), wide), ctrlKey('g')), nsWork), key)
		g.Eq(m.pickFor, pickUseNamespace) // the list stays while the server is asked
		g.Eq(m.status, "asking about "+nsWork+"...")

		m = send(m, cmd())
		g.Eq(m.Result().Action, ActionPage)
		g.Eq(m.Namespace(), nsDefault)
		g.Has(ansi.Strip(m.Result().Page), "Namespace "+nsWork)

		m = New(api).WithList(m.Result().Back)
		g.Eq(m.pickFor, pickUseNamespace)
		g.Eq(cursorRow(m), nsWork)

		// Ctrl-G opened the list, so the cursor goes back to what it was on.
		m = send(m, keyEscMsg)
		g.Eq(m.pickFor, pickMenu)
		g.Eq(cursorRow(m), rows(m)[0])
	}
}

// cursorRow is the label of the row the cursor is on.
func cursorRow(m Model) string {
	it, _ := m.pick.selected()

	return it.label
}

// Leaving a page goes back to the list it was opened from, with the cursor on
// the row it is about: a command's own list, from which esc goes on to the
// command, or the main menu, for Ctrl-I there and for the pages that are about
// no row, which go back to their command.
func TestPageGoesBackToItsList(t *testing.T) {
	g := got.T(t)
	api := newAPI(statusStore(g, t))

	open := func() Model { return send(New(api), wide) }
	reopened := func(m Model) Model { return New(api).WithList(m.Result().Back) }

	for command, list := range map[string]pickPurpose{
		"/inspect-session": pickInspectSession, "/history": pickHistory,
	} {
		m := send(typeStr(send(typeStr(open(), command), keyEnterMsg), sessWeb), keyEnterMsg)
		g.True(m.quit)

		m = reopened(m)
		g.Desc("%s", command).Eq(m.pickFor, list)
		g.Eq(cursorRow(m), sessWeb)
		g.Eq(m.pick.input.Prompt, chooserPrompts[list]+" ")

		m = send(m, keyEscMsg)
		g.Eq(m.pickFor, pickMenu)
		g.Eq(cursorRow(m), command)
	}

	m, cmd := inspect(g, open(), nsWork)
	m = reopened(send(m, cmd()))
	g.Eq(m.pickFor, pickInspectNamespace)
	g.Eq(cursorRow(m), nsWork)

	m = reopened(send(typeStr(open(), sessWeb), ctrlKey('i')))
	g.Eq(m.pickFor, pickMenu)
	g.Eq(cursorRow(m), sessWeb)

	for _, command := range []string{cmdHelpLabel, cmdStatusLabel} {
		m = send(typeStr(open(), command), keyEnterMsg)
		g.Eq(m.Result().Action, ActionPage)

		m = reopened(m)
		g.Eq(m.pickFor, pickMenu)
		g.Eq(cursorRow(m), command)
	}

	// The sessions may all have ended while the page was up.
	m = New(newAPI(newStore(g, t))).WithList(List{
		pick: pickInspectSession, cursors: map[pickPurpose]string{
			pickInspectSession: sessionKey("web"), pickMenu: "command:/inspect-session",
		},
	})
	g.Eq(m.pickFor, pickMenu)
	g.Eq(cursorRow(m), "/inspect-session")
}

// Ctrl-I in /use-namespace's list does nothing on a row that is no namespace,
// or with no row at all, and what it asked is dropped once the list is left.
func TestInspectHighlightedNamespaceNone(t *testing.T) {
	g := got.T(t)

	open := func() Model { return send(send(New(newAPI(statusStore(g, t))), wide), ctrlKey('g')) }

	for _, query := range []string{"*", "elsewhere"} { // every session, and the row that creates one
		m, cmd := step(typeStr(open(), query), ctrlKey('i'))
		g.Nil(cmd)
		g.Eq(m.pickFor, pickUseNamespace)
		g.Eq(m.status, "")
		g.Eq(m.pick.input.Value(), query)
	}

	m, cmd := step(typeStr(open(), nsWork), ctrlKey('i'))
	m = send(m, keyEscMsg)
	g.Eq(send(m, cmd()).Result().Action, ActionNone)
	g.Eq(send(send(m, ctrlKey('g')), cmd()).Result().Action, ActionNone) // the list opened anew
}

// /inspect-session pages one session of the namespace the menu is in: whether
// it runs, where, its processes, and what it holds on disk.
func TestInspectSession(t *testing.T) {
	g := got.T(t)

	m := send(New(newAPI(statusStore(g, t))).WithCurrentSession("", curID, curName), wide)

	m = send(typeStr(m, "/inspect-session"), keyEnterMsg)
	g.Eq(m.pickFor, pickInspectSession)
	g.Eq(m.pick.input.Prompt, "Inspect session: ")

	m = send(typeStr(m, sessWeb), keyEnterMsg)
	g.Eq(m.Result().Action, ActionPage)

	v := ansi.Strip(m.Result().Page)
	g.Has(v, "tm - session")
	g.Has(v, "Session "+sessWeb)
	g.Has(rowOf(g, v, "  id"), "web")
	g.Has(rowOf(g, v, "  state"), "running")
	g.Has(rowOf(g, v, "  namespace"), nsDefault)
	g.Has(rowOf(g, v, "  machine"), "this one")
	g.Has(rowOf(g, v, "  processes"), "worker pid 222")
	g.Has(rowOf(g, v, "  started"), "ago")
	g.Has(rowOf(g, v, "  disk usage"), "3.0 MiB")
	g.False(strings.Contains(v, "restarted"))

	m = send(typeStr(send(New(newAPI(statusStore(g, t))).WithCurrentSession("", curID, curName), wide),
		"/inspect-session"), keyEnterMsg)
	m = send(typeStr(m, curName), keyEnterMsg)
	g.Has(rowOf(g, ansi.Strip(m.Result().Page), "  state"), "running, the current one")
}

// What there is to say of a session that is not simply running a shell here:
// one stopped, restarted, on another machine, or forwarding a port.
func TestInspectSessionStates(t *testing.T) {
	g := got.T(t)
	now := time.Now()

	m := send(New(farAPI(g, t)), wide)

	v := ansi.Strip(m.viewSessionInspection(client.SessionInspection{
		ID: "r2", Name: "broken", Namespace: nsFar, Stopped: "its worker died",
		CreatedAt: now.Add(-time.Hour), RestartedAt: now.Add(-time.Minute),
		Label: "halted", Host: devbox,
	}, now))
	g.Has(rowOf(g, v, "  state"), "stopped: its worker died")
	g.Has(rowOf(g, v, "  machine"), devbox)
	g.Has(rowOf(g, v, "  restarted"), "1m ago")
	g.False(strings.Contains(v, "processes"))

	v = ansi.Strip(m.viewSessionInspection(client.SessionInspection{
		ID: "f1", Name: "db", Namespace: nsFar, PID: 9, ShellPID: 10,
		Forward: &proto.Forward{Listen: loopback8080, Target: "10.0.0.5:80"},
		Traffic: &proto.Traffic{Sent: 3 << 10, Received: 5 << 20},
		Label:   "db",
	}, now))
	g.Has(rowOf(g, v, "  forwards"), "proxy "+nsDefault+" "+loopback8080+" -> "+nsFar+" 10.0.0.5:80")
	g.Has(rowOf(g, v, "  traffic"), "3.0 KiB sent, 5.0 MiB received")
	g.Has(rowOf(g, v, "  machine"), "this one")
	g.Has(rowOf(g, v, "  processes"), "worker pid 9, proxy pid 10")
	g.False(strings.Contains(v, "  shell "))
}

// A session that forwards a port runs on this machine, though it is in the
// namespace of another: Ctrl-I on its row says so.
func TestInspectForwardSession(t *testing.T) {
	g := got.T(t)

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{
		ID: "f", Name: "tunnel", Namespace: nsFar, PID: 5, ShellPID: 6,
		Forward: &proto.Forward{Listen: "127.0.0.1:9000", Target: itself3000},
	}))

	m := send(New(newAPI(st)).WithNamespace(nsFar), wide)
	m = sendFar(m, tea.KeyPressMsg{Code: 'i', Mod: tea.ModCtrl})
	g.Eq(m.Result().Action, ActionPage)

	v := ansi.Strip(m.Result().Page)
	g.Has(rowOf(g, v, "  forwards"), "proxy "+nsDefault+" 127.0.0.1:9000 -> "+nsFar+" "+itself3000)
	g.False(strings.Contains(v, "traffic")) // its proxy doesn't count it
	g.Has(rowOf(g, v, "  namespace"), nsFar)
	g.Has(rowOf(g, v, "  machine"), "this one")
	g.Has(rowOf(g, v, "  processes"), "worker pid 5, proxy pid 6")
}

// peerForward is a port another machine said it forwards through the default
// namespace, as the server lists it.
func peerForward() proto.Session {
	return proto.Session{
		ID: "pf", Name: "tunnel", Namespace: nsDefault, PID: 7, ShellPID: 8, Peer: "notebook",
		Forward: &proto.Forward{Remote: true, Listen: "127.0.0.1:9000", Target: "localhost:3000"},
	}
}

// A port another machine said it forwards through a namespace of this one is
// listed there as this machine sees it, the other machine named: Enter can't
// attach to it, and Ctrl-I says where it runs.
func TestPeerForwardRow(t *testing.T) {
	g := got.T(t)

	api := newAPI(newStore(g, t))
	api.extra = []proto.Session{peerForward()}

	m := send(New(api), wide)
	g.Has(ansi.Strip(m.View().Content), "tunnel  proxy notebook 9000 -> "+nsDefault+" 3000")

	m = send(m, keyEnterMsg)
	g.Eq(m.Result().Action, ActionNone)
	g.Eq(m.status, "tunnel runs on notebook: it can only be looked at here (Ctrl-I)")

	m = send(m, tea.KeyPressMsg{Code: 'i', Mod: tea.ModCtrl})
	g.Eq(m.Result().Action, ActionPage)

	v := ansi.Strip(m.Result().Page)
	g.Has(rowOf(g, v, "  machine"), "notebook")
	g.Has(rowOf(g, v, "  forwards"), "proxy notebook 127.0.0.1:9000 -> "+nsDefault+" localhost:3000")
	g.False(strings.Contains(v, "disk usage"))

	// Its row isn't the first one, however recently it was looked at: the menu
	// reopens with the cursor on it all the same.
	api.extra = append(api.extra, proto.Session{ID: "h1", Name: sessWeb, Namespace: nsDefault})
	back := New(api).WithRecent(m.pick.recent, nil).WithList(m.Result().Back)
	g.Eq(rows(back)[:2], []string{sessWeb, peerForward().Name})
	g.Eq(cursorRow(back), peerForward().Name)
}
