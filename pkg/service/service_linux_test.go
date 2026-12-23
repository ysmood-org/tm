package service

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/lock"
)

// The systemctl calls these tests expect more than once: after a unit file
// changed, and to have the unit start at login.
const (
	daemonReload = "systemctl --user daemon-reload"
	enableUnit   = "systemctl --user enable tm.service"
)

// Installing writes the unit, enables and starts it; installing it unchanged
// again only makes sure it runs, and a changed unit is restarted.
func TestInstallSystemd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	f.answer = func(call string) (string, error) {
		switch {
		case strings.Contains(call, " is-enabled "):
			return "enabled", nil
		case strings.Contains(call, " show "):
			return "4321", nil
		}

		return "", nil
	}

	g.E(s.Install())
	g.Eq(f.calls, []string{
		daemonReload,
		enableUnit,
		"systemctl --user restart tm.service",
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
			return "enabled", nil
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
		"systemctl --user restart tm.service",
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
