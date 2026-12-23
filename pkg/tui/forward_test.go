package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// forwardRows is the rows of /forward-port's first step, with one namespace
// of another machine connected.
var forwardRows = []string{nsDefault + " -> " + nsFar, nsFar + " -> " + nsDefault}

// What a port listened on for the machine itself is reached at, and the one
// these tests forward to.
const (
	itself     = "localhost"
	itself3000 = itself + ":3000"
	// loopback8080 is where a port typed alone, 8080, is listened on.
	loopback8080 = "127.0.0.1:8080"
)

// devboxPorts is the other machine of these tests with what listens on it,
// and on this one.
func devboxPorts() *farMachine {
	far := devboxDirs()
	far.ports = map[string][]proto.Port{
		nsFar: {
			{Host: itself, Port: 80, TCP: true},
			{Host: itself, Port: 3000, TCP: true, PID: 7, Args: "node server.js"},
			{Host: itself, Port: 8080, TCP: true, UDP: true, PID: 9, Args: "caddy run"},
			{Host: "10.0.0.5", Port: 53, UDP: true, PID: 11, Args: "dnsmasq"},
		},
		"": {{Host: itself, Port: 5432, TCP: true, PID: 3, Args: "postgres -D data"}},
	}

	return far
}

// farPorts is the rows of /forward-port's second step, for devboxPorts's
// other machine.
var farPorts = []string{"80", "3000", "8080", "10.0.0.5:53"}

// erase presses Backspace n times.
func erase(m Model, n int) Model {
	for range n {
		m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}

	return m
}

// The arrow between a forwarded port's two ends has a color of its own, and
// the word that says where it listens is underlined, whether the cursor is on
// its row or not: in what a session that forwards a port says of itself, in
// the rows of /forward-port's first step, and where what it forwards is said
// before it starts. A session's name is drawn as any other's.
func TestForwardListenStyle(t *testing.T) {
	g := got.T(t)
	th := styles()

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{
		ID: "f", Name: "a -> b", Namespace: nsFar,
		Forward: &proto.Forward{Listen: loopback8080, Target: itself3000},
	}))

	api := newAPI(st)
	api.far = devboxPorts()

	m := send(New(api).WithNamespace(nsFar), tea.WindowSizeMsg{Width: 200, Height: 40})
	v := m.View().Content
	bold := th.desc.Bold(true) // the cursor is on it
	g.Has(v, th.listen.Inherit(bold).Render("proxy")+bold.Render(" "+nsDefault+" 8080 ")+
		th.arrow.Inherit(bold).Render("->")+bold.Render(" "+nsFar+" 3000"))
	g.Has(v, th.sel.Render("> a -> b"))

	m = enterFar(m, "/forward-port")
	v = m.View().Content
	g.Has(v, th.sel.Render("> "+nsDefault+" ")+th.arrow.Inherit(th.sel).Render("->")+th.sel.Render(" "+nsFar))
	g.Has(v, th.item.Render(nsFar+" ")+th.arrow.Inherit(th.item).Render("->")+th.item.Render(" "+nsDefault))
	g.Has(v, th.listen.Inherit(bold).Render("listens")+bold.Render(" on "+nsDefault+"  "))
	g.Has(v, th.listen.Inherit(th.dim).Render("listens")+th.dim.Render(" on "+nsFar+"      "))
	g.Has(v, th.online.Render("@")+th.dim.Render(" "+devbox+", ")+
		th.dim.Underline(true).Render(currentHint)) // the row the cursor isn't on

	m = send(enterFar(enterFar(m, ""), ""), keyEnterMsg)
	g.Eq(m.inputPurpose, inputForwardName)
	g.Has(m.View().Content, th.listen.Inherit(th.desc).Render("proxy")+th.desc.Render(" "+nsDefault+" 80 ")+
		th.arrow.Inherit(th.desc).Render("->")+th.desc.Render(" "+nsFar+" 80"))
}

// /forward-port is between this machine and another: it is listed once a
// namespace of another machine is connected.
func TestForwardNeedsAnotherMachine(t *testing.T) {
	g := got.T(t)

	alone := New(newAPI(newStore(g, t)))
	g.False(slices.Contains(rows(alone), "/forward-port"))

	m, _ := farMenu(g, t, dirTree(t), devboxDirs())
	g.True(slices.Contains(rows(m), "/forward-port"))
}

