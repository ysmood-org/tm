package app

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/muesli/cancelreader"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/launch"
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
// was found at in PATH when it was run that way — a package manager's link
// keeps working across upgrades, where the file it points at may not.
func serviceExe() (string, error) {
	exe, err := launch.Self()
	if err != nil {
		return "", err
	}

	if filepath.Base(os.Args[0]) != os.Args[0] {
		return exe, nil
	}

	found, err := exec.LookPath(os.Args[0])
	if err != nil {
		return exe, nil //nolint:nilerr // not found in PATH: use the binary itself
	}

	found, err = filepath.Abs(found)
	if err != nil {
		return exe, nil //nolint:nilerr // use the binary itself
	}

	a, errA := os.Stat(found)
	b, errB := os.Stat(exe)

	if errA == nil && errB == nil && os.SameFile(a, b) {
		return found, nil
	}

	return exe, nil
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
