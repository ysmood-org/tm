package service

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// Installing writes the agent and loads it; installing it unchanged again
// leaves the running server alone, and a changed agent is reloaded.
func TestInstallLaunchd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	loaded := false
	f.answer = func(call string) (string, error) {
		switch {
		case strings.HasPrefix(call, "launchctl print"):
			if loaded {
				return "\tstate = running\n\tpid = 4321\n", nil
			}

			return "", errors.New("not found")
		case strings.HasPrefix(call, "launchctl bootstrap"):
			loaded = true
		case strings.HasPrefix(call, "launchctl bootout"):
			loaded = false
		}

		return "", nil
	}

	g.E(s.Install())
	g.Eq(f.calls[len(f.calls)-1], "launchctl bootstrap "+domain()+" "+s.Where())

	b, err := os.ReadFile(s.Where())
	g.E(err)
	g.Eq(string(b), s.launchdPlist())

	st, err := s.Status()
	g.E(err)
	g.Eq(st, State{Installed: true, Current: true, Loaded: true, PID: 4321})

	// Unchanged and loaded: launchd isn't touched, beyond asking. The fake
	// server isn't running, so launchd is asked to start it.
	f.calls = nil

	g.E(s.Install())
	g.Eq(f.calls, []string{"launchctl print " + s.target(), "launchctl kickstart " + s.target()})

	// Changed: reloaded.
	s.Exe = "/usr/local/bin/tm"
	f.calls = nil

	g.E(s.Install())
	g.Eq(f.calls[1:], []string{"launchctl bootout " + s.target(), "launchctl bootstrap " + domain() + " " + s.Where()})

	removed, err := s.Uninstall()
	g.E(err)
	g.True(removed)
	g.False(loaded)

	_, err = os.Stat(s.Where())
	g.True(os.IsNotExist(err))

	removed, err = s.Uninstall()
	g.E(err)
	g.False(removed)
}

// With no agent installed, Start loads a job of its own from the home, which
// starts the server; asked again it only kickstarts the job, leaves it alone
// while its server runs, and reloads it once its file would change. With an
// agent installed, it kickstarts the agent.
func TestStartLaunchd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	loaded, running := false, false
	f.answer = func(call string) (string, error) {
		switch {
		case call == "launchctl print "+s.jobTarget():
			if !loaded {
				return "", errors.New("not found")
			}

			if running {
				return "\tstate = running\n\tpid = 4321\n", nil
			}

			return "\tstate = not running\n", nil
		case strings.HasPrefix(call, "launchctl bootstrap"):
			loaded = true
		case strings.HasPrefix(call, "launchctl bootout"):
			loaded = false
		}

		return "", nil
	}

	printJob := "launchctl print " + s.jobTarget()
	bootstrapJob := "launchctl bootstrap " + domain() + " " + s.jobFile()

	g.E(s.Start())
	g.Eq(f.calls, []string{printJob, bootstrapJob})

	b, err := os.ReadFile(s.jobFile())
	g.E(err)
	g.Eq(string(b), s.jobPlist())

	f.calls = nil

	g.E(s.Start())
	g.Eq(f.calls, []string{printJob, "launchctl kickstart " + s.jobTarget()})

	running = true
	f.calls = nil

	g.E(s.Start())
	g.Eq(f.calls, []string{printJob})

	running = false
	s.Exe = "/usr/local/bin/tm"
	f.calls = nil

	g.E(s.Start())
	g.Eq(f.calls, []string{printJob, "launchctl bootout " + s.jobTarget(), bootstrapJob})

	s.Exe = testExe(t)
	g.E(s.installFile(s.Where(), s.launchdPlist()))

	f.calls = nil

	g.E(s.Start())
	g.Eq(f.calls, []string{"launchctl kickstart " + s.target()})
}

