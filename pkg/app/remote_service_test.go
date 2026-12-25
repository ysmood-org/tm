//go:build unix

package app_test

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// managerFake stands in for the commands of the service manager, launchctl or
// systemctl, and for loginctl and sudo, by the name it is run by: it has the
// service loaded once it was told to, and notes what it was asked in the file calls
// next to it. Lingering takes sudo, and that the password "secret".
const managerFake = `#!/bin/sh
dir=$(dirname "$0")
name=$(basename "$0")
echo "$name $*" >> "$dir/calls"
case "$name $1 $2" in
"launchctl print "*) test -e "$dir/loaded" ;;
"launchctl bootstrap "*) touch "$dir/loaded" ;;
"launchctl bootout "*) rm "$dir/loaded" ;;
"systemctl --user is-enabled") test -e "$dir/loaded" && echo enabled ;;
"systemctl --user enable") touch "$dir/loaded" ;;
"loginctl "*|"sudo -n "*) echo refused; exit 1 ;;
"sudo -k -S")
	read -r password
	test "$password" = secret && exit 0
	echo "[sudo] password for me: "
	echo "sudo: 1 incorrect password attempt"
	exit 1 ;;
esac
`

// fakeManager has the servers of e started from now on keep their login service
// in a home directory of the test's, with a service manager that starts nothing:
// the service of the machine the tests run on is left alone. It returns the file
// the service is kept in, and that of what the manager was asked.
func (e *tmEnv) fakeManager(t *testing.T, goos string) (file, calls string) {
	e.Helper()

	if runtime.GOOS != goos {
		t.Skip("for the service manager of " + goos)
	}

	home, bin := t.TempDir(), t.TempDir()
	for _, name := range []string{"launchctl", "systemctl", "loginctl", "sudo"} {
		e.E(os.WriteFile(filepath.Join(bin, name), []byte(managerFake), 0o755))
	}

	e.env = append(e.env, "HOME="+home, "XDG_CONFIG_HOME=", "PATH="+bin+":"+os.Getenv("PATH"))

	name := "tm-" + e.paths.HomeHash()
	file = filepath.Join(home, "Library", "LaunchAgents", "io.github.ysmood."+name+".plist")

	if goos == "linux" {
		file = filepath.Join(home, ".config", "systemd", "user", name+".service")
	}

	return file, filepath.Join(bin, "calls")
}

// /service's remote-install and `tm service install --on` have other machines
// install the login service: w has x, which it connected, do it, and y, which
// only x connected. One that has it is left as it is, but brought up to date when
// it is out of date, and w's is left alone.
func TestRemoteServiceInstall(t *testing.T) {
	x := setupTM(t)
	agentX, _ := x.fakeManager(t, "darwin")
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	agentW, callsW := w.fakeManager(t, "darwin")
	agentY, callsY := y.fakeManager(t, "darwin")

	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x, yard: y})

	x.spawn("xxx")
	x.connects(y)
	w.connects(x)

	const (
		service, install, on = "service", "install", "--on"

		far = xbox + "/" + yard
	)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/service" + keyEnter)
	tm.mustFrom(mark, "remote-install")

	mark = tm.mark()
	tm.write("remote" + keyEnter)
	tm.mustFromRemote(mark, "Install the service on:")
	tm.mustScreen("[x] " + yard)

	// Not on y: it is the second of the two.
	tm.write("\x1b[B ")
	tm.mustScreen("[ ] " + yard)

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "[tm installed the service on ")
	tm.mustScreen("installed the service on 1 machine")

	tm.write(keyCtrlC)
	tm.waitExit()

	x.Has(x.read(agentX), "<string>"+x.bin+"</string>")
	x.Has(x.read(agentX), "<string>"+x.paths.Home+"</string>")
	y.False(y.PathExists(agentY))

	out := w.tmRun(service, install, on, "*")
	w.Has(out, xbox+" @ ")
	w.Has(out, ": installed already: its server starts at login")
	w.Has(out, far+" @ ")
	w.Has(out, ": installed: its server starts at login")
	y.Has(y.read(callsY), "launchctl bootstrap ")
	y.True(y.PathExists(agentY))

	installed := x.read(agentX)
	x.E(os.WriteFile(agentX, []byte(strings.ReplaceAll(installed, x.bin, "/moved/tm")), 0o600))
	w.Has(w.tmRun(service, install, on, xbox), ": installed: its server starts at login")
	x.Eq(x.read(agentX), installed)

	// This machine's is its own to install, and the servers were left running.
	w.False(w.PathExists(agentW))
	w.False(strings.Contains(w.read(callsW), "bootstrap")) // /service asked how it stands
	w.Has(w.tmRun(cliSession, cliList, cliNS, xbox), "xxx")

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{service, install, on, "."}, "plain tm service install installs it on this one"},
		{[]string{service, install, on, "faraway"}, `no machine "faraway" in reach`},
		{[]string{service, install, xbox}, `unknown argument "xbox"`},
	} {
		said, code := w.tmFails(c.args...)
		w.Desc("%q: %s", c.args, said).Eq(code, 2)
		w.Has(said, c.says)
	}
}

