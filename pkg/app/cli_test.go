//go:build unix

package app_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// cliServer is the command for tm's server, and cliExtra an argument no command takes.
const (
	cliServer = "server"
	cliExtra  = "now"
)

// tm says what its commands are, and each command what it takes, without starting a
// server.
func TestHelp(t *testing.T) {
	e := setupTM(t)

	out := e.tmRun("--help")
	for _, sub := range []string{
		"session", "namespace", "copy", "port", cliStatus, "upgrade", "skill", cliServer, "service", "version",
	} {
		e.Has(out, "\n   "+sub+" ")
	}

	e.False(strings.Contains(out, "__worker"))

	e.Has(e.tmRun(cliServer, "--help"), "\n   restart ")
	e.Has(e.tmRun("session", "read", "--help"), "tm session read [options] <session>")
	e.Has(e.tmRun("help", "service"), "uninstall")
	e.Eq(e.tmRun("--version"), e.tmRun("version"))
	e.False(e.serverAnswers())
}

// An argument tm doesn't know is refused with status 2, and a pointer to the help, rather
// than ignored: a mistyped `tm sever stop` must not open the menu.
func TestUnknownArguments(t *testing.T) {
	e := setupTM(t)

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"sever", "stop"}, `tm: unknown command "sever" (see tm --help)`},
		{[]string{cliServer, "--stop"}, `tm server: flag provided but not defined: -stop (see tm server --help)`},
		{[]string{cliServer, "halt"}, `tm server: unknown command "halt" (see tm server --help)`},
		{[]string{cliServer, "stop", cliExtra}, `tm server stop: unknown argument "now" (see tm server stop --help)`},
		{[]string{"service", "start"}, `tm service: unknown command "start" (see tm service --help)`},
	} {
		cmd := exec.Command(e.bin, c.args...)
		cmd.Env = e.env
		out, err := cmd.CombinedOutput()

		var exit *exec.ExitError

		e.Desc("%q: %s", c.args, out).True(errors.As(err, &exit))
		e.Eq(exit.ExitCode(), 2)
		e.Has(string(out), c.says)
	}

	e.False(e.serverAnswers())
}
