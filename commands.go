package main

import (
	"errors"
	"strings"
	"time"

	"github.com/urfave/cli/v3"
	"github.com/ysmood-org/tm/pkg/app"
)

// This file declares the commands that do, without the menu, what a person does in it:
// for a script, or an agent. What each does is in pkg/app.

// Flags the commands share.
const (
	flagNamespace = "namespace"
	flagJSON      = "json"
	flagTimeout   = "timeout"
	flagRemote    = "remote"
)

// cmdList is the command of a group that lists what the group is about, which is also
// what the group does alone.
const cmdList = "list"

// How a command's usage names the session, and the namespace, it takes.
const (
	argSession   = "<session>"
	argNamespace = "<namespace>"
)

// namespaceFlag is -n: the namespace a command is about.
func namespaceFlag(usage string) cli.Flag {
	return &cli.StringFlag{Name: flagNamespace, Aliases: []string{"n"}, Usage: usage}
}

// inNamespace is -n for a command that takes a session: where to look for it.
func inNamespace() cli.Flag {
	return namespaceFlag("look for the session in this `NAMESPACE`: a name, or the start of an id")
}

// jsonFlag is --json, for a command that lists.
func jsonFlag() cli.Flag {
	return &cli.BoolFlag{Name: flagJSON, Usage: "write the list as JSON"}
}

// sessionCommands is `tm session ...`.
func sessionCommands() *cli.Command {
	return &cli.Command{
		Name:  "session",
		Usage: "list, start, type into, read and end sessions",
		Description: "A <session> is named by its id, the start of its id (4 characters or more), or its\n" +
			"name; where two have the same name, by the label a list shows: \"api (3f2a)\".\n" +
			"It is looked for in this machine's namespaces and those connected right now, or in\n" +
			"the one -n names. Alone, it is list.",
		Action: action("session", sessionList),
		Commands: []*cli.Command{
			{
				Name:   cmdList,
				Usage:  "list the sessions",
				Flags:  []cli.Flag{listNamespace(), jsonFlag()},
				Action: action("session list", sessionList),
			},
			sessionNew(),
			{
				Name:      "attach",
				Usage:     "open tm on a session; the menu key opens the menu as ever",
				ArgsUsage: argSession,
				Flags:     []cli.Flag{inNamespace()},
				Action: takes(func(cmd *cli.Command, args []string) error {
					return app.SessionAttach(cmd.String(flagNamespace), args[0])
				}),
			},
			sessionSend(),
			sessionKey(),
			sessionWait(),
			sessionRead(),
			{
				Name:      "rename",
				Usage:     "rename a session",
				ArgsUsage: argSession + " <name>",
				Flags:     []cli.Flag{inNamespace()},
				Action: takes(func(cmd *cli.Command, args []string) error {
					return app.SessionRename(cmd.String(flagNamespace), args[0], args[1])
				}),
			},
			sessionInspect(),
			{
				Name:      "clear",
				Usage:     "wipe a session's history; it keeps running",
				ArgsUsage: argSession,
				Flags:     []cli.Flag{inNamespace()},
				Action: takes(func(cmd *cli.Command, args []string) error {
					return app.SessionClear(cmd.String(flagNamespace), args[0])
				}),
			},
			{
				Name:      "kill",
				Usage:     "end a session and delete it",
				ArgsUsage: argSession,
				Flags:     []cli.Flag{inNamespace()},
				Action: takes(func(cmd *cli.Command, args []string) error {
					return app.SessionKill(cmd.String(flagNamespace), args[0])
				}),
			},
		},
	}
}

// listNamespace is -n for a list of sessions.
func listNamespace() cli.Flag {
	return namespaceFlag("list the sessions of this `NAMESPACE`: a name, the start of an id, or '*' for every one")
}

func sessionList(cmd *cli.Command) error {
	return app.SessionList(cmd.String(flagNamespace), cmd.Bool(flagJSON))
}