// An agent installed from a tm since moved runs a program that is gone, which
// launchd can't start and a kickstart of never answers: Start installs it
// again, for this tm, instead.
func TestStartLaunchdMoved(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	s.Exe = "/gone/tm"
	g.E(s.installFile(s.Where(), s.launchdPlist()))
	g.True(s.programGone())

	f.answer = func(call string) (string, error) {
		if strings.HasPrefix(call, "launchctl kickstart") {
			return "", errors.New("a kickstart of a gone program never answers")
		}

		return "", nil
	}

	s.Exe = testExe(t)

	g.E(s.Start())
	g.Eq(f.calls, []string{
		"launchctl print " + s.target(),
		"launchctl bootout " + s.target(),
		"launchctl bootstrap " + domain() + " " + s.Where(),
	})

	b, err := os.ReadFile(s.Where())
	g.E(err)
	g.Eq(string(b), s.launchdPlist())
	g.False(s.programGone())
}

// The agent's file names the program it runs, as written, & and all.
func TestInstalledExeLaunchd(t *testing.T) {
	g := got.T(t)

	s, _ := testService(t, ".tm", []string{testPATH})
	s.Exe = "/Apps/R&D <x>/tm"

	g.Eq(installedExe(s.launchdPlist()), s.Exe)
	g.Eq(installedExe("<plist/>"), "")
}

// Where launchd won't take the job — a user logged in over ssh alone has no
// GUI domain — Start fails at once, for tm to start the server itself.
func TestStartLaunchdRefused(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	f.answer = func(string) (string, error) { return "", errors.New("125: Domain does not support specified action") }

	g.Err(s.Start())
	g.Eq(f.calls, []string{
		"launchctl print " + s.jobTarget(),
		"launchctl bootstrap " + domain() + " " + s.jobFile(),
	})
}

// Asked by another machine, the server installs the agent, whose own server
// leaves at once as this one holds the home. One that is out of date is loaded
// again, unless it runs this very server: then only its file is written, which
// launchd reads at the next login, and nothing is stopped.
func TestInstallForAnotherLaunchd(t *testing.T) {
	g := got.T(t)

	s, f := testService(t, ".tm", []string{testPATH})
	s.Exe = testExe(t)

	pid := 0 // that launchd says the agent runs, once it is loaded
	loaded := false
	f.answer = func(call string) (string, error) {
		switch {
		case strings.HasPrefix(call, "launchctl print") && !loaded:
			return "", errors.New("not found")
		case strings.HasPrefix(call, "launchctl print") && pid > 0:
			return "\tpid = " + strconv.Itoa(pid) + "\n", nil
		case strings.HasPrefix(call, "launchctl bootstrap"):
			loaded = true
		case strings.HasPrefix(call, "launchctl bootout"):
			loaded = false
		}

		return "", nil
	}

	state := func() proto.ServiceState {
		st, err := s.StateForAnother()
		g.E(err)

		return st
	}
	install := func() proto.ServiceInstalled {
		f.calls = nil
		in, err := s.InstallForAnother("")
		g.E(err)

		return in
	}
	touched := func() bool {
		return slices.ContainsFunc(f.calls, func(call string) bool { return !strings.HasPrefix(call, "launchctl print") })
	}

	installed := proto.ServiceInstalled{StartsAt: proto.AtLogin}

	g.Eq(state(), proto.ServiceState{})
	g.Eq(install(), installed)
	g.True(loaded)
	g.Eq(state(), proto.ServiceState{Installed: true})

	g.Eq(install(), proto.ServiceInstalled{Already: true, StartsAt: proto.AtLogin})
	g.False(touched())

	// From another tm, and running nothing: it is loaded again.
	s.Exe = testExe(t)

	g.Eq(state(), proto.ServiceState{Installed: true, OutOfDate: true})
	g.Eq(install(), installed)
	g.Has(f.calls, "launchctl bootout "+s.target())
	g.True(loaded)
	g.Eq(state(), proto.ServiceState{Installed: true})

	// The same, and running this process.
	pid = os.Getpid()
	s.Exe = testExe(t)

	g.True(state().OutOfDate)
	g.Eq(install(), installed)
	g.False(touched())
	g.Eq(state(), proto.ServiceState{Installed: true})

	// A service for a tm that is gone would start nothing.
	g.E(os.Remove(s.Exe))

	_, err := s.InstallForAnother("")
	g.Has(err.Error(), "the tm its server was started from is gone")

	// What launchd says goes back to the machine that asked.
	s.Exe = testExe(t)
	f.answer = func(string) (string, error) { return "", errors.New("125: Domain does not support specified action") }

	_, err = s.InstallForAnother("")
	g.Has(err.Error(), "Domain does not support")
}
