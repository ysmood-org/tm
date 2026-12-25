// Command tm is a terminal session manager whose shells can also be used from
// other machines (see `/share-namespace` in its menu). Running it with no
// arguments opens the interactive menu, starting tm's server in the background
// when it isn't running. What a person does in the menu, a script or an agent
// does with the commands that take arguments (see commands.go): `tm session`,
// `tm namespace`, `tm copy`, `tm port`, `tm status`, `tm upgrade`, `tm config`,
// and `tm skill` for the instructions that teach an agent to use them. `tm server run`
// runs the server in the foreground, `tm server stop` stops it and `tm server
// restart` restarts it; `tm service install` has it start at login; `tm
// version` prints its version. The hidden
// __worker subcommand runs one session, __proxy is what a session that forwards
// a port runs in place of a shell, and __access tells a server what its machine
// lets it reach.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"
	"github.com/ysmood-org/tm/pkg/app"
	"github.com/ysmood-org/tm/pkg/server"
	"github.com/ysmood-org/tm/pkg/service"
	"github.com/ysmood-org/tm/pkg/upgrade"
	"github.com/ysmood-org/tm/pkg/worker"
)

// skill is the instructions that teach an agent to use tm's commands (see `tm skill`):
// part of the binary, so that the skill a tm installs describes that tm.
//
//go:embed skills/tm/SKILL.md
var skill string

// exitUsage is the status tm leaves with when its arguments are wrong, as the flag
// package's own.
const exitUsage = 2

func main() {
	cli.VersionPrinter = func(*cli.Command) {
		_, _ = fmt.Fprintln(os.Stdout, upgrade.Describe())
	}

	err := root().Run(context.Background(), os.Args)
	if err == nil {
		return
	}

	fmt.Fprintln(os.Stderr, err)

	if usage := (app.UsageError{}); errors.As(err, &usage) {
		os.Exit(exitUsage)
	}

	if status := (app.StatusError{}); errors.As(err, &status) {
		os.Exit(status.Code)
	}

	os.Exit(1)
}

// usageError is an error in the arguments tm was run with, rather than in what it did.
func usageError(err error) error { return app.UsageError{Err: err} }

// root is the tm command: the menu when run alone, and the subcommands that take arguments.
//
// Build tm with the urfave_cli_no_template tag, as its releases and tests are: cli then
// writes the help itself. Without the tag it renders the help with text/template, and a
// program that can reach a template's Execute keeps every exported method of every type
// it links, the linker no longer knowing which are called: 8 MB more of a release.
func root() *cli.Command {
	return &cli.Command{
		Name:  "tm",
		Usage: "terminal sessions that keep running, and can be used from other machines",
		Description: "Run alone, tm opens its menu: the sessions, and every other command.\n" +
			"The commands here do the same without it, for a script or an agent.\n\n" +
			"Source and docs: https://github.com/ysmood-org/tm",
		Version: upgrade.Describe(),
		Action:  action("", func(*cli.Command) error { return app.Run() }),
		OnUsageError: func(_ context.Context, cmd *cli.Command, err error, _ bool) error {
			return usageError(fmt.Errorf("%s: %w (see %s --help)", cmd.FullName(), err, cmd.FullName()))
		},
		Commands: []*cli.Command{
			sessionCommands(),
			namespaceCommands(),
			copyCommand(),
			portCommands(),
			statusCommand(),
			upgradeCommand(),
			configCommands(),
			skillCommand(skill),
			serverCommand(),
			serviceCommand(),
			{
				Name:  "version",
				Usage: "print tm's version",
				Action: action("version", func(cmd *cli.Command) error {
					cli.ShowVersion(cmd.Root())

					return nil
				}),
			},
			{
				Name:   server.AccessCommand,
				Hidden: true,
				Action: action("access", func(*cli.Command) error {
					if server.ProbeAccess() {
						os.Exit(server.AccessRefused)
					}

					return nil
				}),
			},
			workerCommand("__worker", "worker", app.RunWorker),
			workerCommand(worker.ProxyCommand, "proxy", app.RunProxy),
		},
	}
}

// serverCommand is `tm server [run|start|stop|restart]`. Alone it is run, which is what
// the service a login starts runs, and what a session's worker starts a server with: one
// from a tm older than these subcommands must still get a server out of this binary.
func serverCommand() *cli.Command {
	const label = "server"

	sub := func(name, usage string, mode app.ServerMode) *cli.Command {
		return &cli.Command{
			Name:   name,
			Usage:  usage,
			Action: action(label, func(*cli.Command) error { return app.RunServer(mode) }),
		}
	}

	run := sub("run", "run the server in the foreground", app.ServerRun)

	return &cli.Command{
		Name:  label,
		Usage: "run, start, stop or restart tm's server",
		Description: "tm starts its server when it isn't running, so these are for when it has to be told.\n" +
			"Sessions keep running whatever happens to the server. Alone, it is run.",
		Action: run.Action,
		Commands: []*cli.Command{
			run,
			sub("start", "start the server in the background, unless it is running", app.ServerStart),
			sub("stop", "stop the running server", app.ServerStop),
			sub("restart", "restart the server from this tm binary, e.g. after upgrading it", app.ServerRestart),
		},
	}
}

