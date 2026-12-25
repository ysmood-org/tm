package tui

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/service"
)

// Service is this machine's login service for the tm server (see package
// service), as /service manages it.
type Service interface {
	// Status reports what is installed and running.
	Status() (service.State, error)
	// Run carries out an action and returns what to tell the user, a line each.
	Run(a service.Action) ([]string, error)
	// Manager names the service manager the service is kept by.
	Manager() string
	// InstallAsks reports whether installing puts a question to the user
	// first, which only the terminal can (see ActionServiceInstall).
	InstallAsks() bool
}

// WithService gives the menu the login service /service manages. Without one,
// /service says there is none.
func (m Model) WithService(s Service) Model {
	m.svc = s

	return m
}

// serviceDone carries an action's outcome back from the background, where it
// ran: installing waits for the server to start.
type serviceDone struct {
	action service.Action
	lines  []string
	err    error
}

// errNoService is a system tm has no service manager for.
var errNoService = errors.New("no login service on this system")

// showService opens /service: a chooser of its actions, each saying how it
// stands. Status comes first, so an Enter typed out of habit changes nothing.
// Installing the service on other machines comes last, once a namespace of one is
// connected, and is there alone where this system has no service.
func (m *Model) showService() {
	if m.serviceBusy {
		m.status = "service " + string(m.serviceAction) + " is still running"

		return
	}

	items, err := m.serviceRows()

	if len(m.remotes()) > 0 {
		items = append(items, pickerItem{
			label: "remote-install", desc: "install it on other machines, those in reach", key: "service:remote-install",
			payload: remoteInstall{},
		})
	}

	if len(items) > 0 {
		for i := range items {
			items[i].brief = true
		}

		alignDescs(items)
		m.openPicker(pickService, "Service:", items)
	}

	if err != nil {
		m.status = err.Error()
	}
}

// serviceRows is the rows of /service's list about this machine's service.
func (m *Model) serviceRows() ([]pickerItem, error) {
	if m.svc == nil {
		return nil, errNoService
	}

	st, err := m.svc.Status()
	if err != nil {
		return nil, err
	}

	installHint := ""

	switch {
	case st.Installed && !st.Current:
		installHint = "out of date"
	case st.Installed:
		installHint = "installed"
	}

	uninstallHint := ""
	if !st.Installed {
		uninstallHint = "not installed"
	}

	return []pickerItem{
		{
			label: "status", desc: "is it installed, and is the server running?", key: "service:status",
			payload: service.ActionStatus,
		},
		{
			label: "install", desc: "start the server at login, with " + m.svc.Manager(), key: "service:install",
			hint: installHint, payload: service.ActionInstall,
		},
		{
			label: "uninstall", desc: "stop starting the server at login; sessions keep running",
			hint: uninstallHint, payload: service.ActionUninstall,
		},
	}, nil
}

// selectServiceRow takes the row picked in /service's list: what to do about this
// machine's service, or about that of others.
func (m Model) selectServiceRow(payload any) (tea.Model, tea.Cmd) {
	switch p := payload.(type) {
	case service.Action:
		return m.selectService(p)
	case remoteInstall:
		return m.showRemoteInstall()
	}

	return m, nil
}

// selectService runs the picked action in the background, on a screen that
// shows its outcome once it is done — but an install that asks the user
// something first, as `tm service install` does, quits the menu for app.Run to
// install on the terminal (see ActionServiceInstall).
func (m Model) selectService(a service.Action) (tea.Model, tea.Cmd) {
	if a == service.ActionInstall && m.svc.InstallAsks() {
		m.result = Result{Action: ActionServiceInstall, Back: m.here()}
		m.quit = true

		return m, tea.Quit
	}

	m.mode = modeService
	m.serviceAction = a
	m.serviceLines = nil
	m.serviceBusy = true

	svc := m.svc

	return m, patient(func() tea.Msg {
		lines, err := svc.Run(a)

		return serviceDone{action: a, lines: lines, err: err}
	})
}

// onServiceDone shows an action's outcome — on its screen, or, when the user
// left it meanwhile, in the header.
func (m Model) onServiceDone(msg serviceDone) (tea.Model, tea.Cmd) {
	m.serviceBusy = false
	m.serviceLines = msg.lines

	if msg.err != nil {
		m.serviceLines = append(m.serviceLines, msg.err.Error())
	}

	if m.mode == modeService {
		return m, nil
	}

	switch {
	case msg.err != nil:
		m.status = "service " + string(msg.action) + ": " + msg.err.Error()
	case len(msg.lines) > 0:
		m.status = msg.lines[0]
	}

	return m, nil
}

// viewService shows what a /service action did, wrapped to fit the box.
func (m Model) viewService() string {
	th := styles()

	var b strings.Builder

	b.WriteString(th.session.Render("service " + string(m.serviceAction)))

	lines := m.serviceLines
	if m.serviceBusy {
		lines = []string{m.dots()}
	}

	for _, l := range lines {
		b.WriteString("\n")
		b.WriteString(ansi.Wrap(l, m.width, ""))
	}

	return m.box("tm - service", []string{b.String()}) + "\n" + m.footer("press any key to go back")
}