// sessionNew is `tm session new`.
func sessionNew() *cli.Command {
	const name, cwd = "name", "cwd"

	return &cli.Command{
		Name:  "new",
		Usage: "start a session and print its id",
		Description: "The session starts as the menu's /new-session starts one: in the directory tm is run\n" +
			"in, with its environment and shell. With no -n it lands in the namespace the menu\n" +
			"would open in: $TM_NAMESPACE, which a session's shell has, else the one last used.\n" +
			"In a namespace of another machine, DIR is a directory there, from its home directory\n" +
			"unless it starts at the root.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: name, Usage: "the session's `NAME`; tm proposes one from the directory otherwise"},
			&cli.StringFlag{Name: cwd, Usage: "start its shell in `DIR` instead"},
			namespaceFlag("start it in this `NAMESPACE`: a name, or the start of an id"),
		},
		Action: action("session new", func(cmd *cli.Command) error {
			return app.SessionNew(app.NewSession{NS: cmd.String(flagNamespace), Name: cmd.String(name), Cwd: cmd.String(cwd)})
		}),
	}
}

// jsonItFlag is --json for a command that prints one thing.
func jsonItFlag() cli.Flag { return &cli.BoolFlag{Name: flagJSON, Usage: "write it as JSON"} }

// sessionInspect is `tm session inspect`.
func sessionInspect() *cli.Command {
	return &cli.Command{
		Name:      "inspect",
		Usage:     "show how a session is doing: its state, shell, directory, processes and disk use",
		ArgsUsage: argSession,
		Flags:     []cli.Flag{inNamespace(), jsonItFlag()},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.SessionInspect(cmd.String(flagNamespace), args[0], cmd.Bool(flagJSON))
		}),
	}
}

// sessionRead is `tm session read`.
func sessionRead() *cli.Command {
	const lines, color, screen = "lines", "color", "screen"

	return &cli.Command{
		Name:      "read",
		Usage:     "print a session's history: what scrolled off its screen, then the screen",
		ArgsUsage: argSession,
		Flags: []cli.Flag{
			&cli.IntFlag{Name: lines, Value: 200, Usage: "print the last `N` lines; 0 for all of them"}, //nolint:mnd
			&cli.BoolFlag{Name: color, Usage: "keep the colors and links"},
			&cli.BoolFlag{
				Name:  screen,
				Usage: "print only what its screen shows now: a full-screen app's screen, when it is in one",
			},
			inNamespace(),
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.SessionRead(cmd.String(flagNamespace), args[0],
				app.ReadSession{Lines: cmd.Int(lines), Color: cmd.Bool(color), Screen: cmd.Bool(screen)})
		}),
	}
}

// namespaceCommands is `tm namespace ...`.
func namespaceCommands() *cli.Command {
	list := func(cmd *cli.Command) error { return app.NamespaceList(cmd.Bool(flagJSON)) }

	return &cli.Command{
		Name:  "namespace",
		Usage: "list, make, share, connect and drop namespaces",
		Description: "A <namespace> is named by its name, or the start of its id. Sessions are started in\n" +
			"one with `tm session new -n`. Alone, it is list.",
		Action: action("namespace", list),
		Commands: []*cli.Command{
			{
				Name:   cmdList,
				Usage:  "list the namespaces, this machine's and those connected from others",
				Flags:  []cli.Flag{jsonFlag()},
				Action: action("namespace list", list),
			},
			{
				Name:      "new",
				Usage:     "make a namespace and print its id",
				ArgsUsage: "<name>",
				Action:    takes(func(_ *cli.Command, args []string) error { return app.NamespaceNew(args[0]) }),
			},
			{
				Name:      "rename",
				Usage:     "rename a namespace; its sessions stay",
				ArgsUsage: argNamespace + " <name>",
				Action: takes(func(_ *cli.Command, args []string) error {
					return app.NamespaceRename(args[0], args[1])
				}),
			},
			namespaceInspect(),
			namespacePing(),
			namespaceShare(),
			namespaceMachines(),
			namespaceRemove(),
			namespaceUnshare(),
			namespaceConnect(),
			{
				Name:  "reach",
				Usage: "list the machines in reach, and what each has connected",
				Description: "The machines of the namespaces this one has connected, of those they have, and so\n" +
					"on: what there is to pass, and to whom. A machine is named by the namespaces it is\n" +
					"reached through, as in devbox/build; this one is \".\".",
				Flags:  []cli.Flag{jsonFlag()},
				Action: action("namespace reach", func(cmd *cli.Command) error { return app.NamespaceReach(cmd.Bool(flagJSON)) }),
			},
			namespacePass(),
			{
				Name:  "drop",
				Usage: "drop a namespace; no session ends",
				Description: "The sessions of a namespace of this machine move, still running, to the default\n" +
					"one. A namespace connected from another machine is only forgotten here.",
				ArgsUsage: argNamespace,
				Action:    takes(func(_ *cli.Command, args []string) error { return app.NamespaceDrop(args[0]) }),
			},
		},
	}
}

