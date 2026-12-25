package app

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/muesli/cancelreader"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/launch"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/service"
	"github.com/ysmood-org/tm/pkg/tui"
	"github.com/ysmood-org/tm/pkg/upgrade"
	"golang.org/x/term"
)

// RunService is the entrypoint for `tm service [install|uninstall|status]`,
// which sets this home's server up to start at login (see package service).
func RunService(action string, out io.Writer) error {
	svc, err := newService()
	if err != nil {
		return err
	}

	if action == "" {
		action = string(service.ActionStatus)
	}

	if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		svc.Ask = func(question string) (bool, error) {
			_, _ = fmt.Fprint(out, question+" [y/N] ")

			return yes(readLine(os.Stdin)), nil
		}
	}

	lines, err := svc.Run(service.Action(action))
	for _, l := range lines {
		_, _ = fmt.Fprintln(out, l)
	}

	return err
}

// InstallServiceOn is `tm service install --on`: it has the machines in reach that
// on names, as `tm namespace reach` does, install the service, or bring it up to
// date, as the remote-install of /service does. "*" is every one but this. On a
// terminal it then asks for the passwords their sudo takes to turn lingering on,
// one after the other. How it went is said for each.
func InstallServiceOn(on []string) error {
	return command(func(c *client.Client) error {
		r, err := client.Walk(c)
		if err != nil {
			return err
		}

		machines, err := otherMachines(r, r.Machines[0], on,
			usagef("--on names other machines: plain tm service install installs it on this one"))
		if err != nil {
			return err
		}

		answers := make([]proto.ServiceInstalled, len(machines))

		each(len(machines), func(i int) {
			if mc := &machines[i]; mc.err == nil {
				answers[i], mc.err = c.InstallService(mc.Via, "")
			}
		})

		if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
			askPasswords(c, r, machines, answers)
		}

		said := make([]string, len(machines))

		for i, in := range answers {
			if mc := &machines[i]; mc.err == nil {
				said[i], mc.err = client.DescribeService(in, mc.Via)

				if in.Already {
					said[i] = "installed already: " + said[i]
				} else {
					said[i] = "installed: " + said[i]
				}
			}
		}

		return tellMachines(machines, said, "not installed")
	})
}

// passwordTries is how often a machine's password is asked for, as sudo does.
const passwordTries = 3

// askPasswords asks, for each of machines whose sudo takes a password to turn
// lingering on, as its answer says, for that password, and has it try again. One
// reached through others, which r found, is connected here itself first, if the
// user says so: the others would read it. Enter alone goes on without a password,
// and Ctrl-C without any more.
func askPasswords(c *client.Client, r *client.Reach, machines []machine, answers []proto.ServiceInstalled) {
	for i := range machines {
		mc := &machines[i]

		if mc.err != nil || !answers[i].Sudo {
			continue
		}

		if client.Far(mc.Via) {
			connected, stopped := connectFar(c, r, mc, &answers[i])
			if stopped {
				return
			}

			if !connected {
				continue
			}
		}

		if stopped := askPassword(c, mc, &answers[i]); stopped {
			return
		}
	}
}

// connectFar has this machine connect the namespace of mc itself, as `tm namespace
// pass --to .` does, if the user says so.
func connectFar(
	c *client.Client, r *client.Reach, mc *machine, in *proto.ServiceInstalled,
) (connected, stopped bool) {
	answer, stopped := askLine("sudo on "+mc.Label+" takes a password, which the machines on the way to it would read.\n"+
		"Connect it here first, and leave it connected? [y/N] ", false)
	if stopped || !yes(answer) {
		return false, stopped
	}

	p, _, ok := r.PassHere(mc.Via)
	err := errors.New("it is no longer in reach")

	if ok {
		_, err = c.PassNamespace(p)
	}

	if err != nil {
		*in, mc.err = client.WithPassword(*in, proto.ServiceInstalled{}, err)

		return false, false
	}

	mc.Via = []string{p.ID}

	return true, false
}

// askPassword asks for the password of mc, which is connected here itself, until
// its sudo takes it, or passwordTries times.
func askPassword(c *client.Client, mc *machine, in *proto.ServiceInstalled) (stopped bool) {
	for range passwordTries {
		password, stopped := askLine("Password of "+in.User+" for sudo on "+mc.Label+
			", to turn lingering on (Enter to go on without): ", true)
		if stopped || password == "" {
			return stopped
		}

		then, err := c.InstallService(mc.Via, password)
		if err == nil && then.Refused != "" {
			_, _ = fmt.Fprintln(os.Stderr, then.Refused)

			continue
		}

		*in, mc.err = client.WithPassword(*in, then, err)

		return false
	}

	return false
}

