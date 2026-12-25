package service

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Manager names the service manager the service is kept by.
func (s *Service) Manager() string { return "systemd" }

// unit is the service's systemd unit name.
func (s *Service) unit() string { return s.Name + ".service" }

// Where is the systemd unit's file.
func (s *Service) Where() string { return filepath.Join(s.configDir, "systemd", "user", s.unit()) }

// systemctl runs systemctl on the user's own service manager.
func (s *Service) systemctl(args ...string) (string, error) {
	env, err := s.userManager()
	if err != nil {
		return "", err
	}

	return s.run(env, "systemctl", append([]string{"--user"}, args...)...)
}

// errNoSystemd is a Linux that systemd doesn't run, such as a container or a
// WSL without it.
var errNoSystemd = fmt.Errorf("%w: systemd is not running", ErrUnsupported)

// noManagerError is a user whose systemd isn't running: they have no login
// session, and lingering is off for them. A shell su or sudo started as them
// is no login session. uid is who tm runs as.
type noManagerError struct {
	user string
	uid  int
}

// because says why the user's systemd isn't running.
func (e *noManagerError) because() string {
	return fmt.Sprintf("systemd is not running for %s, who has no login session: su and sudo start none.", e.user)
}

func (e *noManagerError) Error() string {
	cmd := "loginctl enable-linger " + e.user
	if e.uid != 0 {
		cmd = "sudo " + cmd
	}

	return e.because() + " To start it, and keep it running from boot, run: " + cmd
}

// userManager finds the user's systemd. It returns the environment that
// systemctl --user and systemd-run --user reach it with, nil when tm's own
// does, or an error saying why it can't be reached.
//
// They find it in $XDG_RUNTIME_DIR, which a shell su started keeps from the
// user it was started by (and sudo can drop): systemd there is that user's,
// which refuses another. Whoever runs it, a user's systemd is in their own
// runtime directory, which logind names after their uid.
func (s *Service) userManager() ([]string, error) {
	if _, err := os.Stat(s.systemdDir); err != nil {
		return nil, errNoSystemd
	}

	dir := filepath.Join(s.runtimeBase, strconv.Itoa(s.uid))

	if _, err := os.Stat(filepath.Join(dir, "systemd", "private")); err != nil {
		return nil, &noManagerError{user: s.userName(), uid: s.uid}
	}

	if lookupEnv(s.environ, "XDG_RUNTIME_DIR") == dir {
		return nil, nil
	}

	// The session bus su kept is the other user's too.
	env := slices.DeleteFunc(slices.Clone(s.environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")

		return k == "XDG_RUNTIME_DIR" || k == "DBUS_SESSION_BUS_ADDRESS"
	})

	return append(env, "XDG_RUNTIME_DIR="+dir), nil
}

// userName names the user to loginctl: by name, or by uid when it has none.
func (s *Service) userName() string {
	if u, err := user.LookupId(strconv.Itoa(s.uid)); err == nil {
		return u.Username
	}

	return strconv.Itoa(s.uid)
}

// managerStartTimeout bounds how long prepare waits for the systemd that
// turning lingering on starts.
var managerStartTimeout = 10 * time.Second

// lingerOn is what install says once it turned lingering on for user.
func lingerOn(user string) string {
	return "Lingering is on for " + user + ": the tm server starts at boot, and keeps running after logout."
}

// prepare asks, where lingering is off for the user, whether to turn it on, so
// their systemd, and the service with it, runs from boot to shutdown rather
// than from their login to their logout. Where their systemd doesn't run at
// all, as in a shell su started, the service can't do without it: turning
// lingering on starts it, and prepare waits for that; without a way to ask, or
// when the answer is no, it fails saying how to start it.
func (s *Service) prepare() ([]string, error) {
	_, err := s.userManager()

	nm, none := errors.AsType[*noManagerError](err)

	switch {
	case none:
		return s.startUserManager(nm)
	case err != nil:
		return nil, err
	case s.Ask == nil || s.lingering():
		return nil, nil
	}

	user := s.userName()

	yes, err := s.Ask("Lingering is off for " + user + ": the tm server runs only from their login to their logout.\n" +
		"Turn it on, so the server starts at boot and keeps running after logout?")
	if !yes || err != nil {
		return nil, err
	}

	if err := s.enableLinger(user); err != nil {
		return nil, err
	}

	return []string{lingerOn(user)}, nil
}

