package tui

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
)

// /service's remote-install has other machines install tm's login service, as
// its install does here. It looks for the machines in reach as /pass-namespaces
// does (see passWalk), asking each how its service stands too, then asks on which
// of them, in a picker that selects several: those that have none are selected,
// those whose service is out of date, and those that run it only while their user
// is logged in. Enter there has each install it, or bring it up to date, behind a
// line that says how far they are (see fleetTask). Esc goes back to /service's
// list.
//
// Installing it turns lingering on, which can take sudo. Where that wants a
// password the menu asks for it, for one machine after the other (see askSudo),
// before it says how it went. One reached through others, which would read the
// password, is connected here itself first, as /pass-namespaces does, if the user
// says so (see askConnectFar).

// installTitle is what the screens that show how far it is are headed.
const installTitle = "tm - install service"

// remoteInstall is the payload of its row in /service's list, whose others are
// what is done here (see service.Action).
type remoteInstall struct{}

// serviceFound is how a machine's login service stands, or why it can't say.
type serviceFound struct {
	state proto.ServiceState
	err   error
}

// errNotInReach is a machine found before that isn't any more.
var errNotInReach = errors.New("it is no longer in reach")

// pathKey is path via as one string, to find what is known of the machine at its
// end by.
func pathKey(via []string) string { return strings.Join(via, "/") }

// showRemoteInstall starts looking for the machines in reach.
func (m Model) showRemoteInstall() (tea.Model, tea.Cmd) {
	return m.lookAround(passWalk{installing: true, services: map[string]serviceFound{}})
}

// showInstallOn asks which machines are to install the service: any but this
// one, whose service has a row of its own.
func (m *Model) showInstallOn() {
	services := m.pass.services

	m.showOthers(m.pass.Machines[0], pickInstallOn, "Install the service on:", func(via []string, row *pickerItem) {
		found := services[pathKey(via)]

		switch {
		case found.err != nil:
			// It has no service, or a tm too old to say.
			row.desc += ": " + found.err.Error()
			row.checked = false
		case !found.state.Installed:
			row.hint = "not installed"
		case found.state.OutOfDate:
			row.hint = "out of date"
		case found.state.LingerOff:
			row.hint = "stops at logout"
		default:
			row.hint = "installed"
			row.checked = false
		}
	})
}

// installSelected has the machines selected install the service.
func (m Model) installSelected() (tea.Model, tea.Cmd) {
	if m.pass == nil {
		m.showMenu()

		return m, nil
	}

	api, reach := m.api, m.pass.Reach

	return m.startSelected(fleetTask{
		title:  installTitle,
		doing:  "Installing the service on",
		footer: "the server of each starts by itself from then on; its sessions keep running",
		do: func(via []string) (fleetAnswer, error) {
			in, err := api.InstallService(via, "")

			return fleetAnswer{service: in}, err
		},
		then: func(m Model, w *fleetWalk) (tea.Model, tea.Cmd) {
			return m.askSudo(sudoWalk{fleetWalk: w, reach: reach})
		},
		done:   attach.InstalledServiceNotice,
		failed: attach.NotInstalledServiceNotice,
		status: func(done, failed, same int) string {
			return fleetStatus("installed the service on", done, failed, same, "not installed", "had it already")
		},
	})
}

// sudoWalk is the machines that were asked to install the service, while the menu
// asks for the passwords their sudo takes: at is the one it is at. It is kept by
// value, as the menu before a key is still drawn after it (see Model.Update).
type sudoWalk struct {
	*fleetWalk

	// reach is what was found of the machines, to connect one here by.
	reach *client.Reach
	at    int
}