// Where the service can't be installed, the machine that asked is told why.
func TestRemoteServiceInstallRefused(t *testing.T) {
	x := setupTM(t)
	agent, _ := x.fakeManager(t, "darwin")
	opt := x.withRelay(t)

	w := x.otherHome()
	w.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x})
	w.connects(x)

	// The directory of the agents can't be made: a file is in its place.
	x.E(os.MkdirAll(filepath.Dir(filepath.Dir(agent)), 0o755))
	x.E(os.WriteFile(filepath.Dir(agent), nil, 0o600))

	said, code := w.tmFails("service", "install", "--on", xbox)
	w.Eq(code, 1)
	w.Has(said, xbox+" @ ")
	w.Has(said, ": not installed: ")
	w.Has(said, "not a directory")
	w.Has(said, "tm service: 1 not installed")
}

// lingersBySudo skips the test unless the user, whom it returns, has a systemd and
// lingering off, which takes the fake sudo then.
func (e *tmEnv) lingersBySudo(t *testing.T) string {
	e.Helper()

	me, err := user.Current()
	e.E(err)

	for _, need := range []string{"/run/systemd/system", "/run/user/" + me.Uid + "/systemd/private"} {
		if !e.PathExists(need) {
			t.Skip("no systemd for the user")
		}
	}

	if me.Uid == "0" || e.PathExists("/var/lib/systemd/linger/"+me.Username) {
		t.Skip("lingering takes no password")
	}

	return me.Username
}

// Where lingering takes a password for sudo, the menu asks for it, and so does the
// command on a terminal, until it is right; it is shown nowhere, and written down
// nowhere. With no terminal, the command says how to turn lingering on instead.
func TestRemoteServiceSudo(t *testing.T) {
	x := setupTM(t)
	unit, calls := x.fakeManager(t, "linux")
	me := x.lingersBySudo(t)

	opt := x.withRelay(t)

	w := x.otherHome()
	w.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x})
	w.connects(x)

	const (
		service, install, on = "service", "install", "--on"

		asks, wrong, boot = "Password of ", "1 incorrect password attempt", "its server starts at boot"
	)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/service" + keyEnter)
	tm.mustFrom(mark, "remote-install")

	mark = tm.mark()
	tm.write("remote" + keyEnter)
	tm.mustFromRemote(mark, "Install the service on:")
	tm.mustScreen("not installed")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, asks)
	tm.mustScreen("for sudo on " + xbox)

	tm.write("mistaken" + keyEnter)
	tm.mustScreen(wrong)

	tm.write("secret")
	tm.mustScreen("******")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "[tm installed the service on ")
	tm.mustWrapped(boot)

	tm.write(keyCtrlC)
	tm.waitExit()

	x.Has(x.read(unit), "ExecStart=")

	// It is installed now, and the fake forgot that lingering is on.
	out := w.tmRun(service, install, on, xbox)
	w.Has(out, ": installed already: its server starts at login, and stops at logout: ")
	w.Has(out, "run sudo loginctl enable-linger "+me+" there")

	cmd := w.startCmd(w.bin, service, install, on, xbox)
	cmd.must(asks)

	mark = cmd.mark()
	cmd.write("mistaken" + keyEnter)
	cmd.mustFrom(mark, wrong)
	cmd.mustFrom(mark, asks)
	cmd.write("secret" + keyEnter)
	cmd.must(boot)
	cmd.waitExit()

	for _, shown := range []string{
		tm.out.String(), cmd.out.String(), x.read(calls), x.read(x.paths.ServerLog()), w.read(w.paths.ServerLog()),
	} {
		x.False(strings.Contains(shown, "secret"))
		x.False(strings.Contains(shown, "mistaken"))
	}
}

// A machine reached through another, which would read its password, is connected
// here itself first, once the user says so: w has y, which x connected, install the
// service, in the menu and with the command.
func TestRemoteServiceSudoFar(t *testing.T) {
	x := setupTM(t)
	_, callsX := x.fakeManager(t, "linux")
	me := x.lingersBySudo(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	unit, _ := y.fakeManager(t, "linux")

	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x, yard: y})

	x.connects(y)
	w.connects(x)

	const (
		service, install, on = "service", "install", "--on"

		far, boot = xbox + "/" + yard, "its server starts at boot"
	)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/service" + keyEnter)
	tm.mustFrom(mark, "remote-install")

	mark = tm.mark()
	tm.write("remote" + keyEnter)
	tm.mustFromRemote(mark, "Install the service on:")
	tm.write(" ") // not on x
	tm.mustScreen("[ ] " + xbox)

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, " here first?")
	w.False(w.has(yard))

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "Password of "+me)
	w.True(w.has(yard))

	mark = tm.mark()
	tm.write("secret" + keyEnter)
	tm.mustFromRemote(mark, "[tm installed the service on ")
	tm.mustWrapped(boot)

	tm.write(keyCtrlC)
	tm.waitExit()

	y.Has(y.read(unit), "ExecStart=")

	// The command, first told not to connect it, then to.
	w.tmRun(cliNamespace, "drop", yard)
	w.False(w.has(yard))

	cmd := w.startCmd(w.bin, service, install, on, far)
	cmd.must("leave it connected? [y/N]")
	cmd.write(keyEnter)
	cmd.mustWrapped("run sudo loginctl enable-linger " + me + " there")
	cmd.waitExit()
	w.False(w.has(yard))

	cmd = w.startCmd(w.bin, service, install, on, far)
	cmd.must("leave it connected? [y/N]")
	cmd.write("y" + keyEnter)
	cmd.must("Password of " + me)
	cmd.write("secret" + keyEnter)
	cmd.must(boot)
	cmd.waitExit()
	w.True(w.has(yard))

	// x, in between, was asked how its service stands, which took no command, and
	// nothing else.
	x.False(x.PathExists(callsX))
}
