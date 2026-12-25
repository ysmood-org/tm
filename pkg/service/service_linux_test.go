package service

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/lock"
	"github.com/ysmood-org/tm/pkg/proto"
)

// The systemctl calls these tests expect more than once: after a unit file
// changed, and to have the unit start at login.
const (
	daemonReload = "systemctl --user daemon-reload"
	enableUnit   = "systemctl --user enable tm.service"
	restartUnit  = "systemctl --user restart tm.service"

	// isEnabled is what systemctl says of a unit that starts at login.
	isEnabled = "enabled"
)

// Installing writes the unit, enables and starts it; installing it unchanged
// again only makes sure it runs, and a changed unit is restarted.
func TestInstallSystemd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	f.answer = func(call string) (string, error) {
		switch {
		case strings.Contains(call, " is-enabled "):
			return isEnabled, nil
		case strings.Contains(call, " show "):
			return "4321", nil
		}

		return "", nil
	}

	g.E(s.Install())
	g.Eq(f.calls, []string{
		daemonReload,
		enableUnit,
		restartUnit,
	})

	b, err := os.ReadFile(s.Where())
	g.E(err)
	g.Eq(string(b), s.systemdUnit())

	st, err := s.Status()
	g.E(err)
	g.Eq(st, State{Installed: true, Current: true, Loaded: true, LingerOff: true, PID: 4321})

	f.calls = nil

	g.E(s.Install())
	g.Eq(f.calls, []string{enableUnit, "systemctl --user start tm.service"})

	f.calls = nil
	removed, err := s.Uninstall()
	g.E(err)
	g.True(removed)
	g.Eq(f.calls, []string{"systemctl --user disable --now tm.service", daemonReload})

	_, err = os.Stat(s.Where())
	g.True(os.IsNotExist(err))

	removed, err = s.Uninstall()
	g.E(err)
	g.False(removed)
}

// Once the service is installed, its status says when the user's systemd runs
// only while they are logged in, and how to have it run from boot.
func TestStatusLinger(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", nil)
	f.answer = func(call string) (string, error) {
		if strings.Contains(call, " is-enabled ") {
			return isEnabled, nil
		}

		return "", nil
	}

	const stopped = "server   not running"

	lines, err := s.Run(ActionStatus)
	g.E(err)
	g.Eq(lines, []string{"service  not installed", stopped})

	g.E(s.installFile(s.Where(), s.systemdUnit()))

	enabled := "service  " + s.Where() + " (systemd, enabled)"

	lines, err = s.Run(ActionStatus)
	g.E(err)
	g.Eq(lines, []string{
		enabled,
		stopped,
		"linger   not enabled: the server starts at login and stops at logout",
		enableLinger,
	})

	u, err := user.Current()
	g.E(err)
	g.E(os.MkdirAll(s.lingerDir, 0o755))
	g.E(os.WriteFile(filepath.Join(s.lingerDir, u.Username), nil, 0o600))

	lines, err = s.Run(ActionStatus)
	g.E(err)
	g.Eq(lines, []string{enabled, stopped})
}

// With no unit installed, Start runs the server as a transient unit, named
// anew each time; with one installed, it starts that, and falls back to a
// transient one when systemd won't.
func TestStartSystemd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})

	g.E(s.Start())
	g.Len(f.calls, 1)
	g.Has(f.calls[0], "systemd-run --user --quiet --collect --unit=tm-server-")
	g.Has(f.calls[0], " -- /opt/tm bin/tm server")

	first := f.calls[0]
	f.calls = nil

	g.E(s.Start())
	g.Neq(f.calls[0], first)

	s.Exe = testExe(t)
	g.E(s.installFile(s.Where(), s.systemdUnit()))

	f.calls = nil

	g.E(s.Start())
	g.Eq(f.calls, []string{"systemctl --user start tm.service"})

	f.answer = func(call string) (string, error) {
		if strings.HasPrefix(call, "systemctl ") {
			return "", errors.New("unit tm.service is masked")
		}

		return "", nil
	}
	f.calls = nil

	g.E(s.Start())
	g.Len(f.calls, 2)
	g.Has(f.calls[1], "systemd-run --user ")
}

