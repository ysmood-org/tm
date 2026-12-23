package tui

import (
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// /export-history saves a session's history to a file on this machine, in up
// to five steps: which session; as plain text or with its colors; which
// directory the file goes into — the picker of directories a new session
// starts from; what the file is called, a name proposed from the session's
// and selected whole, so Enter takes it and typing replaces it; and, when a
// file of that name is there already, whether to replace it. Esc goes back a
// step (see back). The menu then quits and app.Run writes the file (see
// ActionExport): a history can be long, and one from another machine slow to
// arrive.

// Export is one export as the menu put it together.
type Export struct {
	// NS and ID are the session, and Name what it is called in the menu.
	NS, ID string
	Name   string
	// Colors keeps the history's colors and links, as the escape sequences a
	// terminal draws them from; without it the file is plain text.
	Colors bool
	// Path is the file its history goes to, on this machine.
	Path string
	// Overwrite lets the export replace the file there already.
	Overwrite bool
}

// exportColors is the data attached to a row of /export-history's second
// step: whether the file keeps the history's colors.
type exportColors bool

// What the file of an export is called after the session: plain text is a
// text file, and one with escape sequences in it is what a terminal logged.
const (
	exportPlainExt  = ".txt"
	exportColorsExt = ".log"
)

// exportFileName is the name proposed for the file session name's history is
// saved to: the session's, with what a file's name can't hold on one system
// or another replaced, and an extension that says whether it has colors.
func exportFileName(name string, colors bool) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '-'
		}

		return r
	}, strings.TrimSpace(name))

	if strings.Trim(name, ".") == "" {
		name = "session"
	}

	if colors {
		return name + exportColorsExt
	}

	return name + exportPlainExt
}

// exportHistory takes the session picked in /export-history's first step and
// opens the next.
func (m Model) exportHistory(p sessPayload) (tea.Model, tea.Cmd) {
	m.export = Export{NS: p.ns, ID: p.id, Name: p.label}
	m.showExportFormat()

	return m, nil
}

// showExportFormat opens /export-history's second step: plain text, which is
// on top, or with the colors.
func (m *Model) showExportFormat() {
	m.openPicker(pickExportFormat, "Export history of "+m.export.Name+" as:", []pickerItem{
		{
			label: "plain text", desc: "without its colors and links, for an editor or a search", brief: true,
			payload: exportColors(false),
		},
		{
			label: "with colors", desc: "as /history shows it; less -R reads it", brief: true,
			payload: exportColors(true),
		},
	})
}

// showExportDest opens /export-history's third step: the directory, on this
// machine, the file goes into.
func (m *Model) showExportDest() {
	m.dirNS, m.pickFiles = "", false
	m.openDirPicker(pickExportDest, "Export history of "+m.export.Name+" to: ")
}

// askExportName opens /export-history's fourth step: what the file is
// called, name proposed and selected whole.
func (m *Model) askExportName(name string) {
	m.enterInput(inputExportName, "File name:", name)
	m.input.selected = name != ""
}

// selectExport takes the row picked in one of /export-history's steps after
// the first and opens the next.
func (m Model) selectExport(payload any) (tea.Model, tea.Cmd) {
	switch p := payload.(type) {
	case exportColors:
		m.export.Colors = bool(p)
		m.showExportDest()
	case dirPayload:
		if p.path == "" {
			return m, nil
		}

		m.exportDir = p.path
		m.askExportName(exportFileName(m.export.Name, m.export.Colors))
	case bool:
		if !p {
			m.status = "kept " + baseName(m.export.Path)
			m.showMenu()

			return m, nil
		}

		m.export.Overwrite = true

		return m.startExport()
	}

	return m, nil
}

// submitExportName takes the file's name as typed. A path is taken as one:
// from the directory picked, unless it starts at the root. What can't be a
// file keeps the prompt open, with the reason in the header.
func (m Model) submitExportName(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		m.status = emptyName

		return m, nil
	}

	path := name
	if !filepath.IsAbs(path) {
		path = m.join(m.exportDir, name)
	}

	info, err := os.Lstat(path)

	switch {
	case err != nil:
		m.export.Path = path

		return m.startExport()
	case info.IsDir():
		m.status = m.shortPath(path) + " is a directory"

		return m, nil
	}

	m.export.Path = path

	// As /copy asks: keeping is on top, and what would be replaced ends the
	// prompt, as one path.
	m.openPicker(pickExportOverwrite, "Replace "+m.shortPath(path)+"?", []pickerItem{
		{label: "keep", desc: "leave the one there as it is", brief: true, payload: false},
		{label: "replace", desc: "the one there is deleted", brief: true, payload: true},
	})

	return m, nil
}

// viewExportName is the name prompt of /export-history, the name drawn
// selected while it is, and the directory picked under it.
func (m Model) viewExportName() string {
	th := styles()

	return m.headerBox([]string{
		m.selectableInput() + "\n" + th.dim.Render("in ") + th.desc.Render(m.shortPath(m.exportDir)),
	})
}

// startExport records the export and quits, so app.Run can carry it out once
// the menu has torn down.
func (m Model) startExport() (tea.Model, tea.Cmd) {
	m.result = Result{Action: ActionExport, Export: m.export}
	m.quit = true

	return m, tea.Quit
}