// copyCommand is `tm copy`.
func copyCommand() *cli.Command {
	const replace, as = "replace", "as"

	return &cli.Command{
		Name:  "copy",
		Usage: "copy a file or a folder to or from another machine",
		Description: "One of <from> and <to-directory> is on the machine of a namespace connected from it,\n" +
			"written <namespace>:<path> as scp writes it; a path that doesn't start at the root\n" +
			"starts at the home directory there. The item goes into the directory under its own\n" +
			"name, and a link is copied as what it leads to, as scp copies it. How far the copy is\n" +
			"shows on stderr, and Ctrl-C stops it.\n\n" +
			"   tm copy notes.txt devbox:work\n" +
			"   tm copy devbox:/var/log/app . --as app-logs",
		ArgsUsage: "<from> <to-directory>",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: as, Usage: "call it `NAME` where it goes"},
			&cli.BoolFlag{Name: replace, Usage: "replace what is called that there already"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.CopyCommand(app.CopyArgs{From: args[0], To: args[1], As: cmd.String(as), Replace: cmd.Bool(replace)})
		}),
	}
}

// portCommands is `tm port ...`.
func portCommands() *cli.Command {
	const listen, reverse, name = "listen", "reverse", "name"

	list := takes(func(cmd *cli.Command, args []string) error {
		return app.PortList(append(args, "")[0], cmd.Bool(flagJSON))
	})

	return &cli.Command{
		Name:      "port",
		Usage:     "forward a port to or from another machine",
		ArgsUsage: "[" + argNamespace + "]",
		Action:    list,
		Commands: []*cli.Command{
			{
				Name:      cmdList,
				Usage:     "list the ports something listens on, here or at a namespace's machine",
				ArgsUsage: "[" + argNamespace + "]",
				Flags:     []cli.Flag{jsonFlag()},
				Action:    list,
			},
			{
				Name:  "forward",
				Usage: "forward a port and print the id of the session that does",
				Description: "<target> is a port, or a host and a port, reached from the machine of <namespace>:\n" +
					"the port is listened on here, as ssh -L has it. --reverse has that machine listen,\n" +
					"and this one reach the target, as ssh -R. What forwards is a session: `tm session\n" +
					"read` says whether it could listen, and `tm session kill` ends it.",
				ArgsUsage: argNamespace + " <target>",
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:  listen,
						Usage: "listen on `ADDR`: 8080, :8080 for every address, or 10.0.0.5:8080 (default: the target's port)",
					},
					&cli.BoolFlag{Name: reverse, Usage: "listen on the other machine, and reach the target from this one"},
					&cli.StringFlag{Name: name, Usage: "the session's `NAME`"},
				},
				Action: takes(func(cmd *cli.Command, args []string) error {
					return app.PortForward(app.ForwardArgs{
						NS: args[0], Target: args[1], Listen: cmd.String(listen),
						Reverse: cmd.Bool(reverse), Name: cmd.String(name),
					})
				}),
			},
		},
	}
}

