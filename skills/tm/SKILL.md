---
name: tm
description: Run commands in terminal sessions that keep running after the tool call returns, that the user can watch and take over, and that can live on the user's other machines. Use it for what must outlive one tool call (a dev server, a watcher, a long build), for what needs a terminal or asks questions (a REPL, a TUI, a prompt), for anything the user should be able to watch, for commands on another machine, and to copy files or forward ports between the user's machines.
---

<!-- tm skill install wrote this file, and tm rewrites it when it is upgraded: keep changes in a copy under another name. -->

# tm

tm keeps terminal sessions running in the background. You type into a session
and read what it prints with commands, without attaching to it, and the user
can open the same session in their terminal at any time, watch, and type.

This file says how to work with tm. For what a command takes, ask tm itself,
which is never out of date: `tm --help`, `tm session --help`,
`tm session send --help`.

## When to use it

- A command that must keep running after your tool call returns: a dev server,
  a watcher, a long build or test run.
- A program that needs a terminal or asks questions: a REPL, a debugger, a TUI,
  an installer that prompts.
- Work the user should be able to watch or take over.
- Anything on one of the user's other machines.

For a quick command whose output you only need once, use your plain shell
tool.

## The loop

```sh
id=$(tm session new --name api-server)
tm session send $id --enter 'go test ./...' --done --timeout 5m
tm session send $id --enter 'npm run dev' --for 'listening on'
tm session read $id --lines 50
tm session key $id ctrl-c
tm session kill $id
```

- `tm session new` prints the session's id. Keep it, and name the session
  after what it is for: the user sees the name in tm's menu.
- `tm session send <id> --enter '<command>'` types a command and runs it.
  Add what to wait for, so one call runs the command and gives you what it
  printed:
  - `--done`: until the command is over. Use this for a command that ends.
  - `--for <regex>`: until it prints a match. Use this for a server or a
    watcher, which never ends: wait for its "listening on".
  - `--idle 2s`: until it has printed nothing for that long. Use this for a
    program that prints and then waits for you.
  - `--timeout 5m`: how long to wait at most. The default is 30s.
- `tm session wait <id>` waits the same way without typing anything.
- `tm session read <id>` prints the end of what the session printed, and
  `--screen` what its screen shows now, which is how to look at a
  full-screen program.
- `tm session key <id> <key>...` presses keys: `enter`, `esc`, `tab`, `up`,
  `ctrl-c`, `ctrl-d`, a single character.
- `tm session list` lists the sessions, and `tm session inspect <id>` says
  how one is doing: whether it runs, where it works now, its processes.

Text for `send` can come from stdin, which saves quoting:

```sh
tm session send $id --enter --done <<'EOF_CMD'
grep -rn "it's" docs | head
EOF_CMD
```

## Reading the outcome

- Status 0: what you waited for came. What the session printed meanwhile is
  on stdout.
- Status 124: it timed out. That is not a failure of the command: what was
  printed so far is on stdout. Read more, wait again, or interrupt it with
  `tm session key <id> ctrl-c`.
- Status 1: the session ended, or tm could not do it; stderr says which.
- Status 2: tm did not understand the command; stderr says what it takes.

A wait matches only what was printed after it began, and not the command it
typed. tm does not know a command's exit status: when it matters, have the
command print it.

```sh
tm session send $id --enter 'make build; echo "exit=$?"' --done
```

## Manners

- Tell the user how to watch: `tm session attach <id>`, or by picking the
  session in tm's menu.
- Kill the sessions you started when you are done with them, and no others.
- Never type into a session you did not start, unless the user asks you to.
- `$TM_SESSION`, when it is set, is the session you are running in yourself.
  Never kill it. tm refuses to type into it.

## Other machines

A namespace connected from another machine holds that machine's sessions.
`tm namespace list` shows them, and `tm namespace inspect <namespace>` how one
is doing: how its machine is reached, or why it can't be, and what runs there.
`tm namespace ping` says which of their machines answer now, and how fast.

```sh
tm session new -n devbox --name build
tm session list -n devbox
tm copy report.pdf devbox:Documents
tm copy devbox:/var/log/app.log .
tm port forward devbox 5432
```

A session there is used like one here; name its namespace with `-n` to find
it. A forwarded port is itself a session: `tm session inspect` says how much
it has carried, and `tm session kill` ends it.

## Only when the user asks

These let machines in, cut them off, or change tm itself. Run them only when
the user asks for exactly that:

- `tm namespace share`, `remove`, `unshare`, `connect`, `pass`, `drop`; `tm namespace machines`
  only lists the machines let into a shared namespace
- `tm upgrade`, `tm service`, `tm server`; `tm service install --on devbox` installs the service on
  that machine rather than this one, or updates it. Without a terminal it can't ask for the password
  `sudo` may take there, and says what the user is to run instead
- `tm config set`, which with `--remote` changes the other machines' tm too, and `tm config copy`,
  which copies one machine's settings to others

A shared namespace's address lets a machine use the user's shells. Never
print it, store it, or pass `--print`, unless the user asks for the address
itself. Each address lets in one machine, within 3 minutes: `tm namespace share`
gives another for the next one.
