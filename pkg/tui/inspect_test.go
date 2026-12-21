package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
)

// inspect opens /inspect-namespace and picks the namespace called name, and
// returns the menu waiting for the answer and what brings it.
func inspect(g got.G, m Model, name string) (Model, tea.Cmd) {
	g.Helper()

	m = send(typeStr(m, "/inspect"), keyEnterMsg)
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
	g.Has(rowOf(g, v, "  connection"), "relayed via tok")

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
		Peers: []proto.Link{
			{Path: pathDirect, Via: farAddr, Since: now.Add(-time.Hour), Sent: 7 << 20, Received: 1 << 10},
			{Path: pathRelayed, Via: regionTok, Since: now},
		},
	}, now))
	g.Has(rowOf(g, v, "  relay "), "Tokyo (tok)")
	g.Has(rowOf(g, v, "  let in"), "3 machines, 2 connected")
	g.Has(v, "Connected machines")
	g.Eq(strings.Fields(rowOf(g, v, farAddr)), []string{"direct", "via", farAddr, "1h", "0m", "7.0", "MiB", "1.0", "KiB"})
	g.Has(rowOf(g, v, "relayed via tok"), "0s")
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
	m = send(typeStr(m, "/inspect"), keyEnterMsg)
	g.Eq(send(m, cmd()).Result().Action, ActionNone)

	api := newAPI(statusStore(g, t))
	api.status = func(string) (proto.Status, error) { return proto.Status{}, errors.New("no answer") }

	m, cmd = inspect(g, New(api), nsWork)
	m = send(m, cmd())
	g.Eq(m.pickFor, pickInspectNamespace)
	g.Eq(m.status, "no answer")
}
