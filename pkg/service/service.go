// Package service sets tm's server up to start at login under the operating
// system's own service manager — a launchd agent on macOS, a systemd user unit
// on Linux, a Run entry in the registry on Windows — so the namespaces a
// machine shares are back after a reboot without anyone running tm first.
//
// Start has the service manager start the server on demand, the way tm starts
// it when it needs one: the installed service, or a one-off job of the
// manager's own where none is, so the server runs apart from the app tm was
// started in (see the OS's Start).
//
// The service only starts the server. A server it started is like any other:
// stopping the service (or uninstalling it) ends the server without a Bye, the
// way a crash would, so attached terminals reconnect, a new server starts on
// demand, and every session keeps running. `tm server stop` stops a server
// for good, whoever started it.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/lock"
)

// ErrUnsupported is an operating system tm has no service manager for.
var ErrUnsupported = errors.New("tm service: no supported service manager on this system")

// Service is tm's server for one home, as a service started at login.
type Service struct {
	// Name names the service to the OS: "tm" for the default home (~/.tm), and
	// "tm-<hash>" for any other (see config.Paths.HomeHash), so each home can
	// have its own.
	Name string
	// Exe is the tm binary the service runs.
	Exe string
	// Paths is the home whose server the service runs.
	Paths config.Paths
	// Env is what the server is given on top of what the service manager
	// provides, as KEY=VALUE (see pinnedEnv).
	Env []string
	// Ask, when set, puts a question to the user and reports whether they said
	// yes: install asks before it changes anything beyond the service, such as
	// turning lingering on for a Linux user. An error, such as the user
	// stopping it, stops the install. Unset, install says what to do instead.
	Ask func(question string) (bool, error)

	// home is the user's home directory, and configDir the user's config
	// directory: per-user units live under them.
	home, configDir string
	// lingerDir is where systemd-logind marks the users it starts a systemd for
	// at boot, a file each (Linux only).
	lingerDir string
	// environ is the environment the service was described from, which the
	// service manager's commands run with (Linux adjusts it, see userManager).
	environ []string
	// uid is the user the service is for, the effective one: a user's own
	// service manager is the one it reaches.
	uid int
	// runtimeBase holds each user's runtime directory, one named after their
	// uid, and systemdDir is there only when systemd runs the system (Linux
	// only).
	runtimeBase, systemdDir string
	// run runs one of the service manager's commands and returns its output.
	// A nil env runs it with this process's environment.
	run func(env []string, name string, args ...string) (string, error)
	// runWith is run with stdin for the command to read, which is a secret: it is
	// in no error.
	runWith func(stdin, name string, args ...string) (string, error)
	// runTerm runs a command on the user's terminal, which it can ask them
	// things on, as sudo asks for a password.
	runTerm func(name string, args ...string) error
}

// State is what Status finds.
type State struct {
	// Installed is whether the service's file — or registry entry — exists.
	Installed bool
	// Current is whether what is installed is what Install would install now: a
	// service installed from a tm binary since moved, or from another version,
	// isn't.
	Current bool
	// Loaded is whether the service manager has the service: launchd has it
	// loaded, systemd has it enabled. Always Installed on Windows.
	Loaded bool
	// LingerOff is whether systemd runs the service only from the user's login
	// to their logout, as lingering is off for them (`loginctl enable-linger`
	// turns it on). Linux only: always false elsewhere.
	LingerOff bool
	// Unreachable says why the service manager can't be reached, empty when it
	// can: on Linux, a user with no systemd running for them. Linux only.
	Unreachable string
	// PID is the process id of the server the service manager runs, 0 when it
	// runs none (or doesn't track one).
	PID int
	// Running is whether the home has a server running, the service's or not.
	Running bool
}

// New describes the service running home p's server from exe, keeping what it
// needs from environ (see pinnedEnv).
func New(exe string, p config.Paths, environ []string) (*Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	configDir := lookupEnv(environ, "XDG_CONFIG_HOME")
	if configDir == "" {
		configDir = filepath.Join(home, ".config")
	}

	return newService(exe, p, environ, home, configDir)
}