// serviceCommand is `tm service [install|uninstall|status]`.
func serviceCommand() *cli.Command {
	const (
		label = "service"
		on    = "on"
	)

	run := func(a service.Action) cli.ActionFunc {
		return action(label, func(*cli.Command) error { return app.RunService(string(a), os.Stdout) })
	}

	return &cli.Command{
		Name:  label,
		Usage: "have tm's server start at login",
		Description: "Sets tm's server up to start at login: a launchd agent on macOS, a systemd user\n" +
			"unit on Linux, a Run entry in the registry on Windows. Alone, it is status.",
		Action: run(service.ActionStatus),
		Commands: []*cli.Command{
			{
				Name:  string(service.ActionInstall),
				Usage: "install the service and start the server, here or on other machines",
				Description: "With --on it is installed on other machines in reach instead, which `tm namespace\n" +
					"reach` lists. One whose service is out of date has it brought up to date. Lingering\n" +
					"is turned on, which keeps the server running from boot on Linux: where sudo takes a\n" +
					"password for it, that is asked for on the terminal, for one machine after the other,\n" +
					"and, for one reached through others, whether to connect it here itself first.\n\n" +
					"   tm service install --on '*'\n" +
					"   tm service install --on devbox --on devbox/build",
				Flags: []cli.Flag{
					&cli.StringSliceFlag{
						Name:  on,
						Usage: "a `MACHINE` to install it on, or '*' for every other one in reach; may be given again",
					},
				},
				Action: action(label, func(cmd *cli.Command) error {
					if cmd.IsSet(on) {
						return app.InstallServiceOn(cmd.StringSlice(on))
					}

					return app.RunService(string(service.ActionInstall), os.Stdout)
				}),
			},
			{
				Name:   string(service.ActionUninstall),
				Usage:  "remove the service; sessions keep running",
				Action: run(service.ActionUninstall),
			},
			{
				Name:   string(service.ActionStatus),
				Usage:  "show whether it is installed and the server running",
				Action: run(service.ActionStatus),
			},
		},
	}
}

// workerCommand is a hidden subcommand that works for one session, named by --id: what
// errors call it is label.
func workerCommand(name, label string, run func(id string) error) *cli.Command {
	const id = "id"

	return &cli.Command{
		Name:   name,
		Hidden: true,
		Flags:  []cli.Flag{&cli.StringFlag{Name: id, Usage: "session id"}},
		Action: action(label, func(cmd *cli.Command) error { return run(cmd.String(id)) }),
	}
}

// action is what a command does once its flags are parsed. An argument left over is one
// the command doesn't know, a mistyped subcommand say, and is refused rather than ignored;
// an error from run is reported under label, the command's name for people.
func action(label string, run func(*cli.Command) error) cli.ActionFunc {
	prefix := "tm"
	if label != "" {
		prefix += " " + label
	}

	return func(_ context.Context, cmd *cli.Command) error {
		if cmd.Args().Present() {
			what := "argument"
			// cli gives every command a help subcommand, which doesn't make it one that
			// takes subcommands.
			if slices.ContainsFunc(cmd.Commands, func(c *cli.Command) bool { return c.Name != "help" }) {
				what = "command"
			}

			return usageError(fmt.Errorf("%s: unknown %s %q (see %s --help)",
				cmd.FullName(), what, cmd.Args().First(), cmd.FullName()))
		}

		if err := run(cmd); err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}

		return nil
	}
}

// takes is action for a command with arguments of its own, as its ArgsUsage names them:
// too few or too many are refused with what it takes.
func takes(run func(cmd *cli.Command, args []string) error) cli.ActionFunc {
	return func(_ context.Context, cmd *cli.Command) error {
		args := cmd.Args().Slice()

		if least, most := arity(cmd.ArgsUsage); len(args) < least || (most >= 0 && len(args) > most) {
			return usageError(fmt.Errorf("%s takes %s (see %s --help)", cmd.FullName(), cmd.ArgsUsage, cmd.FullName()))
		}

		if err := run(cmd, args); err != nil {
			return fmt.Errorf("%s: %w", cmd.FullName(), err)
		}

		return nil
	}
}

// arity is how few and how many arguments a command whose usage is usage takes. An
// argument in brackets may be left out, and one that ends in an ellipsis may be many, so
// there is no most: -1.
func arity(usage string) (least, most int) {
	for arg := range strings.FieldsSeq(usage) {
		if !strings.HasPrefix(arg, "[") {
			least++
		}

		if most >= 0 {
			most++
		}

		if strings.Contains(arg, "...") {
			most = -1
		}
	}

	return least, most
}