// A unit installed from a tm since moved runs a program that is gone: Start
// installs it again, for this tm, which restarts it.
func TestStartSystemdMoved(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	s.Exe = "/gone/tm"
	g.E(s.installFile(s.Where(), s.systemdUnit()))
	g.True(s.programGone())

	s.Exe = testExe(t)

	g.E(s.Start())
	g.Eq(f.calls, []string{
		daemonReload,
		enableUnit,
		restartUnit,
	})

	b, err := os.ReadFile(s.Where())
	g.E(err)
	g.Eq(string(b), s.systemdUnit())
	g.False(s.programGone())
}

// The unit's file names the program it runs, as written, quoting and all.
func TestInstalledExeSystemd(t *testing.T) {
	g := got.T(t)

	s, _ := testService(t, ".tm", []string{testPATH})
	s.Exe = `/opt/a "b" \c $d 100%/tm`

	g.Eq(installedExe(s.systemdUnit()), s.Exe)
	g.Eq(installedExe("[Service]\n"), "")
}

// A shell su started keeps the runtime directory, and session bus, of the user
// who ran su, whose systemd refuses another user: systemctl and systemd-run are
// pointed at the user's own instead. Where tm's environment points there
// already, they keep it.
func TestUserManagerEnv(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{
		testPATH,
		"XDG_RUNTIME_DIR=/run/user/999",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/999/bus",
	})

	own := "XDG_RUNTIME_DIR=" + filepath.Join(s.runtimeBase, strconv.Itoa(s.uid))

	g.E(s.Start())
	g.Has(f.calls[0], "systemd-run --user ")
	g.Eq(f.env, []string{testPATH, own})

	g.E(s.Install())
	g.Eq(f.env, []string{testPATH, own})

	s.environ = []string{testPATH, own}

	g.E(s.Start())
	g.Nil(f.env)
}

// With no systemd running for the user, nothing is asked of it: the service
// isn't written, and status and install say how to start it. Start fails, so
// the server is started without it.
func TestNoUserManager(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	stopManager(t, s)

	advice := "systemd is not running for " + s.userName() + ", who has no login session: su and sudo start none." +
		" To start it, and keep it running from boot, run: " + enableLingerLine(s)

	g.Eq(s.Install().Error(), advice)
	g.Eq(s.Start().Error(), advice)

	_, err := s.Run(ActionInstall)
	g.Eq(err.Error(), advice)
	g.Nil(f.calls)

	_, err = os.Stat(s.Where())
	g.True(os.IsNotExist(err))

	g.E(s.installFile(s.Where(), s.systemdUnit()))

	lines, err := s.Run(ActionStatus)
	g.E(err)
	g.Eq(lines, []string{
		"service  " + s.Where() + " (systemd, not reachable)",
		"server   not running",
		advice,
	})
}

// Where it can ask, install offers to turn lingering on for a user whose
// systemd isn't running, which starts it, and goes on once it has. Asked
// first, nothing runs when the answer is no.
func TestPrepareStartsManager(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	stopManager(t, s)

	asked, answer := askWith(s)

	_, err := s.prepare()
	g.Has(err.Error(), "systemd is not running for ")
	g.Nil(f.calls)
	g.Eq(*asked, []string{
		"systemd is not running for " + s.userName() + ", who has no login session: su and sudo start none.\n" +
			"Turn lingering on for " + s.userName() + ", which starts it, and keeps it running from boot?",
	})

	*answer = true
	f.answer = func(call string) (string, error) {
		if call == quietLinger(s) {
			startManager(t, s)
		}

		return "", nil
	}

	lines, err := s.prepare()
	g.E(err)
	g.Eq(f.calls, []string{quietLinger(s)})
	g.Eq(lines, []string{lingerOn(s.userName())})
}

