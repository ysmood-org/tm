# tm

A terminal session manager whose shells you can also use from your other machines. Sessions keep
running after you close the terminal, and there are no key-bindings to learn for scrolling, panes
or windows.

<img width="600" alt="Image" src="https://github.com/user-attachments/assets/d5caa2e7-8698-4a6b-a64f-3452067e2b5c" />

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/ysmood-org/tm/main/install.sh | sh
```

For Linux, macOS, and Android in [Termux](https://termux.dev). Windows builds are on the
[releases page](https://github.com/ysmood-org/tm/releases). Or build from source:

```bash
go install github.com/ysmood-org/tm@latest
```

## Usage

Run `tm` and press `Ctrl-T` to start a new session. Inside it, press `Ctrl-\` to open the menu
again. To use this machine's sessions from another machine, run `/share-namespace` here and paste
the address it shows into `/connect` there.

Everything else is a command in the menu: type a few letters to fuzzy match it, then hit enter.

| Command              | What it does                                            |
| -------------------- | ------------------------------------------------------- |
| `<session name>`     | attach to it (`Ctrl-R` renames, `Ctrl-I` inspects it)   |
| `/new-session`       | start a new session (`Ctrl-T`)                          |
| `/rename-session`    | rename a session                                        |
| `/kill-session`      | end a session and delete it                             |
| `/history`           | page a session's scrollback                             |
| `/export-history`    | save a session's scrollback to a file                   |
| `/clear-history`     | wipe a session's scrollback                             |
| `/inspect-session`   | show how a session is doing                             |
| `/detach-session`    | back to the menu, the session keeps running (`Ctrl-\`)  |
| `/exit`              | leave tm, sessions keep running                         |
| `/use-namespace`     | switch to a group of sessions, or create one (`Ctrl-G`) |
| `/rename-namespace`  | rename a namespace                                      |
| `/inspect-namespace` | show how a namespace is doing, and its sessions         |
| `/drop-namespace`    | delete a namespace                                      |
| `/share-namespace`   | share this namespace with another machine               |
| `/connect`           | add a namespace another machine shared                  |
| `/pass-namespaces`   | have a machine connect namespaces another has           |
| `/copy`              | copy a file or folder to or from another machine        |
| `/forward-port`      | forward a port, tcp and udp, between machines           |
| `/status`            | sessions, disk use and the server                       |
| `/service`           | start tm at login                                       |
| `/stop-server`       | stop tm's server, sessions keep running                 |
| `/self-upgrade`      | upgrade tm                                              |
| `/remote-upgrade`    | upgrade tm on the machines of connected namespaces      |
| `/help`              | all keys and commands                                   |

A machine you share with can use those shells as you, so keep the address private.

## Scripting

Every command of the menu has a twin that takes arguments, for a script or an agent: `tm --help`
lists them, and `--help` after one says what it takes.

```bash
id=$(tm session new --name tests)                        # start a session
tm session send $id --enter 'go test ./...' --done       # run a command, wait, print what it printed
tm session send $id --enter 'npm run dev' --for 'ready'  # or wait for a line
tm session read $id                                      # the end of its history
tm session attach $id                                    # watch it, or take over
```

Typing into a session this way attaches nothing, so you can be in it at the same time.

### For Claude

`tm skill install` teaches [Claude Code](https://claude.com/claude-code) to run long-lived and
interactive commands in tm's sessions, where you can watch them. It writes
[one file](skills/tm/SKILL.md) to `~/.claude/skills/tm`, which upgrades keep current; `tm skill`
prints it, for another agent.

## Docs

- [Design](docs/DESIGN.md): how it all works.
- [tm in Termux](docs/termux.md): open the menu with one tap, from a key of its own in place of
  `Ctrl-\`.