func newService(exe string, p config.Paths, environ []string, home, configDir string) (*Service, error) {
	abs, err := filepath.Abs(p.Home)
	if err != nil {
		return nil, err
	}

	p.Home = abs

	name := "tm"
	isDefault := p.HomeHash() == (config.Paths{Home: filepath.Join(home, ".tm")}).HomeHash()

	if !isDefault {
		name += "-" + p.HomeHash()
	}

	return &Service{
		Name:        name,
		Exe:         exe,
		Paths:       p,
		Env:         pinnedEnv(p, isDefault, environ),
		home:        home,
		configDir:   configDir,
		lingerDir:   "/var/lib/systemd/linger",
		environ:     environ,
		uid:         os.Geteuid(),
		runtimeBase: "/run/user",
		systemdDir:  "/run/systemd/system",
		run:         run,
		runWith:     runWith,
		runTerm:     runTerm,
	}, nil
}

// pinnedEnv is the part of environ the server must keep when a service manager
// starts it: where its home and sockets are, when not the defaults — a server
// must agree on both with the clients that dial it — and the relay list. A
// server is always told where its sockets are (see launch.Env), so one that
// installs the service names the directory tm takes by itself: that isn't kept,
// as a tm run from a shell, which names none, wouldn't. On
// unix, where a service starts with a bare environment, it also keeps the
// PATH, shell and locale, which sessions created from another machine start
// with (a local client passes its own).
func pinnedEnv(p config.Paths, isDefault bool, environ []string) []string {
	var env []string

	if !isDefault {
		env = append(env, config.EnvHome+"="+p.Home)
	}

	if v := lookupEnv(environ, config.EnvRuntime); v != "" {
		if abs, err := filepath.Abs(v); err == nil {
			v = abs
		}

		if v != config.OwnRuntime() {
			env = append(env, config.EnvRuntime+"="+v)
		}
	}

	for _, k := range append([]string{config.EnvDERPMapURL}, keptEnv...) {
		if v := lookupEnv(environ, k); v != "" {
			env = append(env, k+"="+v)
		}
	}

	return env
}

// lookupEnv is key's value in environ, empty when unset.
func lookupEnv(environ []string, key string) string {
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}

	return ""
}

// running reports whether the home has a server running, whoever started it.
func (s *Service) running() bool {
	return lock.Probe(s.Paths.ServerLock()) == lock.Held
}

// installFile writes the service's file, creating its directory and the home
// the server runs in (a service manager won't start a process in a missing
// directory).
func (s *Service) installFile(path, content string) error {
	if err := os.MkdirAll(s.Paths.Home, 0o700); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	return os.WriteFile(path, []byte(content), 0o644) //nolint:gosec // a unit file is read by the service manager
}

// programGone reports whether the installed service runs a program that is no
// longer there: tm was moved, or removed, since it was installed. The service
// manager can't start that, and launchd doesn't say so: it takes a kickstart
// of it and never answers.
func (s *Service) programGone() bool {
	b, err := os.ReadFile(s.Where())
	if err != nil {
		return false
	}

	exe := installedExe(string(b))
	if exe == "" {
		return false
	}

	_, err = os.Stat(exe)

	return errors.Is(err, fs.ErrNotExist)
}

// fileState fills in what a service kept as a file reports: whether it exists,
// and whether it holds content.
func fileState(path, content string) (installed, current bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}

	return true, string(b) == content
}

// runTimeout bounds how long a service manager's command may take. tm waits
// on them before it can reach its server, and launchctl kickstart, for one,
// never returns for an agent whose program is gone.
var runTimeout = 15 * time.Second

// run runs a command, with env as its environment unless that is nil, and
// returns its combined output, trimmed, with the output folded into the error
// when it fails, or when it takes longer than runTimeout, when it is killed.
func run(env []string, name string, args ...string) (string, error) {
	return runInput(env, nil, name, args...)
}

// runWith is run with stdin for the command to read.
func runWith(stdin, name string, args ...string) (string, error) {
	return runInput(nil, strings.NewReader(stdin), name, args...)
}

func runInput(env []string, stdin io.Reader, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env, cmd.Stdin = env, stdin

	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))

	if ctx.Err() != nil {
		return s, fmt.Errorf("%s %s: no answer in %s", name, strings.Join(args, " "), runTimeout)
	}

	if err != nil {
		if s != "" {
			return s, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, s)
		}

		return s, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}

	return s, nil
}

// runTerm runs a command on this process's terminal, for as long as it takes,
// saying first what it runs: what it asks there, as sudo asks for a password,
// doesn't say.
func runTerm(name string, args ...string) error {
	_, _ = fmt.Fprintln(os.Stdout, "Running "+strings.Join(append([]string{name}, args...), " "))

	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	return cmd.Run()
}