// With systemd running for the user, install asks whether to turn lingering
// on where it is off, and goes on either way, unless the user stops it there;
// with it on, it asks nothing.
func TestPrepareAsksLinger(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})

	lines, err := s.prepare()
	g.E(err)
	g.Nil(lines)

	asked, answer := askWith(s)

	lines, err = s.prepare()
	g.E(err)
	g.Nil(lines)
	g.Nil(f.calls)
	g.Eq(*asked, []string{
		"Lingering is off for " + s.userName() + ": the tm server runs only from their login to their logout.\n" +
			"Turn it on, so the server starts at boot and keeps running after logout?",
	})

	*answer = true

	lines, err = s.prepare()
	g.E(err)
	g.Eq(f.calls, []string{quietLinger(s)})
	g.Eq(lines, []string{lingerOn(s.userName())})

	// Stopped at the question, nothing is done, and install stops.
	errStopped := errors.New("stopped")
	s.Ask = func(string) (bool, error) { return false, errStopped }
	f.calls = nil

	_, err = s.Run(ActionInstall)
	g.Is(err, errStopped)
	g.Nil(f.calls)

	_, err = os.Stat(s.Where())
	g.True(os.IsNotExist(err))

	stopManager(t, s)

	_, err = s.prepare()
	g.Is(err, errStopped)
	g.Nil(f.calls)

	startManager(t, s)

	asked, _ = askWith(s)

	g.E(os.MkdirAll(s.lingerDir, 0o755))
	g.E(os.WriteFile(filepath.Join(s.lingerDir, s.userName()), nil, 0o600))

	*asked, f.calls = nil, nil

	lines, err = s.prepare()
	g.E(err)
	g.Nil(lines)
	g.Nil(f.calls)
	g.Nil(*asked)
}

// Asked, install doesn't advise on lingering after: the answer was no. Not
// asked, it does.
func TestInstallLingerAdvice(t *testing.T) {
	g := got.T(t)

	s, _ := testService(t, ".tm", []string{testPATH})

	// A server runs already, which install leaves serving.
	g.E(os.MkdirAll(s.Paths.Home, 0o700))

	l, err := lock.Hold(s.Paths.ServerLock())
	g.E(err)

	t.Cleanup(func() { _ = l.Close() })

	lines, err := s.Run(ActionInstall)
	g.E(err)
	g.Has(lines, enableLinger)

	_, _ = askWith(s)

	lines, err = s.Run(ActionInstall)
	g.E(err)
	g.False(slices.Contains(lines, enableLinger))
}

// Where logind refuses the user, tm turns lingering on with sudo; root it
// refuses is said so. A sudo that fails, or a systemd that doesn't start, is
// said so too.
func TestPrepareLingerSudo(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	s.uid = 1<<30 + 7 // no such user: named by uid
	s.Ask = func(string) (bool, error) { return true, nil }

	const sudo = "sudo loginctl enable-linger 1073741831"

	f.answer = func(call string) (string, error) {
		if call == sudo {
			startManager(t, s)

			return "", nil
		}

		return "", errors.New("exit status 1")
	}

	lines, err := s.prepare()
	g.E(err)
	g.Eq(f.calls, []string{quietLinger(s), sudo})
	g.Eq(lines, []string{lingerOn("1073741831")})

	stopManager(t, s)

	f.answer = func(string) (string, error) { return "", errors.New("exit status 1") }

	_, err = s.prepare()
	g.Eq(err.Error(), sudo+": exit status 1. Run it as a user who can use sudo, then install again")

	old := managerStartTimeout
	managerStartTimeout = 100 * time.Millisecond

	t.Cleanup(func() { managerStartTimeout = old })

	f.answer = nil

	_, err = s.prepare()
	g.Eq(err.Error(), "lingering is on for 1073741831, but their systemd did not start in 100ms")

	s.uid = 0
	f.calls = nil
	f.answer = func(string) (string, error) { return "", errors.New("exit status 1") }

	_, err = s.prepare()
	g.Eq(err.Error(), "exit status 1")
	g.Eq(f.calls, []string{quietLinger(s)})
}

// On a Linux that systemd doesn't run, there is no service to have: Start
// fails as on a system with no service manager, so the server is started
// without one, and nothing is run.
func TestNoSystemd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	g.E(os.RemoveAll(s.systemdDir))

	g.Is(s.Start(), ErrUnsupported)
	g.Is(s.Install(), ErrUnsupported)
	g.Nil(f.calls)
}