// The flags that say what to wait for.
const (
	flagFor  = "for"
	flagIdle = "idle"
	flagDone = "done"
)

// waitHelp is what the commands that wait say of it.
const waitHelp = "What the session printed meanwhile is written to stdout, as plain text. The status is 0\n" +
	"when what was waited for came, 124 when --timeout passed first (what was printed by\n" +
	"then is still written), and 1 when the session ended.\n\n" +
	"--for is matched against what was printed after the wait began, a line a line: ^ and $\n" +
	"are the start and the end of a line. The line typed into is not matched, since it\n" +
	"shows the command, which holds what its output is waited for."

// typingFlags is the flags `tm session send`, `tm session key` and `tm session wait`
// share: what to wait for, and how long.
func typingFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: flagFor, Usage: "wait until the session prints what matches `REGEX`"},
		&cli.DurationFlag{Name: flagIdle, Usage: "wait until the session has printed nothing for `DURATION`"},
		&cli.BoolFlag{Name: flagDone, Usage: "wait until the command is over: the shell has the terminal back"},
		&cli.DurationFlag{
			Name: flagTimeout, Value: 30 * time.Second, //nolint:mnd
			Usage: "give up after `DURATION`, leaving with status 124",
		},
		inNamespace(),
	}
}

// typing is what the flags typingFlags declares say, for session sel.
func typing(cmd *cli.Command, sel string) app.Typing {
	return app.Typing{
		NS: cmd.String(flagNamespace), Session: sel,
		For: cmd.String(flagFor), Idle: cmd.Duration(flagIdle), Done: cmd.Bool(flagDone),
		Timeout: cmd.Duration(flagTimeout),
	}
}

// sessionWait is `tm session wait`.
func sessionWait() *cli.Command {
	return &cli.Command{
		Name:  "wait",
		Usage: "wait until a session prints something, goes quiet, or its command is over",
		Description: "Give at least one of --for, --idle and --done: the wait is over at the first of them.\n" +
			waitHelp,
		ArgsUsage: argSession,
		Flags:     typingFlags(),
		Action: takes(func(cmd *cli.Command, args []string) error {
			o := typing(cmd, args[0])
			o.Wait = true

			return app.SessionType(o)
		}),
	}
}

// sessionSend is `tm session send`.
func sessionSend() *cli.Command {
	const enter = "enter"

	return &cli.Command{
		Name:  "send",
		Usage: "type text into a session, without attaching to it",
		Description: "The text is typed as a paste: a shell runs nothing of it until Enter, which --enter\n" +
			"presses. Several words are typed with a space between them; with no text, what stdin\n" +
			"holds is typed, less its last line end. Text that starts with a dash goes after --.\n\n" +
			"   tm session send api --enter 'go test ./...' --done\n" +
			"   tm session send api -- -v\n\n" +
			"With --for, --idle or --done it then waits, as `tm session wait` does: the wait begins\n" +
			"before the text is typed, so nothing printed in answer is missed. " + waitHelp,
		ArgsUsage: argSession + " [text...]",
		Flags: append([]cli.Flag{
			&cli.BoolFlag{Name: enter, Usage: "press Enter after the text"},
		}, typingFlags()...),
		Action: takes(func(cmd *cli.Command, args []string) error {
			o := typing(cmd, args[0])
			o.Text, o.Stdin, o.Enter = strings.Join(args[1:], " "), len(args) == 1, cmd.Bool(enter)

			return app.SessionType(o)
		}),
	}
}

// sessionKey is `tm session key`.
func sessionKey() *cli.Command {
	return &cli.Command{
		Name:  "key",
		Usage: "press keys in a session, without attaching to it",
		Description: "A key is named: enter, esc, tab, space, backspace, delete, insert, up, down, left,\n" +
			"right, home, end, pageup, pagedown, f1 to f12, or a single character. ctrl-, alt- and\n" +
			"shift- before it hold that key down.\n\n" +
			"   tm session key api ctrl-c\n" +
			"   tm session key editor esc : w q enter\n\n" +
			"It can wait then, as `tm session send` can.",
		ArgsUsage: argSession + " <key>...",
		Flags:     typingFlags(),
		Action: takes(func(cmd *cli.Command, args []string) error {
			o := typing(cmd, args[0])
			o.Keys = args[1:]

			return app.SessionType(o)
		}),
	}
}