// /forward-port asks, a step at a time, which machine listens, where the
// port goes — picked from what listens on the machine that reaches it, each
// port with its process's command line —, on what port to listen and what to
// call it, proposing each answer from the one before, and starts a session of
// the other machine's namespace that forwards it. Esc goes back a step, with
// what was answered there.
func TestForwardPortSteps(t *testing.T) {
	g := got.T(t)
	far := devboxPorts()
	m, created := farMenu(g, t, dirTree(t), far)

	m = enterFar(m, "/forward-port")
	g.Eq(rows(m), forwardRows)
	g.Eq(m.pick.input.Prompt, "Forward a port: ")
	g.Has(ansi.Strip(m.View().Content), nsFar+" -> "+nsDefault+"  listens on "+nsFar)
	g.Has(ansi.Strip(m.View().Content), "@ "+devbox)

	// Until the other machine has said what listens on it, a row says it is
	// asked, which is none to pick.
	m, asked := step(m, keyEnterMsg)
	g.Eq(m.pick.input.Prompt, "Port to forward to, on "+nsFar+": ")
	g.Eq(rows(m), []string{ellipsis})
	g.Has(ansi.Strip(m.View().Content), "looking at what listens on "+nsFar)
	g.Eq(send(m, keyEnterMsg).pickFor, pickForwardTarget)

	m = deliver(m, asked)
	g.Eq(rows(m), farPorts)

	view := ansi.Strip(m.View().Content)
	g.Has(view, "3000         node server.js")
	g.Has(view, "8080         caddy run")
	g.Has(view, "10.0.0.5:53  dnsmasq")
	g.Has(view, "tcp udp")

	// The process's command line finds its port, and so does the port.
	m = typeStr(m, "caddy")
	g.Eq(rows(m), []string{"8080"})

	m = send(m, keyEnterMsg)
	g.Eq(m.input.Prompt, "Port to listen on at "+nsDefault+": ")

	// The same port here is proposed, selected whole: typing replaces it.
	g.Eq(m.input.Value(), "127.0.0.1:8080")
	g.True(m.input.selected)
	g.Has(ansi.Strip(m.View().Content), "to localhost:8080 on "+nsFar)

	// What can't be a port keeps the prompt open, and says why.
	m = send(typeStr(m, "web"), keyEnterMsg)
	g.Eq(m.inputPurpose, inputForwardListen)
	g.Has(m.status, "not a port: web")

	m = send(typeStr(erase(m, 3), ":9090"), keyEnterMsg)
	g.Eq(m.status, "")
	g.Eq(m.input.Prompt, "Name it: ")
	g.Eq(m.input.Value(), "9090 -> "+nsFar+":8080")
	g.Has(ansi.Strip(m.View().Content), "proxy "+nsDefault+" *:9090 -> "+nsFar+" 8080")

	// Back a step, and another: what was answered is there to change, and what
	// listens is asked again, as it may have changed.
	m = send(m, keyEscMsg)
	g.Eq(m.input.Value(), ":9090")

	m = sendFar(m, keyEscMsg)
	g.Eq(rows(m), farPorts)
	g.Eq(far.portsAsked, 2)

	// A port typed to listen on is kept when where it goes changes.
	m = send(typeStr(m, "3000"), keyEnterMsg)
	g.Eq(m.input.Value(), ":9090")

	m = send(send(m, keyEnterMsg), keyEnterMsg)

	g.Eq(*created, []proto.CreateSession{{
		NS: nsFar, Name: "9090 -> " + nsFar + ":3000",
		Forward: &proto.Forward{Listen: ":9090", Target: itself3000},
	}})
	g.Eq(m.Result(), Result{Action: ActionAttach, NS: nsFar, ID: "id"})
}

// Where the port goes can be typed too: a port of the machine that reaches
// it, or an address it reaches. A port that is listed is that row, whatever
// else the digits match; one that isn't comes after the rows they match.
func TestForwardPortTyped(t *testing.T) {
	g := got.T(t)
	m, _ := farMenu(g, t, dirTree(t), devboxPorts())

	m = enterFar(enterFar(m, "/forward-port"), "")

	m = typeStr(m, "80")
	g.Eq(rows(m), []string{"80", "8080"})

	m = typeStr(m, "8")
	g.Eq(rows(m), []string{"8080", "localhost:808"})
	g.Has(ansi.Strip(m.View().Content), "localhost:808  as typed")

	// A host and a port typed in full lead whatever their letters match.
	m = typeStr(erase(m, 3), "0:53")
	g.Eq(rows(m), []string{"0:53", "10.0.0.5:53"})

	m = typeStr(erase(m, 4), "db.internal:5432")
	g.Eq(rows(m), []string{"db.internal:5432"})

	// A port listed at one address alone goes to that address, and the port
	// proposed to listen on follows the one picked until another is typed.
	m = send(typeStr(erase(m, 16), "dns"), keyEnterMsg)
	g.Eq(m.fwd.Target, "10.0.0.5:53")
	g.Eq(m.input.Value(), "127.0.0.1:53")

	m = send(typeStr(sendFar(m, keyEscMsg), "10.0.0.2:5353"), keyEnterMsg)
	g.Eq(m.fwd.Target, "10.0.0.2:5353")
	g.Eq(m.input.Value(), "127.0.0.1:5353")

	// What is neither listed nor an address is not taken, and Enter says why.
	m = send(typeStr(sendFar(m, keyEscMsg), "99999"), keyEnterMsg)
	g.Eq(m.pickFor, pickForwardTarget)
	g.Eq(m.mode, modePick)
	g.Has(m.status, "not a port: 99999")
}