// another is the service of a user whose lingering is off, but for whom loginctl
// and sudo may turn it on, as another machine has it installed: what each call
// comes to is answer's, or nothing.
type another struct {
	got.G

	*Service

	f        *fakeManager
	enabled  bool
	pid      int
	loginctl error // what logind says to the user
	sudo     error // what sudo says with no password
}

const sudoLinger = "sudo -n loginctl enable-linger "

// errAsks is a command that would have to ask for a password.
var errAsks = errors.New("exit status 1: a password is required")

func newAnother(t *testing.T) *another {
	t.Helper()

	s, f := testService(t, ".tm", []string{testPATH})

	// Not root, whom logind never refuses, but a user there is, as the tests may
	// run as either.
	u, err := user.Lookup("nobody")
	got.T(t).E(err)
	s.uid, err = strconv.Atoi(u.Uid)
	got.T(t).E(err)

	s.Exe = testExe(t)
	startManager(t, s)

	a := &another{G: got.T(t), Service: s, f: f, enabled: true, loginctl: errAsks, sudo: errAsks}
	f.answer = func(call string) (string, error) {
		switch {
		case strings.Contains(call, " is-enabled ") && a.enabled:
			return isEnabled, nil
		case strings.Contains(call, " show "):
			return strconv.Itoa(a.pid), nil
		case call == quietLinger(s):
			return "", a.loginctl
		case call == sudoLinger+s.userName():
			return "", a.sudo
		}

		return "", nil
	}

	return a
}

// installs is what installing with password comes to, and the calls that
// changed something.
func (a *another) installs(password string) (proto.ServiceInstalled, []string) {
	a.Helper()

	a.f.calls = nil
	in, err := a.InstallForAnother(password)
	a.E(err)

	return in, slices.DeleteFunc(a.f.calls, func(call string) bool {
		return strings.Contains(call, " is-enabled ") || strings.Contains(call, " show ")
	})
}

// Asked by another machine, the server installs the unit; one that is out of
// date is restarted, unless it runs this very server: then systemd only reads it
// again, and nothing is stopped.
func TestInstallForAnotherSystemd(t *testing.T) {
	a := newAnother(t)
	a.loginctl = nil // logind lets the user turn lingering on

	state := func() proto.ServiceState {
		st, err := a.StateForAnother()
		a.E(err)

		return st
	}

	quiet := quietLinger(a.Service)
	user := a.userName()

	a.Eq(state(), proto.ServiceState{LingerOff: true})

	in, calls := a.installs("")
	a.Eq(in, proto.ServiceInstalled{StartsAt: proto.AtBoot, User: user})
	a.Eq(calls, []string{quiet, daemonReload, enableUnit, restartUnit})
	a.Eq(state(), proto.ServiceState{Installed: true, LingerOff: true})

	// From another tm: brought up to date.
	a.Exe = testExe(t)
	a.True(state().OutOfDate)

	_, calls = a.installs("")
	a.Eq(calls, []string{quiet, daemonReload, enableUnit, restartUnit})

	// The same, running this process.
	a.pid = os.Getpid()
	a.Exe = testExe(t)

	in, calls = a.installs("")
	a.False(in.Already)
	a.Eq(calls, []string{quiet, daemonReload, enableUnit})
	a.False(state().OutOfDate)

	// Disabled since, running it still.
	a.enabled = false
	a.True(state().OutOfDate)

	_, calls = a.installs("")
	a.Eq(calls, []string{quiet, enableUnit})
}