// namespaceInspect is `tm namespace inspect`.
func namespaceInspect() *cli.Command {
	return &cli.Command{
		Name:  "inspect",
		Usage: "show how a namespace is doing: its machine, sharing and sessions",
		Description: "A namespace of another machine is connected first, to say how that machine is\n" +
			"reached and what runs there, or why it can't be.",
		ArgsUsage: argNamespace,
		Flags:     []cli.Flag{jsonItFlag()},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespaceInspect(args[0], cmd.Bool(flagJSON))
		}),
	}
}

// namespacePing is `tm namespace ping`.
func namespacePing() *cli.Command {
	return &cli.Command{
		Name:  "ping",
		Usage: "see whether the machines of connected namespaces answer, and how fast",
		Description: "It pings those named, or every one with none named or '*', all at the same time. One\n" +
			"that isn't connected is, first. The status is 1 when one of them doesn't answer.",
		ArgsUsage: argOthers,
		Flags:     []cli.Flag{jsonFlag()},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespacePing(args, cmd.Bool(flagJSON))
		}),
	}
}

// namespaceShare is `tm namespace share`.
func namespaceShare() *cli.Command {
	const toStdout = "print"

	return &cli.Command{
		Name:  "share",
		Usage: "share a namespace and show an address, which lets one machine in",
		Description: "The address lets a machine use the namespace's shells, as you: keep it private. It is\n" +
			"shown on a page of its own, which leaves nothing in the terminal's scrollback, and the\n" +
			"first machine to connect in the next 3 minutes is let in, for good. No other is: each\n" +
			"address is good for one machine, so ask for another to let in one more.",
		ArgsUsage: argNamespace,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: toStdout, Usage: "write the address to stdout instead, for a script to carry"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespaceShare(args[0], cmd.Bool(toStdout))
		}),
	}
}

// namespaceMachines is `tm namespace machines`.
func namespaceMachines() *cli.Command {
	return &cli.Command{
		Name:  "machines",
		Usage: "list the machines let into a shared namespace",
		Description: "Each with what it says it is called, when it was let in, and by which machine, when\n" +
			"another passed the namespace on to it.",
		ArgsUsage: argNamespace,
		Flags:     []cli.Flag{jsonFlag()},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespaceMachines(args[0], cmd.Bool(flagJSON))
		}),
	}
}

// namespaceRemove is `tm namespace remove`.
func namespaceRemove() *cli.Command {
	const theirs = "theirs"

	return &cli.Command{
		Name:  "remove",
		Usage: "remove machines from those let into a shared namespace",
		Description: "Each is cut off at once, and let in no more; the others don't notice. A <machine> is\n" +
			"named as `tm namespace machines` lists it: by its name, or the start of its id. It\n" +
			"undoes nothing the machine did with the namespace's shells.",
		ArgsUsage: argNamespace + " <machine>...",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: theirs, Usage: "remove the machines they let in, too"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespaceRemove(args[0], args[1:], cmd.Bool(theirs))
		}),
	}
}

// namespacePass is `tm namespace pass`.
func namespacePass() *cli.Command {
	const to, own = "to", "own"

	return &cli.Command{
		Name:  "pass",
		Usage: "have a machine in reach connect namespaces another has",
		Description: "The machine then reaches them without the machines in between. `tm namespace reach`\n" +
			"lists the machines, and what each has connected.\n\n" +
			"   tm namespace pass build --to .\n" +
			"   tm namespace pass build --to devbox",
		ArgsUsage: argNamespace + "...",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: to, Required: true, Usage: "the `MACHINE` that is to connect them; \".\" is this one"},
			&cli.BoolFlag{Name: own, Usage: "pass one of this machine's own namespaces, which shares it"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.NamespacePass(app.PassArgs{Namespaces: args, To: cmd.String(to), Own: cmd.Bool(own)})
		}),
	}
}

