package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/service"
	"github.com/ysmood/got"
)

// remoteRow is the row of /service's list that installs it on other machines.
const remoteRow = "remote-install"

// The paths to the machines of fleet past the first, nsFar.
const (
	pathYard = nsFar + "/" + nsYard
	pathQuay = pathYard + "/" + nsQuay
)

// login is the login services of the machines a remote-install finds, by the path
// to each: how each stands, or why it can't say, what each answers when it is asked
// to install it, or why it doesn't, and the password its sudo takes. asked is what
// was asked, a password after the path.
type login struct {
	state    map[string]proto.ServiceState
	cant     map[string]string
	answer   map[string]proto.ServiceInstalled
	fail     map[string]string
	password string
	asked    []string
}

func (l *login) install(via []string, password string) (proto.ServiceInstalled, error) {
	path := strings.Join(via, "/")
	l.asked = append(l.asked, strings.TrimSpace(path+" "+password))

	in := l.answer[path]

	switch {
	case l.fail[path] != "":
		return proto.ServiceInstalled{}, errors.New(l.fail[path])
	case password == "":
	case password == l.password:
		in = proto.ServiceInstalled{StartsAt: proto.AtBoot, User: in.User}
	default:
		in.Refused = "1 incorrect password attempt"
	}

	return in, nil
}

// installMenu is the menu of passMenu with svc, in /service's list, whose machines
// have the login services of l.
func installMenu(g got.G, t *testing.T, svc Service, l *login) Model {
	api := passMenu(g, t, fleet()).api.(fakeAPI)
	api.install = l.install
	api.service = func(via []string) (proto.ServiceState, error) {
		path := strings.Join(via, "/")
		if why := l.cant[path]; why != "" {
			return proto.ServiceState{}, errors.New(why)
		}

		return l.state[path], nil
	}

	m := send(New(api), tea.WindowSizeMsg{Width: 300, Height: 40}) // so no notice wraps
	if svc != nil {
		m = m.WithService(svc)
	}

	return enter(typeStr(m, "/service"))
}

// drawn is what the menu shows, without its colors.
func drawn(m Model) string { return ansi.Strip(m.View().Content) }

// said is the lines the menu left in the scrollback.
func said(m Model) []string { return strings.Split(ansi.Strip(strings.Join(m.notices, "\n")), "\n") }

// The row is there once a namespace of another machine is connected, last, and
// alone where this system has no service of its own.
func TestRemoteInstallRow(t *testing.T) {
	g := got.T(t)

	g.False(slices.Contains(rows(openService(t, &fakeService{})), remoteRow))

	all := rows(installMenu(g, t, &fakeService{}, &login{}))
	g.Len(all, len(service.Actions)+1)
	g.Eq(all[len(all)-1], remoteRow)

	m := installMenu(g, t, nil, &login{})
	g.Eq(m.pickFor, pickService)
	g.Eq(rows(m), []string{remoteRow})
	g.Has(m.status, "no login service")
}

// It lists the machines in reach, however far, all selected but those out of
// reach, and has those selected install the service, saying for each how that
// went. This machine isn't among them, nor is its service touched.
func TestRemoteInstall(t *testing.T) {
	g := got.T(t)

	svc := &fakeService{}
	l := &login{
		answer: map[string]proto.ServiceInstalled{
			nsFar: {StartsAt: proto.AtLogin}, pathQuay: {StartsAt: proto.AtBoot, Already: true},
		},
		fail: map[string]string{pathYard: "no room"},
	}

	next, cmd := typeStr(installMenu(g, t, svc, l), "remote").Update(keyEnterMsg)
	m := next.(Model)
	g.Has(drawn(m), installTitle)
	g.Has(drawn(m), "Asking the machines in reach")

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickInstallOn)
	g.Has(drawn(m), "Install the service on:")
	g.Has(drawn(m), "through far > yard")
	g.Has(rowOf(g, drawn(m), "through far > yard"), "not installed")
	g.Eq(boxes(m), []string{ // vault is out of reach
		boxChecked + nsFar, boxChecked + nsYard, boxChecked + nsQuay, boxUnchecked + nsVault,
	})

	next, cmd = m.Update(keyEnterMsg)
	m = next.(Model)
	g.Has(drawn(m), "Installing the service on 3 machines")
	g.Eq(send(m, keyEscMsg).mode, modeProgress) // it is waited out

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickMenu)
	g.Nil(m.pass)
	g.Eq(l.asked, []string{nsFar, pathYard, pathQuay})
	g.Len(svc.ran, 0)
	g.Eq(m.status, "installed the service on 1 machine, 1 not installed, 1 had it already")
	g.Eq(said(m), []string{
		"[tm installed the service on far @ devbox: its server starts at login]",
		"[tm did not install the service on yard @ ybox: no room]",
	})
}