// Lingering is turned on by whoever may do it without a password: logind, or
// sudo. Where sudo takes one the service is installed without, and says so; with
// the password it is asked again, and what sudo says to a wrong one is handed on.
func TestLingerForAnother(t *testing.T) {
	a := newAnother(t)
	user := a.userName()
	quiet, sudo := quietLinger(a.Service), sudoLinger+user

	a.sudo = nil

	in, calls := a.installs("")
	a.Eq(in, proto.ServiceInstalled{StartsAt: proto.AtBoot, User: user})
	a.Eq(calls[:2], []string{quiet, sudo})

	a.sudo = errAsks

	needs := proto.ServiceInstalled{Already: true, StartsAt: proto.AtLogin, LingerOff: true, User: user, Sudo: true}

	in, calls = a.installs("")
	a.Eq(in, needs)
	a.Eq(calls, []string{quiet, sudo})

	const with = "sudo -k -S loginctl enable-linger "

	answer := a.f.answer
	a.f.answer = func(call string) (string, error) {
		if call != with+user {
			return answer(call)
		}

		if a.f.stdin[len(a.f.stdin)-1] != "se cret\n" {
			return "[sudo] password for bob: \nSorry, try again.\n[sudo] password for bob: \n" +
				"sudo: 1 incorrect password attempt", errors.New("exit status 1")
		}

		return "", nil
	}

	needs.Refused = "1 incorrect password attempt"

	in, calls = a.installs("wrong")
	a.Eq(in, needs)
	a.Eq(calls, []string{with + user})

	in, _ = a.installs("se cret")
	a.Eq(in, proto.ServiceInstalled{StartsAt: proto.AtBoot, User: user})

	// No sudo there: no password would help, and none is asked for.
	a.f.answer = answer
	a.sudo = exec.ErrNotFound

	in, _ = a.installs("")
	a.True(in.LingerOff)
	a.False(in.Sudo)
}

// With no systemd running for the user, the service waits for lingering, which
// starts it: it is installed once that is on.
func TestInstallForAnotherNoManager(t *testing.T) {
	a := newAnother(t)
	stopManager(t, a.Service)

	in, calls := a.installs("")
	a.Has(in.Waits, "systemd is not running for "+a.userName())
	a.True(in.Sudo)
	a.Len(calls, 2)

	_, err := os.Stat(a.Where())
	a.True(os.IsNotExist(err))

	answer := a.f.answer
	a.f.answer = func(call string) (string, error) {
		if strings.HasPrefix(call, "sudo -k -S ") {
			startManager(t, a.Service)
		}

		return answer(call)
	}

	in, _ = a.installs("secret")
	a.Eq(in, proto.ServiceInstalled{StartsAt: proto.AtBoot, User: a.userName()})
	a.False(in.Already)

	// Nor is there a sudo to ask: it fails, saying why.
	stopManager(t, a.Service)

	a.sudo = exec.ErrNotFound

	_, err = a.InstallForAnother("")
	a.Has(err.Error(), "Lingering, which starts it, can't be turned on: exit status 1: a password is required")

	a.E(os.RemoveAll(a.systemdDir))

	_, err = a.StateForAnother()
	a.Is(err, ErrUnsupported)
	_, err = a.InstallForAnother("")
	a.Is(err, ErrUnsupported)
}

// What sudo says is told from the prompt it is on the line of.
func TestSudoSaid(t *testing.T) {
	g := got.T(t)

	g.Eq(sudoSaid("lecture\n[sudo] password for bob: bob is not in the sudoers file.\n"),
		"bob is not in the sudoers file.")
	g.Eq(sudoSaid("[sudo: authenticate] Password: \nsudo: Authentication failed, try again.\n"),
		"Authentication failed, try again.")
	g.Eq(sudoSaid(""), "")
}

// stopManager has no systemd run for the user.
func stopManager(t *testing.T, s *Service) {
	t.Helper()

	got.T(t).E(os.RemoveAll(filepath.Join(s.runtimeBase, strconv.Itoa(s.uid))))
}

// enableLingerLine is the command that turns lingering on for s's user, as
// advice.
func enableLingerLine(s *Service) string {
	line := "loginctl enable-linger " + s.userName()
	if s.uid != 0 {
		line = "sudo " + line
	}

	return line
}

// quietLinger is the call that turns lingering on for s's user, without sudo.
func quietLinger(s *Service) string {
	return "loginctl --no-ask-password enable-linger " + s.userName()
}

// askWith has s ask, recording each question, and answer as told: no, until
// it is told otherwise.
func askWith(s *Service) (asked *[]string, answer *bool) {
	asked, answer = &[]string{}, new(bool)
	s.Ask = func(q string) (bool, error) {
		*asked = append(*asked, q)

		return *answer, nil
	}

	return asked, answer
}