// startUserManager asks whether to turn lingering on for the user, whose
// systemd isn't running, as nm says: that starts it, which it waits for.
func (s *Service) startUserManager(nm *noManagerError) ([]string, error) {
	if s.Ask == nil {
		return nil, nm
	}

	yes, err := s.Ask(nm.because() + "\n" +
		"Turn lingering on for " + nm.user + ", which starts it, and keeps it running from boot?")
	if err != nil {
		return nil, err
	}

	if !yes {
		return nil, nm
	}

	if err := s.enableLinger(nm.user); err != nil {
		return nil, err
	}

	if err := s.awaitManager(nm.user); err != nil {
		return nil, err
	}

	return []string{lingerOn(nm.user)}, nil
}

// awaitManager waits for the systemd of user that turning lingering on starts.
func (s *Service) awaitManager(user string) error {
	for deadline := time.Now().Add(managerStartTimeout); ; time.Sleep(50 * time.Millisecond) {
		if _, err := s.userManager(); err == nil {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("lingering is on for %s, but their systemd did not start in %s", user, managerStartTimeout)
		}
	}
}

// supported fails on a Linux that systemd doesn't run.
func (s *Service) supported() error {
	if _, err := s.userManager(); errors.Is(err, ErrUnsupported) {
		return err
	}

	return nil
}

// lingerForAnother turns lingering on where it is off for the user, for
// InstallForAnother, reporting whether it did. Where it couldn't, out says for
// whom, and whether sudo takes a password for it; and where their systemd isn't
// running either, that the service waits for it — or it fails, when no password
// would help.
func (s *Service) lingerForAnother(password string) (out proto.ServiceInstalled, turned bool, err error) {
	_, err = s.userManager()
	nm, down := errors.AsType[*noManagerError](err)

	switch {
	case err != nil && !down:
		return out, false, err
	case !down && s.lingering():
		return out, false, nil
	}

	out.User = s.userName()

	sudo, err := s.enableLingerUnasked(out.User, password)

	switch {
	case err == nil && down:
		return out, true, s.awaitManager(out.User)
	case err == nil:
		return out, true, nil
	case down && !sudo:
		return out, false, fmt.Errorf("%s Lingering, which starts it, can't be turned on: %w", nm.because(), err)
	case down:
		out.Waits = nm.because()
	}

	out.LingerOff, out.Sudo = true, sudo
	if password != "" {
		out.Refused = err.Error()
	}

	return out, false, nil
}

// enableLingerUnasked is enableLinger with no terminal to ask on: by logind's
// leave, or by that of a sudo that takes no password, or, once it is known to
// take one, with password. sudo says that it takes one, or another.
func (s *Service) enableLingerUnasked(user, password string) (sudo bool, err error) {
	if password != "" {
		// -k has sudo take this password and no other, and remember nothing.
		said, err := s.runWith(password+"\n", "sudo", "-k", "-S", "loginctl", "enable-linger", user)
		if err != nil {
			return true, errors.New(cmp.Or(sudoSaid(said), err.Error()))
		}

		return false, nil
	}

	_, err = s.run(nil, "loginctl", "--no-ask-password", "enable-linger", user)
	if err == nil || s.uid == 0 || errors.Is(err, exec.ErrNotFound) {
		return false, err
	}

	_, serr := s.run(nil, "sudo", "-n", "loginctl", "enable-linger", user)

	switch {
	case serr == nil:
		return false, nil
	case errors.Is(serr, exec.ErrNotFound):
		return false, err
	}

	return true, serr
}

// sudoPrompt is what sudo asks for a password with, which what it says next is on
// the line of.
var sudoPrompt = regexp.MustCompile(`^\[sudo[^\]]*\][^:\x{FF1A}]*[:\x{FF1A}] *`)

// sudoSaid is why sudo did nothing: the last line of what it wrote, which comes
// after what it lectures, and its first tries.
func sudoSaid(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := sudoPrompt.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), "")

	return strings.TrimPrefix(last, "sudo: ")
}

// InstallAsks reports whether installing puts a question to the user first,
// given a way to ask (see Ask): whether to turn lingering on, where it is off
// for them.
func (s *Service) InstallAsks() bool {
	_, err := s.userManager()
	if _, none := errors.AsType[*noManagerError](err); none {
		return true
	}

	return err == nil && !s.lingering()
}

// enableLinger turns lingering on for user. logind lets many a user do that
// for themselves, which tm tries first, quietly. Where it refuses, tm runs it
// with sudo, on the terminal, where sudo can ask for a password — unless tm
// runs as root already.
func (s *Service) enableLinger(user string) error {
	_, err := s.run(nil, "loginctl", "--no-ask-password", "enable-linger", user)
	if err == nil || s.uid == 0 {
		return err
	}

	cmd := []string{"sudo", "loginctl", "enable-linger", user}

	if err := s.runTerm(cmd[0], cmd[1:]...); err != nil {
		return fmt.Errorf("%s: %w. Run it as a user who can use sudo, then install again", strings.Join(cmd, " "), err)
	}

	return nil
}