// askLine asks for a line typed at the terminal, which isn't shown when hidden.
// stopped reports that Ctrl-C was pressed instead: what still reads the terminal
// then takes what is typed next, so it is for one who is about to leave.
func askLine(question string, hidden bool) (line string, stopped bool) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)

	defer signal.Stop(sig)

	fd := int(os.Stdin.Fd())
	was, _ := term.GetState(fd)

	_, _ = fmt.Fprint(os.Stderr, question)

	typed := make(chan string, 1)

	go func() {
		if !hidden {
			typed <- readLine(os.Stdin)

			return
		}

		b, _ := term.ReadPassword(fd)
		_, _ = fmt.Fprintln(os.Stderr) // the one typed wasn't shown either

		typed <- string(b)
	}()

	select {
	case line := <-typed:
		return line, false
	case <-sig:
		if was != nil {
			_ = term.Restore(fd, was)
		}

		_, _ = fmt.Fprintln(os.Stderr)

		return "", true
	}
}

// yes reports whether answer, to a question asked with [y/N], is yes.
func yes(answer string) bool {
	answer = strings.ToLower(answer)

	return answer == "y" || answer == "yes"
}

// The alternate screen: entered blank, with the cursor home, and left for the
// screen as it was.
const (
	enterAltScreen = "\x1b[?1049h\x1b[H\x1b[2J"
	leaveAltScreen = "\x1b[?1049l"
)

// installService is the menu's /service install where installing asks the user
// something first (see tui.ActionServiceInstall): `tm service install`, on the
// terminal, with the menu out of the way. Ctrl-C at its question stops it,
// rather than tm. At the top level, what it says stays in the scrollback, above the menu
// that reopens. Over session over, it runs on the alternate screen, which
// leaves the session's screen as it was, and waits for Enter; the status it
// returns, for the menu's header, says how it went.
func installService(over string) (status string) {
	svc, err := newService()
	if err != nil {
		return "service install: " + err.Error()
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)

	defer signal.Stop(sig)

	svc.Ask = func(question string) (bool, error) {
		_, _ = fmt.Fprint(os.Stdout, question+" [y/N] ")

		answer, ok := answerLine(sig)
		if !ok {
			return false, errInstallStopped
		}

		return yes(answer), nil
	}

	if over != "" {
		_, _ = os.Stdout.WriteString(enterAltScreen)
	}

	lines, err := svc.Run(service.ActionInstall)
	for _, l := range lines {
		_, _ = fmt.Fprintln(os.Stdout, l)
	}

	if err != nil {
		_, _ = fmt.Fprintln(os.Stdout, "tm service:", err)
	}

	if over == "" {
		return ""
	}

	_, _ = os.Stdout.WriteString("\nPress Enter to go back. ")
	_, _ = answerLine(sig)
	_, _ = os.Stdout.WriteString(leaveAltScreen)

	switch {
	case err != nil:
		return "service install: " + err.Error()
	case len(lines) > 0:
		return lines[len(lines)-1]
	}

	return ""
}

// errInstallStopped is an install the user stopped with Ctrl-C.
var errInstallStopped = errors.New("stopped")

// answerLine reads a line typed at the terminal; ok is false when Ctrl-C, which
// sig gets, ended it instead. One pressed before it began, at sudo's password
// prompt say, doesn't count.
func answerLine(sig <-chan os.Signal) (line string, ok bool) {
	for len(sig) > 0 {
		<-sig
	}

	// Cancelable, so Ctrl-C leaves no read behind to take a key meant for the
	// menu.
	r, err := cancelreader.NewReader(os.Stdin)
	if err != nil {
		return readLine(os.Stdin), true
	}

	defer func() { _ = r.Close() }()

	typed := make(chan string, 1)

	go func() { typed <- readLine(r) }()

	select {
	case line := <-typed:
		return line, true
	case <-sig:
		r.Cancel()
		<-typed

		_, _ = os.Stdout.WriteString("\n")

		return "", false
	}
}

// newService is this home's login service, running this tm binary.
func newService() (*service.Service, error) {
	p, err := config.New()
	if err != nil {
		return nil, err
	}

	exe, err := serviceExe()
	if err != nil {
		return nil, err
	}

	return service.New(exe, p, os.Environ())
}

// serviceExe is the tm binary a service should run: this one, by the path it
// was found at in PATH when it was run that way (see launch.Linked).
func serviceExe() (string, error) {
	exe, err := launch.Self()
	if err != nil {
		return "", err
	}

	if filepath.Base(os.Args[0]) != os.Args[0] {
		return exe, nil
	}

	return launch.Linked(os.Args[0], exe), nil
}

// newUpgrader is what /self-upgrade installs the latest release with: over the
// binary this tm runs from.
func newUpgrader() tui.Upgrader {
	exe, err := launch.Self()
	if err != nil {
		return nil
	}

	return &upgrade.Upgrader{Exe: exe, Current: upgrade.Current()}
}

// startDetached is `tm server start`: it starts this home's server in the
// background, unless one answers already, and returns once it does.
func startDetached(p config.Paths) error {
	if err := p.CheckRuntime(); err != nil {
		return err
	}

	exe, err := launch.Self()
	if err != nil {
		return err
	}

	c, err := client.Connect(Dialer(p, exe))
	if err != nil {
		return err
	}

	err = c.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}

	return err
}