// statusCommand is `tm status`.
func statusCommand() *cli.Command {
	return &cli.Command{
		Name:  "status",
		Usage: "show sessions, disk use and the server",
		Flags: []cli.Flag{
			namespaceFlag("show the sessions of this `NAMESPACE`: a name, the start of an id, or '*' for every one"),
			jsonItFlag(),
		},
		Action: action("status", func(cmd *cli.Command) error {
			return app.StatusCommand(cmd.String(flagNamespace), cmd.Bool(flagJSON))
		}),
	}
}

// upgradeCommand is `tm upgrade`.
func upgradeCommand() *cli.Command {
	return &cli.Command{
		Name:  "upgrade",
		Usage: "install tm's latest release, here or on the machines of connected namespaces",
		Description: "Alone it upgrades this tm, and restarts its server from the new one; sessions keep\n" +
			"running. With --remote it has the machine of every namespace connected from another\n" +
			"one do the same, or of those named, each machine once.",
		ArgsUsage: argOthers,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagRemote, Usage: "upgrade tm on the machines of connected namespaces instead"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			if cmd.Bool(flagRemote) {
				return app.RemoteUpgrade(args)
			}

			if len(args) > 0 {
				return namedAlone("this tm is upgraded")
			}

			return app.UpgradeCommand()
		}),
	}
}

// namedAlone refuses namespaces named to a command without --remote, which then does
// alone what it says.
func namedAlone(alone string) error {
	return app.UsageError{Err: errors.New("namespaces are named with --remote: alone, " + alone)}
}

// argOthers is how a command's usage names the namespaces of other machines it may take.
const argOthers = "[" + argNamespace + "...]"

// configGet is `tm config get`.
func configGet() *cli.Command {
	return &cli.Command{
		Name:  "get",
		Usage: "print what a setting is set to",
		Description: "It is the value alone, as `tm config set` takes it: \"default\" for one that isn't\n" +
			"changed. With --remote it is a line for each machine, after what that is called.",
		ArgsUsage: "<setting> " + argOthers,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagRemote, Usage: "say it of the machines of connected namespaces instead"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			if cmd.Bool(flagRemote) {
				return app.RemoteConfigGet(args[0], args[1:])
			}

			if len(args) > 1 {
				return namedAlone("this machine's setting is printed")
			}

			return app.ConfigGet(args[0])
		}),
	}
}

// configCopy is `tm config copy`.
func configCopy() *cli.Command {
	const from, to = "from", "to"

	return &cli.Command{
		Name:  "copy",
		Usage: "copy settings of a machine in reach to others",
		Description: "Those named are copied, or, with none named, those changed from their defaults: the\n" +
			"rest stay as they are on the other machines. `tm namespace reach` lists the machines.\n" +
			"It is done once: what is changed later takes another copy.\n\n" +
			"   tm config copy --to '*'\n" +
			"   tm config copy relay --to devbox --to devbox/build\n" +
			"   tm config copy --from devbox --to .",
		ArgsUsage: "[<setting>...]",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name: to, Required: true,
				Usage: "a `MACHINE` to copy them to, or '*' for every other one in reach; may be given again",
			},
			&cli.StringFlag{Name: from, Value: ".", Usage: "the `MACHINE` whose settings they are; \".\" is this one"},
		},
		Action: takes(func(cmd *cli.Command, args []string) error {
			return app.ConfigCopy(app.ConfigCopyArgs{Settings: args, From: cmd.String(from), To: cmd.StringSlice(to)})
		}),
	}
}