// Each row says how the service stands there. One that is out of date is selected,
// to be brought up to date, and so is one that stops at logout; one there is
// nothing to do for isn't, nor one that can't have it.
func TestRemoteInstallStates(t *testing.T) {
	g := got.T(t)

	l := &login{
		state: map[string]proto.ServiceState{
			nsFar: {Installed: true, OutOfDate: true, LingerOff: true}, pathYard: {Installed: true},
		},
		cant: map[string]string{pathQuay: "tm there is too old for this"},
	}

	m := enter(typeStr(installMenu(g, t, &fakeService{}, l), "remote"))
	g.Eq(boxes(m), []string{
		boxChecked + nsFar, boxUnchecked + nsYard, boxUnchecked + nsQuay, boxUnchecked + nsVault,
	})
	g.Has(rowOf(g, drawn(m), "@ "+devbox), "out of date")
	g.Has(rowOf(g, drawn(m), "@ "+hostY), " installed")
	g.Has(rowOf(g, drawn(m), "@ "+hostQ), ": tm there is too old for this")

	enter(m)

	g.Eq(l.asked, []string{nsFar})

	l.state = map[string]proto.ServiceState{
		nsFar: {Installed: true, LingerOff: true}, pathYard: {Installed: true},
	}
	m = enter(typeStr(installMenu(g, t, &fakeService{}, l), "remote"))
	g.Eq(boxes(m)[:2], []string{boxChecked + nsFar, boxUnchecked + nsYard})
	g.Has(rowOf(g, drawn(m), "@ "+devbox), "stops at logout")
}

// Only the machines selected are asked, and with none selected the list stays.
func TestRemoteInstallSelected(t *testing.T) {
	g := got.T(t)

	l := &login{}
	m := enter(typeStr(installMenu(g, t, &fakeService{}, l), "remote"))

	for _, key := range []tea.Msg{keySpaceMsg, keyDownMsg, keySpaceMsg, keyDownMsg, keySpaceMsg} {
		m = send(m, key)
	}

	m = enter(m)
	g.Eq(m.pickFor, pickInstallOn)
	g.Has(m.status, "nothing is selected")
	g.Len(l.asked, 0)

	m = enter(send(m, keySpaceMsg)) // the row the cursor is on: quay

	g.Eq(l.asked, []string{pathQuay})
	g.Eq(m.status, "installed the service on 1 machine")
}

// sudoMenu is installMenu where sudo takes a password on far, whose service is
// installed without, and on yard, whose service waits for it, both connected here,
// and on quay, which is only reached through yard, once Enter had them all install
// it. The passes asked for are noted in the reach it returns.
func sudoMenu(g got.G, t *testing.T) (Model, *login, *reach) {
	l := &login{password: " se cret", answer: map[string]proto.ServiceInstalled{
		nsFar:       {StartsAt: proto.AtLogin, LingerOff: true, User: "bob", Sudo: true},
		nsYard:      {Waits: "systemd is not running for amy.", LingerOff: true, User: "amy", Sudo: true},
		pathThrough: {StartsAt: proto.AtLogin, LingerOff: true, User: "eve", Sudo: true},
	}}

	r := fleet()
	mc := r.machines[""]
	mc.Connected = append(mc.Connected, far(nsYard, hostY, ""))
	r.machines[""] = mc
	r.machines[nsYard] = r.machines[pathYard]
	r.machines[pathThrough] = r.machines[pathQuay]

	api := passMenu(g, t, r).api.(fakeAPI)
	api.install = l.install

	m := send(New(api), tea.WindowSizeMsg{Width: 300, Height: 40})
	m = enter(enter(typeStr(enter(typeStr(m, "/service")), "remote")))

	return m, l, r
}