// A machine that can't say what listens on it — it runs an older tm — is
// said to, and an address is typed.
func TestForwardPortUnlisted(t *testing.T) {
	g := got.T(t)
	far := devboxPorts()
	far.portsErr = errors.New("unknown request")

	m, created := farMenu(g, t, dirTree(t), far)

	m = enterFar(enterFar(m, "/forward-port"), "")
	g.Eq(rows(m), []string{})
	g.Eq(m.status, "can't list what listens on "+nsFar+": unknown request")

	m = send(typeStr(m, "3000"), keyEnterMsg)
	g.Eq(m.status, "")
	g.Eq(m.input.Value(), "127.0.0.1:3000")

	send(send(m, keyEnterMsg), keyEnterMsg)
	g.Eq((*created)[0].Forward, &proto.Forward{Listen: "127.0.0.1:3000", Target: itself3000})
}

// The other way around, the other machine listens, and what reaches the port
// there goes to this one: what listens here is listed.
func TestForwardPortFromThere(t *testing.T) {
	g := got.T(t)
	m, created := farMenu(g, t, dirTree(t), devboxPorts())

	m = enterFar(m, "/forward-port")
	m = sendFar(send(m, keyDownMsg), keyEnterMsg)
	g.Eq(m.pick.input.Prompt, "Port to forward to, on "+nsDefault+": ")
	g.Eq(rows(m), []string{"5432"})
	g.Has(ansi.Strip(m.View().Content), "5432  postgres -D data")

	m = send(m, keyEnterMsg)
	g.Eq(m.input.Prompt, "Port to listen on at "+nsFar+": ")
	g.Eq(m.input.Value(), "127.0.0.1:5432")
	g.Has(ansi.Strip(m.View().Content), "to localhost:5432 on "+nsDefault)

	m = send(typeStr(m, "15432"), keyEnterMsg)
	g.Eq(m.input.Value(), nsFar+":15432 -> 5432")

	send(typeStr(m, "db"), keyEnterMsg)

	g.Eq(*created, []proto.CreateSession{{
		NS: nsFar, Name: "db",
		Forward: &proto.Forward{Remote: true, Listen: "127.0.0.1:15432", Target: "localhost:5432"},
	}})

	// Esc from the ports is back at the ways, and from there the menu.
	m, _ = farMenu(g, t, dirTree(t), devboxPorts())
	m = send(enterFar(enterFar(m, "/forward-port"), ""), keyEscMsg)
	g.Eq(rows(m), forwardRows)

	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
}

// A session that forwards a port is listed with what it forwards where the
// others have their directory, and the steps fit a narrow terminal: what is
// too long for a row — a process's command line, an address — goes on in the
// next.
func TestForwardPortRows(t *testing.T) {
	g := got.T(t)

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{
		ID: "f", Name: "fwd", Namespace: nsFar,
		Forward: &proto.Forward{Listen: loopback8080, Target: itself3000},
	}))

	m := send(New(newAPI(st)).WithNamespace(nsFar), tea.WindowSizeMsg{Width: 400, Height: 40})
	g.Has(ansi.Strip(m.View().Content), "fwd  proxy "+nsDefault+" 8080 -> "+nsFar+" 3000")

	// All of it is there, on as many rows as it takes.
	narrow := func(m Model) string {
		view := ansi.Strip(m.View().Content)

		for line := range strings.SplitSeq(view, "\n") {
			g.Lte(len([]rune(line)), 30)
		}

		return strings.NewReplacer("|", "", " ", "", "\n", "").Replace(view)
	}

	api := newAPI(st)
	api.far = &farMachine{ports: map[string][]proto.Port{nsFar: {{
		Host: itself, Port: 8080, TCP: true, PID: 5,
		Args: "/usr/local/bin/node /srv/www/site/server.js --port 8080 --workers 4",
	}}}}

	m = send(New(api).WithNamespace(nsFar), tea.WindowSizeMsg{Width: 30, Height: 12})
	m = enterFar(enterFar(m, "/forward-port"), "")
	g.Has(narrow(m), "8080/usr/local/bin/notcpde/srv/www/site/server.js--port8080--workers4")

	m = send(m, keyEnterMsg)
	g.Has(narrow(m), "tolocalhost:8080on"+nsFar)

	m = send(m, keyEnterMsg)
	g.Has(narrow(m), "proxy"+nsDefault+"8080->"+nsFar+"8080")
}