// configCommands is `tm config ...`.
func configCommands() *cli.Command {
	list := func(cmd *cli.Command, args []string) error {
		if cmd.Bool(flagRemote) {
			return app.RemoteConfigList(args, cmd.Bool(flagJSON))
		}

		if len(args) > 0 {
			return namedAlone("this machine's settings are listed")
		}

		return app.ConfigList(cmd.Bool(flagJSON))
	}

	return &cli.Command{
		Name:  "config",
		Usage: "list and change tm's settings, here or on the machines of connected namespaces",
		Description: "A setting holds as soon as it is set, with no restart. With --remote it is that of\n" +
			"the machine of every namespace connected from another one, or of those named, each\n" +
			"machine once. Alone, it is list.",
		Action: action("config", func(cmd *cli.Command) error { return list(cmd, nil) }),
		Commands: []*cli.Command{
			{
				Name:      cmdList,
				Usage:     "list the settings, and what each is set to",
				ArgsUsage: argOthers,
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagRemote, Usage: "list those of the machines of connected namespaces instead"},
					jsonFlag(),
				},
				Action: takes(list),
			},
			{
				Name:  "set",
				Usage: "change a setting",
				Description: "The value \"default\" sets it back to its default. `tm config list` says what\n" +
					"there is to set.\n\n" +
					"   tm config set idle-timeout 30m\n" +
					"   tm config set --remote relay https://relay.example/derpmap.json\n" +
					"   tm config set --remote relay default devbox",
				ArgsUsage: "<setting> <value> " + argOthers,
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagRemote, Usage: "set it on the machines of connected namespaces instead"},
				},
				Action: takes(func(cmd *cli.Command, args []string) error {
					if cmd.Bool(flagRemote) {
						return app.RemoteConfigSet(args[0], args[1], args[2:])
					}

					if len(args) > 2 { //nolint:mnd // the setting and its value
						return namedAlone("this machine's setting is set")
					}

					return app.ConfigSet(args[0], args[1])
				}),
			},
			configGet(),
			configCopy(),
		},
	}
}

// namespaceUnshare is `tm namespace unshare`.
func namespaceUnshare() *cli.Command {
	return &cli.Command{
		Name:      "unshare",
		Usage:     "stop sharing a namespace, cutting off every machine let in",
		ArgsUsage: argNamespace,
		Action:    takes(func(_ *cli.Command, args []string) error { return app.NamespaceUnshare(args[0]) }),
	}
}

// namespaceConnect is `tm namespace connect`.
func namespaceConnect() *cli.Command {
	return &cli.Command{
		Name:  "connect",
		Usage: "add the namespace another machine shares, from its address on stdin",
		Description: "The address is read from stdin, never taken as an argument: the shell's history\n" +
			"and ps would keep it. Typed on a terminal, it is not shown.",
		Action: action("namespace connect", func(*cli.Command) error { return app.NamespaceConnect() }),
	}
}

// skillCommand is `tm skill`: skill is the instructions tm carries.
func skillCommand(skill string) *cli.Command {
	const dir, refresh = "dir", "refresh"

	return &cli.Command{
		Name:  "skill",
		Usage: "print, or install, the skill that teaches an agent to use tm",
		Description: "The skill is a SKILL.md: instructions for Claude Code, or any agent that reads one,\n" +
			"on running commands in tm's sessions. It is part of this tm, so it describes the\n" +
			"commands this tm has. Alone, it is printed.",
		Action: action("skill", func(*cli.Command) error { return app.SkillPrint(skill) }),
		Commands: []*cli.Command{
			{
				Name:  "install",
				Usage: "write the skill where Claude Code looks for skills",
				Description: "That is $CLAUDE_CONFIG_DIR/skills, or ~/.claude/skills: the skill goes into tm/ there,\n" +
					"and an upgrade of tm then rewrites it. --dir names another directory of skills.",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: dir, Usage: "write it into `DIR`, as in a project's .claude/skills"},
					&cli.BoolFlag{Name: refresh, Hidden: true, Usage: "rewrite one tm installed, and add none"},
				},
				Action: action("skill install", func(cmd *cli.Command) error {
					return app.SkillInstall(skill, cmd.String(dir), cmd.Bool(refresh))
				}),
			},
		},
	}
}
