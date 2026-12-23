package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/store"
)

// Once a command is picked its list no longer shows which it was, so the prompt
// of what it opens says what is being done.
func TestPromptsNameTheAction(t *testing.T) {
	g := got.T(t)

	const name = "my api"

	st := newStore(g, t)
	seedNamespace(g, st, nsWork)
	g.E(st.SaveSession(store.Session{ID: "a1", Name: name, Namespace: nsDefault}))

	// Each case has a menu of its own: copies of one share what is typed in it.
	menu := func() Model {
		return send(New(newAPI(st)).WithService(&fakeService{}), tea.WindowSizeMsg{Width: 100, Height: 40})
	}

	prompt := func(m Model) string {
		if m.mode == modeInput {
			return m.input.Prompt
		}

		return m.pick.input.Prompt
	}

	check := func(command, want string) Model {
		g.Helper()

		m := send(typeStr(menu(), command), keyEnterMsg)
		g.Desc("%s", command).Eq(prompt(m), want+" ")
		g.Has(ansi.Strip(m.View().Content), want)

		return m
	}

	check("/new-session", "New session in:")
	check("/history", "Show history of:")
	check("/clear-history", "Clear history of:")
	check("/use-namespace", "Use namespace:")
	check("/drop-namespace", "Drop namespace:")
	check("/share-namespace", "Share namespace:")
	check("/connect", "Connect to address:")
	check("/service", "Service:")

	// Back on the main menu, the prompt is tm's own again.
	back := send(check("/kill-session", "Kill session:"), tea.KeyPressMsg{Code: tea.KeyEscape})
	g.Eq(back.pickFor, pickMenu)
	g.Eq(prompt(back), menuPrompt)

	// A rename asks twice: which, then for its new name, the old one filled in.
	m := send(check("/rename-session", "Rename session:"), keyEnterMsg)
	g.Eq(prompt(m), "Rename session to: ")
	g.Eq(m.input.Value(), name)

	m = send(typeStr(check("/rename-namespace", "Rename namespace:"), nsWork), keyEnterMsg)
	g.Eq(prompt(m), "Rename namespace to: ")
	g.Eq(m.input.Value(), nsWork)

	// Whatever command is added, what it opens has a prompt of its own.
	for _, c := range palette {
		next, _ := menu().selectMenu(menuPayload{isCmd: true, cmdID: c.id})

		m, ok := next.(Model)
		g.True(ok)

		if m.mode == modeInput || m.mode == modePick && m.pickFor != pickMenu {
			g.Desc("%s has the main menu's prompt", c.label).Neq(prompt(m), menuPrompt)
			g.Desc("%s has an empty prompt", c.label).Neq(prompt(m), " ")
		}
	}
}
