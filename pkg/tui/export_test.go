package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// /export-history asks which session, whether its history keeps its colors
// — plain text on top — which directory the file goes into — the one tm was
// started in on top — and what it is called, a name proposed from the
// session's and selected whole: Enter takes each. It then quits with the
// export for app.Run to carry out. A file of that name there already is
// replaced only when asked, and esc goes back a step at a time.
func TestExportHistorySteps(t *testing.T) {
	g := got.T(t)
	root := dirTree(t)

	const name = "build"

	file := filepath.Join(root, name+exportPlainExt)
	want := Export{NS: nsDefault, ID: "w", Name: name, Path: file}

	st := newStore(g, t)
	g.E(st.SaveSession(store.Session{ID: "w", Name: name, Namespace: nsDefault}))

	esc, down := tea.KeyPressMsg{Code: tea.KeyEscape}, tea.KeyPressMsg{Code: tea.KeyDown}

	// To the name's prompt, by Enter but for the format, which key picks.
	// A menu of its own each time: a model's copies share what is typed.
	ask := func(format ...tea.Msg) Model {
		g.Helper()

		menu, _ := newSessionMenu(st, root)

		m := send(typeStr(menu, "/export-history"), keyEnterMsg)
		g.Eq(m.pickFor, pickExportHistory)
		g.Eq(m.pick.input.Prompt, "Export history of: ")

		m = send(m, keyEnterMsg)
		g.Eq(m.pickFor, pickExportFormat)
		g.Eq(m.pick.input.Prompt, "Export history of "+name+" as: ")
		g.Eq(rows(m), []string{"plain text", "with colors"})

		for _, msg := range format {
			m = send(m, msg)
		}

		m = send(m, keyEnterMsg)
		g.Eq(m.pickFor, pickExportDest)
		g.Eq(m.pick.input.Prompt, "Export history of "+name+" to: ")
		g.Eq(rows(m)[0], root)

		m = send(m, keyEnterMsg)
		g.Eq(m.mode, modeInput)
		g.Eq(m.inputPurpose, inputExportName)
		g.Eq(m.input.Prompt, "File name: ")
		g.True(m.input.selected)
		g.Has(ansi.Strip(m.View().Content), "in "+root)

		return m
	}

	done := func(m Model, want Export) {
		g.Helper()
		g.True(m.quit)
		g.Eq(m.result.Action, ActionExport)
		g.Eq(m.result.Export, want)
	}

	m := ask()
	g.Eq(m.input.Value(), name+exportPlainExt)
	done(send(m, keyEnterMsg), want)

	// With its colors, under a name that says so.
	m = ask(down)
	g.Eq(m.input.Value(), name+exportColorsExt)

	colored := want
	colored.Colors, colored.Path = true, filepath.Join(root, name+exportColorsExt)
	done(send(m, keyEnterMsg), colored)

	// Typing replaces the name proposed; a path is taken as one.
	renamed := want
	renamed.Path = filepath.Join(root, "other.txt")
	done(send(typeStr(ask(), "other.txt"), keyEnterMsg), renamed)

	renamed.Path = filepath.Join(root, "app", "deep.txt")
	done(send(typeStr(ask(), "app/deep.txt"), keyEnterMsg), renamed)

	// No name, or a directory's, keeps the prompt open and says why.
	m = send(send(ask(), tea.KeyPressMsg{Code: tea.KeyBackspace}), keyEnterMsg)
	g.False(m.quit)
	g.Eq(m.status, "name cannot be empty")

	m = send(typeStr(ask(), "app"), keyEnterMsg)
	g.False(m.quit)
	g.Eq(m.inputPurpose, inputExportName)
	g.Has(m.status, "app is a directory")

	// One of that name is there: kept, unless told otherwise.
	g.E(os.WriteFile(file, nil, 0o600))

	replace := func() Model {
		g.Helper()

		m := send(ask(), keyEnterMsg)
		g.False(m.quit)
		g.Eq(m.pickFor, pickExportOverwrite)
		g.Eq(m.pick.input.Prompt, "Replace "+file+"? ")

		return m
	}

	m = send(replace(), keyEnterMsg)
	g.False(m.quit)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "kept "+name+exportPlainExt)

	replaced := want
	replaced.Overwrite = true
	done(send(send(replace(), down), keyEnterMsg), replaced)

	// Esc: the name, as it was typed, the directory, the format, the session,
	// the menu.
	m = send(replace(), esc)
	g.Eq(m.inputPurpose, inputExportName)
	g.Eq(m.input.Value(), name+exportPlainExt)

	m = send(m, esc)
	g.Eq(m.pickFor, pickExportDest)

	m = send(m, esc)
	g.Eq(m.pickFor, pickExportFormat)

	m = send(m, esc)
	g.Eq(m.pickFor, pickExportHistory)

	m = send(m, esc)
	g.Eq(m.pickFor, pickMenu)
}

// The file an export goes to is named after the session, without what a
// file's name can't hold, with an extension that says whether it has colors.
func TestExportFileName(t *testing.T) {
	g := got.T(t)

	for name, want := range map[string]string{
		"logs": "logs.txt", "dup (dup-a)": "dup (dup-a).txt", "a/b:c": "a-b-c.txt", "..": "session.txt", " ": "session.txt",
	} {
		g.Desc("%q", name).Eq(exportFileName(name, false), want)
	}

	g.Eq(exportFileName("logs", true), "logs.log")
}