// Install writes the unit, enables it and starts it, which starts the server
// unless one is running already. A unit that changed is restarted, so the
// change takes effect.
func (s *Service) Install() error {
	_, current := fileState(s.Where(), s.systemdUnit())

	if err := s.rewrite(); err != nil {
		return err
	}

	op := "start"
	if !current {
		op = "restart"
	}

	_, err := s.systemctl(op, s.unit())

	return err
}

// rewrite is Install that leaves the server the unit runs running: systemd goes by
// the unit as it is now from the server's next start.
func (s *Service) rewrite() error {
	// Before the unit is written: it is no use to a user with no systemd.
	if _, err := s.userManager(); err != nil {
		return err
	}

	if _, current := fileState(s.Where(), s.systemdUnit()); !current {
		if err := s.installFile(s.Where(), s.systemdUnit()); err != nil {
			return err
		}

		if _, err := s.systemctl("daemon-reload"); err != nil {
			return err
		}
	}

	_, err := s.systemctl("enable", s.unit())

	return err
}

// Start has the user's systemd start the home's server. A process keeps the
// cgroup of the app it was started from however it detaches, and a cgroup can
// be killed whole — by systemd-oomd under memory pressure, say: a server tm
// started itself from a terminal in an app, and every session's worker that
// server started, would go down with the app's. One systemd starts is in a
// cgroup of its own, which the workers inherit.
//
// It starts the unit when one is installed, and otherwise a transient one.
// Each transient unit is named anew: one whose server stopped stays loaded for
// as long as workers it started run in its cgroup, and systemd won't load
// another under its name.
func (s *Service) Start() error {
	env, err := s.userManager()
	if err != nil {
		return err
	}

	if _, err := os.Stat(s.Where()); err == nil {
		// A unit installed from a tm since moved runs a program that is gone: it
		// is installed again, for this tm, which starts the server.
		if s.programGone() {
			return s.Install()
		}

		if _, err := s.systemctl("start", s.unit()); err == nil {
			return nil
		}
	}

	if err := os.MkdirAll(s.Paths.Home, 0o700); err != nil {
		return err
	}

	unit := fmt.Sprintf("%s-%08x.service", s.jobName(), rand.Uint32())

	_, err = s.run(env, "systemd-run", s.systemdRunArgs(unit)...)

	return err
}

// Uninstall disables and stops the unit, which ends the server it runs, and
// removes its file. It reports whether there was anything to remove.
func (s *Service) Uninstall() (bool, error) {
	if _, err := os.Stat(s.Where()); os.IsNotExist(err) {
		return false, nil
	}

	if _, err := s.systemctl("disable", "--now", s.unit()); err != nil {
		return true, err
	}

	if err := os.Remove(s.Where()); err != nil {
		return true, err
	}

	_, err := s.systemctl("daemon-reload")

	return true, err
}

// Status reports what is installed and running.
func (s *Service) Status() (State, error) {
	st := State{Running: s.running(), LingerOff: !s.lingering()}
	st.Installed, st.Current = fileState(s.Where(), s.systemdUnit())

	if _, err := s.userManager(); err != nil {
		st.Unreachable = err.Error()
	}

	if !st.Installed {
		return st, nil
	}

	out, _ := s.systemctl("is-enabled", s.unit())
	st.Loaded = out == "enabled"

	if out, err := s.systemctl("show", "--property=MainPID", "--value", s.unit()); err == nil {
		st.PID, _ = strconv.Atoi(out)
	}

	return st, nil
}

// startsAt says when the service starts the server: when the user's systemd
// starts, at boot where lingering is on for them, else at their login.
func (s *Service) startsAt() string {
	if s.lingering() {
		return proto.AtBoot
	}

	return proto.AtLogin
}

// lingering reports whether the user's systemd runs from boot to shutdown,
// rather than from their login to their logout. Not knowing who the user is,
// it says yes, so tm doesn't advise on, or ask about, what it couldn't check.
func (s *Service) lingering() bool {
	u, err := user.LookupId(strconv.Itoa(s.uid))
	if err != nil {
		return true
	}

	_, err = os.Stat(filepath.Join(s.lingerDir, u.Username))

	return err == nil
}

// installedExe is the tm binary the unit's file runs, "" when it names none:
// its ExecStart's program, as systemdQuote wrote it.
func installedExe(file string) string {
	for line := range strings.Lines(file) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
		if !ok {
			continue
		}

		v, ok = strings.CutSuffix(v, " server")
		if !ok || len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
			return ""
		}

		v = strings.ReplaceAll(v[1:len(v)-1], "$$", "$")
		v = strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(v)

		return strings.ReplaceAll(v, "%%", "%")
	}

	return ""
}