// pathThrough is the path to quay in sudoMenu.
const pathThrough = nsYard + "/" + nsQuay

// Once all were asked, the menu stops at each machine whose sudo takes a password,
// for that, which it never shows: a wrong one is asked for again.
func TestRemoteInstallSudo(t *testing.T) {
	g := got.T(t)

	m, l, r := sudoMenu(g, t)
	g.Eq(l.asked, []string{nsFar, nsYard, pathThrough})
	g.Eq(m.mode, modeInput)
	g.Has(drawn(m), "Password of bob:")
	g.Has(drawn(m), "for sudo on far @ devbox")
	g.Len(m.notices, 0)

	g.Has(enter(m).status, "type the password")

	// On a phone what it is for wraps between words.
	g.Has(drawn(send(m, tea.WindowSizeMsg{Width: 48, Height: 20})), "\nto logout\n")

	m = typeStr(m, "oops")
	g.Has(drawn(m), "Password of bob: ****")
	g.False(strings.Contains(drawn(m), "oops"))

	// Nothing takes it back while it is tried, nor brings it back after.
	next, cmd := m.Update(keyEnterMsg)
	m = next.(Model)
	g.Has(m.status, "turning lingering on")
	g.Eq(send(m, keyEscMsg).asked, m.asked)

	m = settle(m, cmd)
	g.Has(drawn(m), "1 incorrect password attempt")
	g.Has(drawn(m), "for sudo on far @ devbox")
	g.Eq(send(m, ctrlKey('z')).input.Value(), "")

	m = enter(typeStr(m, " se cret")) // spaces are part of it
	g.Has(drawn(m), "Password of amy:")
	g.Has(drawn(m), "for sudo on yard @ ybox")
	g.False(strings.Contains(drawn(m), "incorrect"))

	m = enter(typeStr(m, " se cret"))
	m = enter(typeStr(m, "no")) // to connecting quay here
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.mode, modePick)
	g.Nil(m.sudo.fleetWalk)
	g.Len(r.passed, 0)
	g.Eq(l.asked[3:], []string{nsFar + " oops", nsFar + "  se cret", nsYard + "  se cret"})
	g.Eq(m.status, "installed the service on 3 machines")
	g.Eq(said(m), []string{
		"[tm installed the service on far @ devbox: its server starts at boot]",
		"[tm installed the service on yard @ ybox: its server starts at boot]",
		"[tm installed the service on quay @ qbox: its server starts at login, and stops at logout: to have it run " +
			"from boot, run sudo loginctl enable-linger eve there, as its password is only asked for once it is " +
			"connected here itself]",
	})

	// What is typed in the next prompt is shown.
	g.Has(drawn(typeStr(enter(typeStr(m, "/connect")), "abc")), "abc")
}

