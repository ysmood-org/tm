package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/store"
)

// forwardRows is the rows of /forward-port's first step, with one namespace
// of another machine connected.
var forwardRows = []string{"from here to " + nsFar, "from " + nsFar + " to here"}

// erase presses Backspace n times.
func erase(m Model, n int) Model {
	for range n {
		m = send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}

	return m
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

// /forward-port asks, a step at a time, which machine listens, on what port,
// where that goes and what to call it, proposing each answer from the one
// before, and starts a session of the other machine's namespace that forwards
// it. Esc goes back a step, with what was answered there.
func TestForwardPortSteps(t *testing.T) {
	g := got.T(t)
	m, created := farMenu(g, t, dirTree(t), devboxDirs())

	m = enterFar(m, "/forward-port")
	g.Eq(rows(m), forwardRows)
	g.Eq(m.pick.input.Prompt, "Forward a port: ")

	m = send(m, keyEnterMsg)
	g.Eq(m.input.Prompt, "Port to listen on here: ")

	// What can't be a port keeps the prompt open, and says why.
	m = send(typeStr(m, "web"), keyEnterMsg)
	g.Eq(m.inputPurpose, inputForwardListen)
	g.Has(m.status, "not a port: web")

	m = send(typeStr(erase(m, 3), "8080"), keyEnterMsg)
	g.Eq(m.input.Prompt, "Forward it to, on "+nsFar+": ")
	g.Eq(m.status, "")

	// The same port there is proposed, selected whole: typing replaces it.
	g.Eq(m.input.Value(), "localhost:8080")
	g.True(m.nameSelected)

	m = send(typeStr(m, "3000"), keyEnterMsg)
	g.Eq(m.input.Prompt, "Name it: ")
	g.Eq(m.input.Value(), "8080 -> "+nsFar+":3000")
	g.Has(ansi.Strip(m.View().Content), "forwards 127.0.0.1:8080 here -> localhost:3000 on "+nsFar)

	// Back a step, and another: what was answered is there to change.
	m = send(m, keyEscMsg)
	g.Eq(m.input.Value(), "localhost:3000")

	m = send(m, keyEscMsg)
	g.Eq(m.input.Value(), "127.0.0.1:8080")

	// A port typed for the target is kept when the one listened on changes.
	m = send(typeStr(m, ":9090"), keyEnterMsg)
	g.Eq(m.input.Value(), "localhost:3000")

	m = send(send(m, keyEnterMsg), keyEnterMsg)

	g.Eq(*created, []proto.CreateSession{{
		NS: nsFar, Name: "9090 -> " + nsFar + ":3000",
		Forward: &proto.Forward{Listen: ":9090", Target: "localhost:3000"},
	}})
	g.Eq(m.Result(), Result{Action: ActionAttach, NS: nsFar, ID: "id"})
}

// The other way around, the other machine listens, and what reaches the port
// there goes to this one.
func TestForwardPortFromThere(t *testing.T) {
	g := got.T(t)
	m, created := farMenu(g, t, dirTree(t), devboxDirs())

	m = enterFar(m, "/forward-port")
	m = send(send(m, keyDownMsg), keyEnterMsg)
	g.Eq(m.input.Prompt, "Port to listen on at "+nsFar+": ")

	m = send(typeStr(m, "5353"), keyEnterMsg)
	g.Eq(m.input.Prompt, "Forward it to, here: ")

	m = send(typeStr(m, "10.0.0.2:53"), keyEnterMsg)
	g.Eq(m.input.Value(), nsFar+":5353 -> 53")

	send(typeStr(m, "dns"), keyEnterMsg)

	g.Eq(*created, []proto.CreateSession{{
		NS: nsFar, Name: "dns",
		Forward: &proto.Forward{Remote: true, Listen: "127.0.0.1:5353", Target: "10.0.0.2:53"},
	}})

	// Esc from the first prompt is back at the ways, and from there the menu.
	m, _ = farMenu(g, t, dirTree(t), devboxDirs())
	m = send(send(enterFar(m, "/forward-port"), keyEnterMsg), keyEscMsg)
	g.Eq(rows(m), forwardRows)

	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
}

// A session that forwards a port is listed with what it forwards where the
// others have their directory, and the prompts fit a narrow terminal: what is
// too long for a row goes on in the next.
func TestForwardPortRows(t *testing.T) {
	g := got.T(t)

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: devbox}}))
	g.E(st.SaveSession(store.Session{
		ID: "f", Name: "fwd", Namespace: nsFar,
		Forward: &proto.Forward{Listen: "127.0.0.1:8080", Target: "localhost:3000"},
	}))

	m := send(New(newAPI(st)).WithNamespace(nsFar), tea.WindowSizeMsg{Width: 400, Height: 40})
	g.Has(ansi.Strip(m.View().Content), "fwd  127.0.0.1:8080 here -> localhost:3000 on "+nsFar)

	m = send(m, tea.WindowSizeMsg{Width: 30, Height: 12})
	m = send(send(typeStr(m, "/forward-port"), keyEnterMsg), keyEnterMsg)
	m = send(typeStr(m, "8080"), keyEnterMsg)
	m = send(m, keyEnterMsg)

	view := ansi.Strip(m.View().Content)

	for line := range strings.SplitSeq(view, "\n") {
		g.Lte(len([]rune(line)), 30)
	}

	// All of it is there, on as many rows as it takes.
	g.Has(strings.NewReplacer("|", "", " ", "", "\n", "").Replace(view), "here->localhost:8080on"+nsFar)
}