// askSudo asks for the password of the next machine whose sudo takes one, or,
// past the last of them, says how installing the service went on each.
func (m Model) askSudo(w sudoWalk) (tea.Model, tea.Cmd) {
	for ; w.at < len(w.jobs); w.at++ {
		if job := w.jobs[w.at]; job.err == nil && job.service.Sudo {
			m.sudo = w

			if client.Far(job.via) {
				m.askConnectFar(job)

				return m, nil
			}

			m.enterInput(inputSudo, "Password of "+job.service.User+":", "")
			m.input.masked = true

			return m, nil
		}
	}

	for i := range w.jobs {
		if job := &w.jobs[i]; job.err == nil {
			job.now, job.err = client.DescribeService(job.service, job.via)
			job.changed = !job.service.Already
		}
	}

	m.sudo = sudoWalk{}
	w.then = nil
	m.fleet = w.fleetWalk

	return m.fleetDone()
}

// askConnectFar asks whether to connect the machine of job here itself, for its
// password to go through no other.
func (m *Model) askConnectFar(job fleetJob) {
	without := "go on without: its server stops at logout"
	if job.service.Waits != "" {
		without = "go on without installing it there"
	}

	items := []pickerItem{
		{label: "yes", desc: "and then ask for the password; it stays connected", brief: true, payload: true},
		{label: "no", desc: without, brief: true, payload: false},
	}

	alignDescs(items)
	m.openPicker(pickConnectFar, "Connect "+job.label+" here first?", items)
	m.status = "sudo there takes a password, which the machines on the way to it would read"
}

// connectFar answers askConnectFar: with use set it has this machine connect the
// namespace of the one asked about, and goes on to its password.
func (m Model) connectFar(use bool) (tea.Model, tea.Cmd) {
	if !use {
		return m.skipSudo()
	}

	api, w := m.api, m.sudo
	job := &w.jobs[w.at]

	return m.change(true, "connecting "+job.label+" here", func() answer {
		p, src, ok := w.reach.PassHere(job.via)
		err := errNotInReach

		if ok {
			_, err = api.PassNamespace(p)
		}

		return func(m Model) (tea.Model, tea.Cmd) {
			if err != nil {
				job.service, job.err = client.WithPassword(job.service, proto.ServiceInstalled{}, err)
				w.at++

				return m.askSudo(w)
			}

			job.via = []string{p.ID}
			said := m.printNotice(attach.PassedNotice(client.PassedName(src), w.reach.Machines[0].Label))
			next, cmd := m.askSudo(w)

			return next, tea.Sequence(said, cmd)
		}
	})
}

// skipSudo goes on without the password asked for: lingering stays off there.
func (m Model) skipSudo() (tea.Model, tea.Cmd) {
	w := m.sudo

	m.input.SetValue("")

	m.status = ""
	w.at++

	return m.askSudo(w)
}

// submitSudo has the machine asked about try again with password. One its sudo
// refuses keeps the prompt open, with what it said in the header.
func (m Model) submitSudo(password string) (tea.Model, tea.Cmd) {
	if password == "" {
		m.status = "type the password, or esc to go on without"

		return m, nil
	}

	api, w := m.api, m.sudo
	job := &w.jobs[w.at]

	m.input.SetValue("") // nor does undo bring it back

	return m.change(true, "turning lingering on", func() answer {
		in, err := api.InstallService(job.via, password)

		return func(m Model) (tea.Model, tea.Cmd) {
			if err == nil && in.Refused != "" {
				m.status = in.Refused

				return m, nil
			}

			job.service, job.err = client.WithPassword(job.service, in, err)
			w.at++

			return m.askSudo(w)
		}
	})
}

// viewSudo is the prompt for a password, over what it is for.
func (m Model) viewSudo() string {
	th, job := styles(), m.sudo.jobs[m.sudo.at]

	under := th.dim.Render("for sudo on ") + th.desc.Render(job.label) +
		th.dim.Render(", to turn lingering on: its server then runs from boot, not from login to logout")

	return m.headerBox([]string{m.inputView(m.input) + "\n" + ansi.Wrap(under, m.width, "")}) + "\n" +
		m.footer("esc goes on without it")
}