// The machines on the way to one reached through others would read its password, so
// the menu asks whether to connect it here itself first, and then goes on to the
// password, which is sent to it alone.
func TestRemoteInstallSudoFar(t *testing.T) {
	g := got.T(t)

	toFar := func() (Model, *login, *reach) {
		m, l, r := sudoMenu(g, t)
		m = send(send(m, keyEscMsg), keyEscMsg) // past far's password, and yard's
		g.Eq(m.pickFor, pickConnectFar)
		g.Has(drawn(m), "Connect quay @ qbox here first?")
		g.Has(m.status, "would read")
		g.Eq(rows(m), []string{"yes", "no"})

		return m, l, r
	}

	m, l, r := toFar()

	next, cmd := m.Update(keyEnterMsg) // yes
	m = next.(Model)
	g.Has(m.status, "connecting quay @ qbox here")
	g.Eq(send(m, keyEscMsg).asked, m.asked)
	g.Len(r.passed, 0) // in the background

	m = settle(m, cmd)

	g.Eq(r.passed, []proto.Pass{{ID: nsQuay, Name: nsQuay, Host: hostQ, From: []string{nsYard}}})
	g.Eq(said(m), []string{"[tm passed quay @ qbox to default]"})
	g.Has(drawn(m), "Password of eve:")

	l.answer[nsQuay] = l.answer[pathThrough]
	m = enter(typeStr(m, " se cret"))

	g.Eq(l.asked[3:], []string{nsQuay + "  se cret"})
	g.Eq(m.pickFor, pickMenu)
	g.Has(said(m), "[tm installed the service on quay @ qbox: its server starts at boot]")

	// Esc is no.
	m, l, r = toFar()
	m = press(m, keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Len(r.passed, 0)
	g.Len(l.asked, 3)

	// One that can't be connected keeps what it installed, and says why.
	m, l, r = toFar()
	r.fail[nsQuay] = "no way there"
	m = enter(m)
	g.Eq(m.pickFor, pickMenu)
	g.Len(l.asked, 3)
	g.Has(strings.Join(said(m), "\n"), "connected here itself (no way there)]")
}

// press sends msg, and runs what that starts, as enter does for Enter.
func press(m Model, msg tea.Msg) Model {
	next, cmd := m.Update(msg)

	return settle(next.(Model), cmd)
}

// Esc goes on without a password, to the next machine: what is installed without
// stays, and says how to turn lingering on, and what waits for it isn't installed.
func TestRemoteInstallSudoSkipped(t *testing.T) {
	g := got.T(t)

	m, l, _ := sudoMenu(g, t)
	m = send(typeStr(m, "half"), keyEscMsg)
	g.Has(drawn(m), "Password of amy:")
	g.Eq(m.input.Value(), "")

	m = press(press(m, keyEscMsg), keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Len(l.asked, 3)
	g.Eq(m.status, "installed the service on 2 machines, 1 not installed")
	g.Eq(said(m)[:2], []string{
		"[tm installed the service on far @ devbox: its server starts at login, and stops at logout: to have it run " +
			"from boot, run sudo loginctl enable-linger bob there]",
		"[tm did not install the service on yard @ ybox: systemd is not running for amy. To start it, and keep it " +
			"running from boot, run sudo loginctl enable-linger amy there]",
	})

	// One that can't be reached any more keeps what it installed before.
	m, l, _ = sudoMenu(g, t)
	l.fail = map[string]string{nsFar: "offline", nsYard: "offline"}
	m = press(enter(typeStr(enter(typeStr(m, "x")), "x")), keyEscMsg)
	g.Eq(m.status, "installed the service on 2 machines, 1 not installed")
	g.Has(said(m)[0], "run sudo loginctl enable-linger bob there (offline)")
	g.Has(said(m)[1], "[tm did not install the service on yard @ ybox: offline]")
}

// Esc goes back to /service's list, on the row, from the machines and while they
// are looked for, and asks nothing of any.
func TestRemoteInstallBack(t *testing.T) {
	g := got.T(t)

	l := &login{}
	m := typeStr(installMenu(g, t, &fakeService{}, l), "remote")

	next, cmd := m.Update(keyEnterMsg)
	left := settle(send(next.(Model), keyEscMsg), cmd)
	g.Eq(left.mode, modePick)
	g.Eq(left.pickFor, pickService)
	g.Eq(cursorRow(left), remoteRow)

	m = send(enter(m), keyEscMsg)
	g.Eq(m.pickFor, pickService)
	g.Eq(cursorRow(m), remoteRow)

	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(cursorRow(m), "/service")
	g.Len(l.asked, 0)
}
