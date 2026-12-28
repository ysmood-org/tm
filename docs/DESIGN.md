# Design

How tm works and why. For using it, see the [README](../README.md).

## Goals

- A session works just like a normal shell, and keeps running after you close the terminal.
- No key-bindings to learn for scrolling, panes or windows: the terminal's own scrollback works,
  and tm stays out of the way of modern terminal applications.
- One command with no arguments for daily use. `tm` opens an
  [interactive menu](https://github.com/charmbracelet/bubbletea) listing the sessions and commands,
  filtered with VS Code-like [fuzzy search](https://github.com/sahilm/fuzzy) — typing the letters
  of a command in order finds it (`ds` finds `/detach-session`), and a leading `/` lists only the
  commands.
- What a person does in the menu, a script or an agent does with a command: every command of the
  menu has [a twin that takes arguments](#the-command-line). `tm --help` lists them, and `--help`
  after one says what it takes. An argument tm doesn't know is an error, not a menu.
- Use a machine's shells from another machine as if they were local, with no SSH server, port
  forwarding or account to set up.

## Client, server and workers

Like tmux, tm is a client and a server: `tm` is the client, and a background server, one per
`TM_HOME`, keeps the session list and serves every `tm` you open. Unlike tmux, the shells don't
live in the server. Each session runs in its own background process, its *worker*, so neither a
server crash nor an upgrade kills your shells:

- `tm` starts the server when it isn't running, so there is nothing to set up.
- If the server crashes, every attached `tm` prints `[tm reconnecting...]`, starts a new one and
  redraws its session where it was; a session's worker restarts it too, when no `tm` is around.
  The new server takes the running sessions over.
- `tm server stop` (or the menu's `/stop-server`) stops the server, and only the server: the
  sessions keep running, an attached `tm` prints `[tm server stopped]` and leaves, and the next
  `tm` starts a server again.
- `tm server restart` restarts the server from the `tm` binary — after you upgraded it, say. It
  keeps its process, so a service manager running it carries on, and every attached `tm`
  reconnects to its session, as after a crash.
- `tm server run`, or `tm server` alone, runs the server in the foreground, and
  `tm server start` starts it in the background, unless it is running, and returns once it
  answers.

A reboot ends every session's shell, but not the session: the server comes back with the next
`tm`, or at login with [a service](#starting-at-login), and [restarts](#restarting-sessions) them.

### Who starts the server

`tm` doesn't start the server as a process of its own: it asks the system's service manager to,
and the server starts the workers. Detaching a process (`setsid`, reparenting to init) only keeps
it from being hung up when its terminal closes. The process stays in the group the OS keeps for
the app it was started from — a *coalition* on macOS, a cgroup on Linux — and the OS can kill that
group whole:

- macOS kills an app's whole coalition when the app is force quit. A server started from VS Code's
  terminal, and every session's worker that server started, went down with VS Code. While such
  processes live, the Dock can keep showing the app as running after it quit, inviting just that.
- On Linux, systemd-oomd kills a whole cgroup under memory pressure: a terminal app's, with every
  session started from it.

So `tm` starts the server the way a service manager starts services, in a group of its own:

- On macOS, launchd starts it: the [agent](#starting-at-login) when it is installed, otherwise a
  job `tm` loads from `~/.tm/server.plist` (`io.github.ysmood.tm-server`, `tm-<hash>-server` for
  another home), kept loaded until you log out.
- On Linux, the user's systemd starts it: the [unit](#starting-at-login) when it is installed,
  otherwise a transient unit `tm-server-<random>.service`. systemd keeps a stopped one listed until
  the last session started under it ends.
- Where there is no service manager to ask — a Linux without a user systemd, as in most containers,
  Windows — or it refuses, `tm` starts the server itself, as a detached process, and says why in
  `~/.tm/server.log`. `TM_DIRECT_SERVER=1` has it always do so.

Started by launchd, the server is what macOS holds to account for what its sessions do, where the
terminal app would have been. The first program in a session to touch a folder macOS guards — an
`ls -l@` or `eza -l` of `~/Downloads`, which reads the folder's attributes where a plain `ls`
doesn't — has macOS ask, on the Mac's own screen, whether `tm` may. Until someone answers, that
program hangs, which from another machine looks like a session that stopped answering. macOS keeps
the answer against `tm`'s signature, and the one the Go linker leaves changes with every build, so
the releases' macOS builds are all signed with one certificate (`scripts/macos-sign.sh`): a new
release is the `tm` that was already answered for. A `tm` you build yourself is asked about again
each build.

With Full Disk Access `tm` is asked nothing, and nothing hangs. macOS has no question for that, as
it has for a single folder, so `tm` puts its own. The server finds out whether it has it by trying
a folder that only Full Disk Access opens — `~/Library/Safari` and its like, which macOS refuses at
once and asks nobody about — from a new process each time, as a session's program would be: one
macOS refused before the access was given may go on being refused, where one started since is let
in. When it is refused, the first `tm` run on that Mac's terminal says why it matters and offers to
open the Full Disk Access list in System Settings, with the Finder on `tm`'s binary to drag into
it, then waits until `tm` is switched on there — or Enter is pressed, to go on without. Nothing is
restarted: the programs a session starts from then on have the access. It asks once per home,
whatever the answer; `/status` goes on saying that the server lacks it. Giving it is a choice:
every program a session runs then reads what macOS otherwise keeps from it, as in a terminal app
given the same.

### Restarting sessions

A session ends when its shell exits or it is killed (`/kill-session`), and its worker then removes
it. A session whose worker died without ending it (a reboot, a crash, `kill -9`) is restarted as
soon as the server notices — when it starts, or when the worker's connection to it drops:

- A new shell starts in the directory the old one last worked in (or the program in its
  foreground, as the session lists show), else where the session started, else the home directory.
  It gets the server's environment, as a session created from another machine does: the one the
  session was created with isn't kept.
- Its history carries on in the same `std.log`, with what its screen last showed and a dim
  `[tm restarted this session]` line added. The worker saves the directory (`cwd`) and the screen
  (`screen.log`) in the session's directory every 2 seconds, when they changed, so what happened
  in the last moments before the machine went down can be lost. Programs that ran in the shell
  aren't brought back.
- A session whose worker dies again within a minute of a restart, or that fails to start, is left
  stopped, so one that can't stay up isn't restarted for ever. It stays in the menu, marked
  `stopped`, with its history (`/history`). Picking it starts it again, or says why it can't; tm
  doesn't try by itself, not even after a reboot. `/kill-session` removes it.

tm knows a worker is dead because its `worker.lock` is no longer locked — the OS drops the lock
however the process ends — so this holds even when the old process id has since been reused by an
unrelated process.

### Sockets

The server and the workers listen on unix sockets under `/tmp/tm-<uid>` (`~/.tm/sock` on Android,
such as in Termux, where an app can't use `/tmp`), which must be a directory only you can open (tm
refuses to use it otherwise). The server's socket is named after its home, so two `TM_HOME`s get
a server each. Move the directory with `TM_RUNTIME` (say, onto a per-user runtime tmpfs); every
`tm` that talks to the same home must resolve it to the same path, so set it in a shared profile
rather than per command.

## Storage

All state is plain files under one directory (`~/.tm` by default, `TM_HOME` to override), one
directory per session:

```
~/.tm/server.lock                          # held by the running server
~/.tm/server.log                           # the server's own diagnostics
~/.tm/server.plist                         # macOS: the launchd job the server is started with
~/.tm/config.json                          # the settings changed from their defaults
~/.tm/last-namespace                       # the namespace tm opens in, the one last switched to
~/.tm/recent                               # the menu rows used last, newest first
~/.tm/namespaces/<namespace_id>/meta.json  # the namespace's name
~/.tm/sessions/<session_id>/meta.json      # name, namespace id, shell, cwd, pids, forwarded port
~/.tm/sessions/<session_id>/std.log        # the session's history: every line that scrolled off its screen
~/.tm/sessions/<session_id>/traffic.json   # how much a forwarded port has carried
~/.tm/sessions/<session_id>/worker.log     # the session's background process's own diagnostics
~/.tm/sessions/<session_id>/worker.lock    # locked while the background process runs
```

Everything a session owns lives in its own directory, so a session is one self-contained thing to
look at, copy, or delete. There is no database.

tm doesn't migrate this directory between versions: if a new version can't read it, remove `~/.tm`
and start fresh.

## Starting at login

`tm service install` (or the menu's `/service`) has the server start at login, and starts it;
`tm service` says whether it is installed and running; `tm service uninstall` stops that. It uses
what the system has:

| OS      | Service manager | What `tm service install` adds                                            |
| ------- | --------------- | ------------------------------------------------------------------------- |
| macOS   | launchd         | the agent `~/Library/LaunchAgents/io.github.ysmood.tm.plist`              |
| Linux   | systemd         | the user unit `~/.config/systemd/user/tm.service`                         |
| Windows | the registry    | the value `tm` under `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` |

- The service runs the `tm` you installed it with, and keeps the `PATH`, shell and locale of the
  shell you installed it from: a session created from another machine starts with them. Run
  `tm service install` again after moving tm, or to pick up changes; `tm service` says when it is
  out of date.
- A service is per `TM_HOME`: another home's is named `tm-<hash>` instead of `tm`.
- On Linux, a user's systemd runs from login to logout, unless lingering is on for them: then from
  boot to shutdown, and the server with it. Where lingering is off, `tm service install` asks
  whether to turn it on. It runs `loginctl enable-linger <user>`, which logind lets many a user do
  for themselves, and where it refuses, `sudo loginctl enable-linger <user>`. With no terminal to
  ask on, it says to run it instead; `tm service` says when lingering is off. The menu's
  `/service` install asks the same: it steps aside for the install to ask on the terminal, as
  `tm service install` does — over a session, on the alternate screen, which leaves the session's
  screen as it was — then reopens in `/service`'s list. Ctrl-C at the question stops the install.
- A shell `su` or `sudo` started as another user is no login session: that user may have no
  systemd running at all, and the shell keeps `$XDG_RUNTIME_DIR` from the user who ran `su`, whose
  systemd refuses anyone else. `tm` reaches the user's own systemd in `/run/user/<uid>` whatever
  `$XDG_RUNTIME_DIR` says. Where none runs, the service can't be installed until lingering is on,
  which starts it: `tm service install` asks to turn it on, as above, and goes on once it runs.
- The service only starts the server; the server is the same as one `tm` started. On macOS and
  Linux, stopping the service (`systemctl --user stop tm`, uninstalling it) ends the server the way
  a crash does, so the sessions keep running and a new server takes over. `tm server stop` stops
  it for good.
- On Windows the entry runs `tm server start`, so a console window flashes at login.
- If a server `tm` started is already running when you install the service, it keeps serving; the
  service starts the next one.

`/service`'s `remote-install` has other machines install the service, so that what they share is back
after they reboot. It is listed once a namespace of another machine is connected. It looks for the
machines as [`/pass-namespaces`](#passing-namespaces) does, up to five machines away, asking each how
its service stands, and lists them to select from (see [The menu](#the-menu)). Selected are those
without the service, those whose service is out of date, and those where it stops at logout; not those
where there is nothing to do, those that can't have it, and those out of reach just then. Enter has
those selected install it, or bring it up to date, all at the same time, behind a line that says how
far they are; `esc` goes back to `/service`'s list. `tm service install --on <machine>` does the same,
naming the machines as `tm namespace reach` does, or `'*'` for every one.

- The server of each installs it, for the `tm` it runs from and with the environment it has, which is
  that of the shell it was first started from. It keeps serving, and its sessions keep running.
- Bringing it up to date restarts nothing where the service runs the server that was asked, which
  could not answer then: that one has the same `tm` and environment already. systemd goes by what
  changed from the server's next start, and launchd from the next login.
- On Linux it turns lingering on, unlike `tm service install`, which asks first: by `loginctl`, or by a
  `sudo` that takes no password. Where `sudo` takes one, the menu asks for it once every machine has
  answered, for one machine after the other, and so does the command when it is on a terminal. A wrong
  one is asked for again, and `esc` (Enter alone, in the command) goes on without: the server then
  stops at logout, which the line for the machine says, and how to turn lingering on there. A user with
  no systemd running needs lingering for the service to be installed at all.
- A password is sent over the connection to its machine, encrypted as all of it is, and given to `sudo
  -k -S` there, which remembers nothing. It is never shown, logged or kept.
- A machine reached through others would have those read its password, so the server refuses to send
  it that way. The menu asks whether to connect the machine here itself first, as
  [`/pass-namespaces`](#passing-namespaces) does, and then goes on to the password; so does the command.
  It stays connected after. Told no, the menu goes on without the password, and the line says what to
  run there. This keeps the password from the machines between, but it doesn't guard against one that
  sets out to get it: they have shells on the machine, as its user, where they could put another `sudo`
  in the way.
- Each machine leaves a line in the scrollback that says how it went, but those where nothing changed,
  which the header counts. A `tm` from before this command says that it is too old.
- As with an upgrade, this gives a machine nothing it couldn't take: one let into a namespace has
  shells there, and could run `tm service install` in one. `sudo` there still takes the password.

## The menu

- Inside a session, `Ctrl-\` opens the menu over it. `esc` resumes the session right where you
  left off; `Ctrl-\` again (`/detach-session`) detaches back to the top-level menu, the session
  still running. At the top level, `esc`, `Ctrl-D` or `Ctrl-\` leave tm (`/exit`).
- What you type before a menu is up, which over a slow link takes a moment, waits for it and counts
  as typed into it, a second `Ctrl-\` included.
- Anywhere else in the menu, `esc` goes back one step, and so does `Ctrl-D` on an empty line. In a
  command that asks a step at a time that is the step before, opened as the command first opened
  it — `/rename-session`'s name goes back to its sessions, `/copy`'s destination to what is
  copied; from a command's first step it is the main menu. The cursor is on the row it was on when
  that list was left: the command, the session or the directory picked there, or, for a command run
  by its shortcut, whatever row was highlighted. The filter is empty again, and what was picked has
  moved up with what was used last, the cursor with it.
- Leaving what a row of a list showed — a page in the pager, the address `/share-namespace` shows, the
  screen that says what a `/service` action did — goes back to that list too: `/inspect-session`'s
  page to its sessions, Ctrl-I's to the list it was pressed in, with the cursor on the session or
  the namespace the page was about, and `/help`'s and `/status`'s to the main menu, with the cursor
  on the command. The address page goes back to the row that shows an address. A command that
  did what it was run for, such as a rename or a copy, goes on to the main menu. It is the same in a
  `tm` run inside a session, which returns to its shell only once its menu is left.
- Two keys on the main menu act on the session the cursor is on: Ctrl-R renames it, going straight
  to the name, with esc from there back to the main menu, and Ctrl-I pages how it is doing. On a
  command they do nothing. Most terminals send Ctrl-I as Tab, so Tab does the same there. The
  session the menu is open over isn't listed, so `/rename-session` and `/inspect-session` are what
  act on that one. In the list of `/use-namespace`, Ctrl-I, or Tab, pages how the namespace the
  cursor is on is doing, as `/inspect-namespace` does.
- `tm` run inside a session opens its menu inline there, framed in that session. While it runs,
  `Ctrl-\` is its: the key goes to the innermost tm, so it closes that menu rather than opening the
  outer one.
- In every list, what you used last comes first, as in VS Code's quick picks: a session you
  attached or picked, a namespace you switched to or picked, a command or an action you picked from
  its list. The main menu keeps its sessions above its commands, so it opens on the session you
  used last and Enter goes back to it; Ctrl-G opens on the namespace you were in before. Typing
  keeps a recent row first when it matches from the start of a word (`s` lifts a recent
  `/share-namespace`, `h` does not); the rest follow by how well they match. A command's shortcut
  doesn't count as a use. Rows an Enter out of habit would regret are never remembered, so they
  never come first: `/exit`, `/detach-session`, `/stop-server`, removing machines or no longer sharing an
  address, and uninstalling the service.
- What is typed is matched with a row's name first; after those come the rows it matches by
  something else: a session's directory, and the hostname of the machine a namespace is on, both as
  the row shows them. In the `*` view a session is found by its
  namespace's name and host too.
- A list that selects several rows rather than one draws each after a box, `[x]` or `[ ]`. Space
  selects or deselects the row the cursor is on, instead of going into the filter; typing filters
  as in any list, and Enter takes everything selected, whichever row the cursor is on. Tab turns
  selecting by range on, and off again: while it is on, the rows from where the cursor was to
  where it is now are shown in reversed colors, and space selects them all — or deselects them,
  when all of them are selected. Tab changes nothing by itself, and typing turns the range off.
  It is Tab, not a key held with Shift, since many terminals don't tell a program that Shift is
  held.
- What a command opens says in its prompt what is being done (`Rename session:`, then
  `Rename session to:`), as the command itself is no longer on screen. Only the main menu's prompt
  is a bare `>`.
- Leaving tm prints how many sessions it left running, e.g. `[tm exited, 2 sessions still running]`,
  and apart, when the connected namespaces of other machines have some:
  `[tm exited, 1 local, 2 remote sessions still running]`. A remote namespace is counted only
  while connected; leaving tm doesn't connect one to count it. A port another machine forwards
  through this one isn't counted: it runs there.
- Every change a command makes is noted above the menu — `[tm renamed session <old> -> <new>]`,
  `[tm killed session <name>]`, ... — the same way tm notes attaching, switching and detaching, so
  it stays in your scrollback.
- The menu renders inline, not on the alternate screen. Its list has at most 10 lines, and fewer on
  a terminal of less than 15 rows, so the header, the line typed on and the highlighted row are
  always in view, and the row the menu was opened under. Output that grows with its content —
  `/help`, `/status`, `/inspect-namespace`, `/inspect-session`, `/history` — opens in [a
  pager](#the-pager) instead, so a long page scrolls rather than running off the top of a short
  terminal; quitting it (`q`) goes back to the list it was opened from.
- Pasting works in the filter and in every prompt, with the line breaks a copy picked up dropped:
  your terminal's paste (`Cmd-V` on macOS, `Ctrl-Shift-V` on Linux, `Ctrl-V` in Windows Terminal),
  or `Ctrl-V` where the terminal leaves it to tm, which reads the clipboard of the machine tm runs
  on (on Linux through `wl-paste`, `xclip` or `xsel`).
- `Ctrl-Z` undoes what you typed and `Ctrl-Y` redoes it, wherever you type: the filter, every prompt,
  a directory being picked, a pager's search. It goes a step at a time: a word, a run of characters
  erased, a paste, or what `tab` and the arrows filled in. Undoing everything brings back the name a
  prompt proposed, selected as it was. A shell's `Ctrl-_` undoes too, and `Ctrl-Shift-Z` redoes in the
  terminals that tell it from `Ctrl-Z`.

### The pager

tm pages with its own pager, so that there is one wherever it runs: Windows comes without `less`, and
so do many containers. It has `less`'s keys, wraps what is too long for the terminal, keeps the
colors, and gives the terminal its own screen back when you leave it.

- The arrows, `j` and `k` move by a row, `d` and `u` by half a screen, space and `b` (or Page Down and
  Page Up) by a screen, `g` and `G` to either end. Moving down goes on past the end, until the last
  line is at the top. `q`, `esc` and `Ctrl-C` leave.
- `/` searches down the text and `?` up it; `n` and `N` search on, that way and the other. What you
  type is looked for as it is, brackets and dots included, and case matters only when you type some
  upper case. The line it is found on goes to the top, with every match on screen in reverse. A search
  through a long history goes on while you wait: `esc` stops it.
- A text is read only as far as you look or search, so a history of hundreds of megabytes opens at
  once.
- A text may change while you look at it, as [`/ping`](#status)'s does: its source hands over the whole
  of it whenever it is another (`PageText.Live`), and the pager shows that in its place. You stay at the
  line you were at, or at the end when `G` took you there, and what you searched for stays marked. The
  source runs for as long as the pager is open.

For another pager, or for `grep`, pipe what the [commands](#the-command-line) print:
`tm session read --lines 0 --color <session> | less -R` is what `/history` shows, and `tm status` and
`tm session inspect <session>` print the pages of those names.

## Sessions

- A new session is made in two steps. First, where it starts: a picker of directories with the one
  you are in on top — the directory of the session the menu is open over, as tmux's
  `new-window -c "#{pane_current_path}"`, else where tm was started — then the sessions'
  directories, those new sessions started in lately (kept in `recent`) and zoxide's, when it is
  installed. Typed letters fuzzy-match the listed directories' whole paths, so `crust` finds
  `~/repos/crustdata/carbon-infra`. Typing a path (`/` or `~` first) browses the file system
  instead, its last element fuzzy-matched against the names in the folder before it:
  `~/repos/crustdata/inf` finds `carbon-infra`. `Tab` completes as zsh does: it fills in the
  highlighted directory with a dim `/`, not confirmed yet, and pressed again confirms it, listing
  what is inside; so does typing `/`. `Down`/`Up` (or `Ctrl-N`/`Ctrl-P`, `Ctrl-J`/`Ctrl-K`) move through the rows filling each in.
  A session in a namespace on another machine starts there, and the picker works on that
  machine's directories the same way: its sessions' directories at once, then its home directory,
  those sessions were started in there lately and its zoxide's once it has said them, and a typed
  path browses its file system, `~` being its home directory. tm asks the other machine in the
  background and keeps each answer while the menu is open, so a directory is asked about once and
  typing never waits for the link. A machine that can't say — an older tm — is offered its
  sessions' directories, and a typed absolute path as it is.
- Then its name: the directory's last two path elements (`~/repos/ysmood/tm/pkg` is `tm/pkg`), or
  the current time, and selected whole: `Enter` takes it, typing replaces it, and the arrow keys
  keep it to edit. `Esc` goes back to the directory. Renaming only changes the label, the session keeps running.
- A session's row in the menu shows where it is working now, as tmux's pane path does: the
  directory of the program in its foreground (the shell at its prompt), read from the OS each time
  the list is drawn. Where that can't be read (Windows), it shows where the session started. A
  directory in the user's home is shown from `~`, on another machine too: the home there, which
  its server says with each session. An older tm there doesn't say, and the path is shown whole.
- Renaming refuses a name another session of the namespace holds. Should two still share one — a
  name typed for a new session, or the sessions a dropped namespace moved in — each is shown with
  the start of its id, e.g. `api (3f2a)`, in the menu, `/status` and the notices; typing that picks
  it.
- A name holds no line break or other control character, a namespace's neither: the lists have a row
  for each, and a name is drawn as it is.
- A session's shell starts with the environment of the tm that made it, with `TERM_PROGRAM=tm`
  and tm's `TERM_PROGRAM_VERSION`, as tmux's panes get `TERM_PROGRAM=tmux`: what runs in it talks
  to tm's screen, not the terminal tm was started in. That also keeps macOS's shells from loading
  Terminal.app's `/etc/zshrc_Apple_Terminal`, which would save and restore the tab's state from
  every session started in it, overwriting each other's. The `TMUX` of a tmux tm was started in is
  dropped, so tmux run in a session isn't nested in it.
- Terminal.app prints the last character of a query it doesn't know, whether it supports a mode
  (`ESC [ ? 2048 $ p`), and programs spare it those by its `TERM_PROGRAM`, which a session hides.
  So the tm attached in Terminal.app keeps them from it; every other terminal gets them, and answers
  for itself.
- Exiting the shell (`exit`, `Ctrl-D`) ends the session for good and returns you to the menu rather
  than out of tm. `/detach-session` leaves it running.
- `/kill-session` terminates the shell and removes the session, scrollback and all. The session you
  are inside is offered too, marked `current` — handy when its shell is stuck; killing it drops you
  back to the top-level menu (a `tm` run from inside the session goes down with the shell, and the
  outer terminal falls back to the menu the same way).

## Attaching

- Attaching redraws the session's screen exactly as it stands — text, colors, links, cursor
  position — with a screenful of its history above it in your terminal's scrollback, so you land on
  the screen you left however long the session has run, and a program in the middle of redrawing
  itself carries on from the right place. The rest of the history stays in the log file, where tm
  never has to stream it to your terminal.
- If the session is inside a full-screen app (lazygit, vim, htop, ...), attaching hands the terminal
  back to it: the app's screen and modes are restored and the app is prompted to repaint, so you
  land back in its UI rather than on a mix of history and stale paint.
- Picking a session while inside one switches to it instead of nesting — unless the terminal can't
  reach it (see [Reaching further](#reaching-further)).
- Any number of terminals can attach to the same session at once — from other windows, or other
  machines. They all show the same shell, and whatever any of them types goes to it. The session
  takes the size of the terminal that was active last (typing, attaching or resizing), so a
  full-screen app redraws for it; the others see its layout until they type. A terminal that can't
  keep up with a chatty session — a slow link, say — skips ahead to a fresh paint of the screen
  once it is half a second behind, instead of slowing the others down or showing what is long
  past; what it skipped is still in the session's history.

## History

History is what your terminal's own scrollback would hold. tm keeps a copy of each session's
screen — a small terminal emulator, fed the same output your terminal gets — and a line is recorded
in `std.log` only when it scrolls off the top of that screen, or when the screen is cleared (`clear`
and `Ctrl-L` keep what was on screen, as tmux does). A program that redraws in place — a shell
prompt, a progress bar, an inline UI like Claude Code repainting itself — changes the screen but
adds nothing to the history, and a full-screen app (vim, htop, ...) never does. Like a reflowing
terminal, resizing re-wraps long lines to the new width, and a wrapped line is recorded as the one
line it is. Hyperlinks (OSC 8) are kept with their text.

- `/history` opens the log, then what the screen shows now, in [the pager](#the-pager), the way `git show`
  pages its output: scrollable, searchable, colors kept. The session and your screen are not disturbed.
- `/export-history` saves the same — the log, then what the screen shows now — to a file. It asks
  whether as plain text, without the colors and the links, for an editor or a search, or with them,
  as `less -R` reads it; then for the directory, picked as a new session's is; then for the file's
  name, proposed from the session's — `<session>.txt`, or `<session>.log` with colors — and
  selected whole, so Enter takes it and typing replaces it. The file is readable by its owner alone,
  since it holds whatever the session printed. It is written beside where it goes and moved there
  once whole: an export that fails, or is stopped with Ctrl-C, leaves nothing.
- A log is capped at 500 MiB, or what the `history-limit` [setting](#settings) says, so a session that
  prints forever can't fill the disk: past that, its oldest lines are dropped, keeping the newest half.
- `/clear-history` truncates the log, blanks tm's copy of the screen and deletes its saved copy, so
  nothing of the session's past is left on disk or in memory — for when a secret was echoed to the
  terminal. The session keeps running. Re-attaching before it has printed anything new shows a dim
  `[tm history cleared here - might need to press enter for a prompt]` line instead of a blank
  screen, since the shell prints its prompt only when asked.

## Namespaces

A namespace groups sessions; the menu shows only the current namespace's sessions.

- The default namespace is named after the machine (its hostname, e.g. `laptop`), and can't be
  dropped. The `*` namespace shows every session: this machine's, and those of the namespaces
  connected from other machines, marked `@`.
- tm stays in the namespace you switched to: coming back from a session keeps it, and the next `tm`
  opens there again (`last-namespace`). Only you switch it, with `/use-namespace` or by saying yes
  when `/connect` asks: a command that attaches to a session of another namespace — `/forward-port`
  does, and picking one in `*` — leaves the menu, and the one `Ctrl-\` opens over that session, in
  the namespace it was in. `TM_NAMESPACE` overrides that, and new sessions land in it.
  It takes a name or the first few characters of an id — `TM_NAMESPACE=work tm` starts in `work`,
  creating it if there is none; a name goes before the start of an id, and a value that matches more
  than one namespace is refused with the candidates listed. A session's shell has it set to the id
  of the session's namespace: once that namespace is dropped, a `tm` run there opens in the default
  one, where the session is now.
- Each namespace has a name, which you can change, and a fixed id (a UUID) that its sessions refer
  to it by, so renaming never moves them. Names are unique among your namespaces; should two on
  screen ever share one (yours and a connected one, say), each is shown with the start of its id,
  e.g. `work (3f2a)`.
- Dropping a namespace moves its sessions, still running, to the default namespace. Dropping a
  shared namespace stops sharing it first; dropping one connected from another machine only forgets
  it here.

## Sharing

A shared namespace works in another machine's menu like one of its own: its sessions are listed,
and attaching, creating, renaming and killing them all work. A session created from another machine
starts in the directory picked there, and is named after it; one this machine doesn't have is
replaced by the directory of the namespace's newest session, or the home directory when that one is
gone too. That directory then leads the other
machine's picker, among those sessions were started in lately.

Connections go over [tailcat](https://github.com/tailscale/tailcat). They start through Tailscale's
public relays, which see when you connect but not what you send, and go direct when the network
allows. The `relay` [setting](#settings) has them start through [relays of your own](#relays-of-your-own)
first.

What crosses between machines is compressed with zstd, which a terminal's repetitive output takes
to a half or a quarter of its size, so a slow link falls behind less. Nothing is held back to
compress it better: output leaves as soon as the link is free, and only what piled up behind a
busy link is compressed together.

A slow link is otherwise made up for where it shows:

- A terminal says how much output it has shown, and is sent no more than 64 KiB ahead of that. What
  a slow link can't carry yet waits with the session, which skips it once it is stale (see
  Sessions), instead of in buffers along the way where nothing could: so the screen stays within
  about half a second of the session, and Ctrl-C isn't stuck behind a flood. The other side of it
  is that output crosses a distant link no faster than 64 KiB per round trip; a flood faster than
  that is skipped to its end rather than shown line by line.
- A session that has stopped answering says so: typing into one that stays silent for three
  seconds puts `tm: no response for 3s` over the top right corner of the screen, counting, until
  it answers again and the screen is painted afresh. (After 30 seconds of silence tm reconnects,
  as it does when its server is lost.)
- The menu never freezes on another machine: what it asks of one — how a session is doing, a name
  for a new session, to kill one — is asked in the background, and the header, or the row it is
  about, says what is waited for, with dots that move: `asking about web...`. `esc` gives up a
  question, and what is typed meanwhile is typed into what the answer opens. What changes something
  over there can't be taken back, so it is waited out, and takes no key but `Ctrl-C`, which leaves
  tm.
- What asks about one namespace or session asks only the machine it is on, and all it has to ask at
  once. `/status` pings none of the machines it lists, and connects none: the server measures the
  round trip to each connected one as it connects and every 15 seconds after, and `/status` says what
  that last came to. Only the machine of the namespace it is asked about, when that is connected, is
  asked for its sessions; when it isn't, they are said not to be known. A ping that gets no answer is
  sent again in under half a second, for three seconds.
- The relay list, which takes most of a second to fetch from far away, is fetched at the first
  connection and then renewed behind the ones after, which use the list there is: only a connection
  that failed has the next one wait for a new list.
- Attaching to a session on another machine takes one round trip before its screen starts to
  arrive: the connection is dialed ahead of need, and the request goes out with the greeting.
- `/history` on a session of another machine opens at once on the recent end of a long history,
  at its bottom. `tab` in the pager moves to the whole of it, which is fetched as you look at it.
  The pager says `loading...` while nothing of it is there yet.

### The address

`/share-namespace` shows an address of the namespace; `/connect` on another machine takes it (line
breaks a copy picked up are ignored).

- An address that is shown lets one machine in, and is then thrown away: the first to `/connect`
  with it in the next 3 minutes is let in for good, and the screen says once it is used up, or too
  old. To let in another machine, show another: each time it is a new one, and the one shown before
  lets nobody in any more, used or not.
- So a copy of it that went astray is of no use once your own machine has connected. Any other that
  tries it is refused, and its tm doesn't keep trying; 30 seconds later nothing listens there at all,
  so it doesn't even say whether this machine is on. If somebody else used it first, it is your own
  machine that is refused: [remove theirs](#machines-let-in) then.
- **Machines let in can use the namespace's shells, as you.** The address is all a machine needs
  until it is used up, so tm keeps it nowhere, and shows it only on a page of its own: the address
  alone on its line, to select and copy with nothing around it, gone from the terminal once you
  press a key. `/status` never shows it.
- A machine that is let in is told another address as it connects, the one that lasts, and goes by
  that from then on. It is shown to nobody, lets in no machine that wasn't let in before, and is kept
  in files only you can read, on both machines.
- Running `/share-namespace` again shows another address, [removes machines](#machines-let-in), or
  stops sharing: every machine let in is cut off and forgotten, and sharing the namespace again
  starts over, with another address that lasts.
- A namespace keeps the address that lasts across server restarts, unless the relay region it names
  leaves the relay list, when it gets a new one. One that was shown doesn't outlive the server.
- What was shown is brought up for that alone, on a relay, so showing an address takes the relay to
  be in reach, and a moment.
- A `tm` older than v0.4.17 doesn't know of the address that lasts: it connects with the one shown,
  and is offline for good once that is thrown away. Upgrade it, then `/connect` with another. What it
  connected before the sharing machine was upgraded goes on working.
- For a namespace shared by a `tm` from before addresses were thrown away, the one that lasts is the
  one that was shown then. A copy of it lets nobody in, but still finds this machine: stop sharing
  the namespace, and share it again, to be rid of it.

### Machines let in

"Remove machines" in `/share-namespace` lists the machines let into the namespace, and cuts off those
you select. `tm namespace machines` and `tm namespace remove` do the same.

- A machine that is removed is told so and cut off at once, terminals, copies and forwarded ports of
  its own with it, and is refused from then on. The others don't notice. To let it in again, show it
  an address, as for any other.
- Each is listed by what it says it is called: the name of its default namespace, which is its
  hostname unless you changed that. It says so each time it asks how the namespace is, so a new name
  shows with the next time it does. Nothing proves the name: go by it to tell your machines apart, and
  by when each was let in for one you don't know. Two of one name carry the start of their ids. A
  machine whose `tm` is from before it said so is `unnamed`, with the start of its id.
- A machine let in can let in others, by [passing the namespace on](#passing-namespaces): the list
  says which let in which. When one you remove did, the menu asks whether those go too, however far
  on; the command takes `--theirs` for it, and otherwise says which stay.
- Removing a machine undoes nothing it did with your shells. It is for a machine you no longer use, or
  lost; after a break-in, look at what else changed here, too. It still knows the address that lasts,
  and so finds out whether this machine is on, until you stop sharing the namespace.
- If the relay can't be reached when the server starts — at boot, before the network is up — the
  namespace shows the error and tm keeps trying, so it comes back once the network does.

### Relays of your own

A connection's relay is picked by the machine that shares the namespace, so that is where to set
one: `relay` takes the URL of a relay list, a [DERP map](https://tailscale.com/kb/1118/custom-derp-servers)
as JSON. The machines that connect need nothing set, and `/remote-configure` sets it from any of them.
The default relays stay the fallback, whatever the setting names:

- The sharing machine keeps the listener it always had on the default relays, at the
  [address that lasts](#the-address) it always had, and adds one on the nearest of the relays set,
  with an address of its own that carries the relay's details. What `/share-namespace` shows is on
  the default relays, too; it is on those set only while the default ones can't be reached.
- The machines let in are told the second address each time they ask how the namespace is, and keep
  it beside the first, with what its relay is called: the address holds the relay's host and not its
  name, and the machines that connect haven't the list. One whose `tm` is from before it said so has
  its relay go by the host. They connect by it first, and by the first when it doesn't answer within 5
  seconds; then they leave the relays set alone for 10 minutes, unless the default ones fail too.
- A machine that is connected moves to the relays set once a connection through them is up, and only
  while no terminal, copy or forwarded port of its own goes through the other: those stay where
  they are until they are over.
- So a list with a mistake in it, relays that are down, or ones only some machines can reach cut
  nobody off, nor does the setting cut off a machine that is off when it is changed, or whose `tm`
  is from before it. A list that can't be fetched, or that names no relay, is refused.
- With other relays set, or none, the listener on those before is closed 10 seconds after the new
  one is up. What still goes through it then reconnects; a copy under way through it fails.

`TM_DERP_MAP_URL` replaces the default relays themselves, for one server: an address names one of
those by its number on the list, so every machine that connects needs the same list in its own.

### The connecting side

A connected namespace is listed with an `@` and the hostname of the machine it lives on beside its
name — `@ devbox` — and the [address that lasts](#the-address) is kept, in a file only you can read,
until you drop it. The `@` is green while that machine is connected, dim while it isn't — nothing
needs it, or the connection is coming up — and a dim `x` stands in its place while it can't be
reached; a namespace's name in the header, and in the `*` view, is marked the same way. Every list
says the same of a namespace, that of `/use-namespace` as those of `/copy` or `/pass-namespaces`:
its name, which `/rename-namespace` changes and which may not tell the machine, then the hostname,
how it is doing, and whether the menu is in it, in a column after the names, where the main menu has
its descriptions. The default namespace, which stands for this machine, says `current machine`
there, and `*` says `all sessions`. These are underlined, as are the words `current`, for the one
the menu is in, and `shared`, there and in the header and the lists of sessions.

- Once a namespace is added, `/connect` asks what to call it, with the name it has filled in: enter
  keeps it. A namespace has one name, so a new one is asked of the machine it lives on, as
  `/rename-namespace` asks it, and every machine that connected it follows. It then asks whether to
  switch to the namespace. `esc` in either step leaves the name, and the menu, as they are.
- The server keeps one connection to such a namespace for every `tm` you open, so the menu shows
  its sessions at once and updates as they change. It keeps it only while it is needed: while a
  menu shows the namespace — each menu tells the server which it shows — or a terminal is attached
  to a session of it, and for five minutes after, or as long as the `idle-timeout`
  [setting](#settings) says. Then the connection is let go, tunnel and all,
  and comes back, in about a second, when the namespace is picked or used again. What waits on it
  meanwhile waits for it, up to 15 seconds, rather than failing as connecting: a rename, and what
  the pickers of `/forward-port`, `/copy` and `/new-session` ask of that machine. So a hundred
  connected namespaces cost what the few in use do.
- A machine is told only what changes in the namespace it connected, so two that each connected one of
  the other's have nothing to say while nothing happens.
- While a menu shows a namespace, the server also asks it every 15 seconds what it holds, though a
  change comes as an event anyway, and keeps a connection dialed ahead for the next attach. One
  nothing shows is neither asked nor dialed ahead for: the pings that keep its connection alive
  are what says it was lost.
- While the other machine can't be reached the namespace shows `offline` and tm keeps trying; if its
  namespace is no longer shared, or this machine was removed from those let in, it stays offline
  until you `/connect` again with a new address. If the other machine didn't let this one in, `/connect` says so.
- The `*` namespace lists their sessions beside this machine's, bringing up the connections it
  needs, and keeps them all while it is shown; an offline namespace adds none. It dials none ahead,
  so attaching from it takes one more round trip.

### Passing namespaces

`/pass-namespaces` has a machine connect namespaces another machine has, so that it reaches them
without the machines in between. Say `w` connected a namespace of `x`, and `x` one of `y`: run on
`w`, it leaves `y`'s connected on `w` too, like one `/connect` added, and reached without `x` — so
it still works while `x` is down. Or it leaves it connected on any other machine in reach, as it
does what `w` has connected itself, and `w`'s own namespaces. It is listed once a namespace of
another machine is connected.

- It first looks at what there is. This machine says what it has connected; each of those
  machines is asked the same through it, and theirs in turn, up to five machines away. A machine
  met twice — two namespaces of one, a machine that connected one back — is asked once. That can
  take a while: a machine wakes its connections to answer, and one that is off is waited for. So
  the menu gives way to a line with a bar that says how many of the machines asked have answered;
  `esc` gives up.
- It then asks which machine is to connect: the machine of the namespace the menu is in comes
  first, then this one, then the others as they were found, each called by the namespace it was
  reached by.
- It lists the namespaces that machine hasn't got, those that share a name with the start of their
  ids, in a list that selects several (see The menu): all selected, but those out of reach just
  then — their machine is off, this one was removed there — and this machine's own, which passing
  shares. Enter passes what is selected, the rows the filter hides too, behind a line with a bar
  again: what was asked of other machines can't be taken back, so it is waited out. `esc` in the
  list goes back to the machines, and from there to the main menu.
- No address is typed and no window opened. The machine that is to connect makes a key and says
  its public half (`namespaces.offer`); the machine sharing the namespace lets it in, asked by one
  it let in before (`namespaces.letin`), and answers with the address that lasts, which the first is told
  (`namespaces.adopt`). `w` arranges it and is in none of the connections that follow; no private
  key leaves the machine that made it. A request for a machine further on carries the path to it,
  and each machine passes it on to the next, over the connection it has.
- This gives `w` nothing it couldn't take: a machine let into a namespace has shells there, `w` on
  `x` and `x` on `y` (see Reaching further), and could run a tm in each. So none of them is asked.
  A namespace of `w`'s own is the exception — passing it gives another machine shells here — and
  is never selected to begin with; it is shared as `/share-namespace` would, but lets in that
  machine's key only.
- A namespace that can't be passed — its machine can't be reached, or one on the way runs a tm
  too old to be asked — is left out, with a line that says why. What was passed, and what wasn't,
  stays in the scrollback, a line each.
- The machine sharing the namespace can [remove](#machines-let-in) the machine that passed it on, and
  the one it was passed to with it.
  Dropping a namespace on one machine doesn't take it from another.

### Copying files

`/copy` copies one file or folder between this machine and the machine of a connected namespace,
with no rsync or ssh on either. It is listed once a namespace of another machine is connected, and
asks, a step at a time: to or from which machine, what — the directory picker, on the machine it
is copied from, listing files beside the directories — and where to, a directory of the other.
`esc` goes back a step.
The menu then gives way to one line that says how far the copy is, and comes back when it is done;
what was copied, or why it wasn't, stays in the scrollback. `Ctrl-C` stops a copy.

- A folder arrives as it was: its files with their modes and times, and its empty folders. Who owns
  a file, and its extended attributes, are not kept, and what a copy can't carry — a device, a
  socket, a pipe — is left out and named.
- A link is followed, as `scp` follows it, whether it is what is copied or in a folder that is: what
  arrives is the file or folder it leads to, under the link's name, since the other machine may not
  have what the link points to. A link in a folder that leads nowhere, or to a folder it is in, which
  would never end, is left out and named. A tm from before that sends links as links, which are made
  as they are.
- The copy is written under a temporary name beside where it goes, and moved into place once all
  of it has arrived: one that fails, is stopped or is cut off leaves nothing behind. A file that
  can't be read ends the copy. There is no resuming: a copy that failed starts over.
- Something of that name there already is kept unless you say to replace it, and a folder is then
  replaced whole, not merged into.
- Only the machine that connected starts a copy, either way; the sharing machine can't read or
  write the other's files. What arrives from another machine is not trusted to stay where it was
  told to go: every path in it is checked, nothing is written outside the destination, and nothing
  through a link.
- A copy is its own stream, so a terminal attached to the same machine stays live beside it, but
  they share the link: over a slow one, typing is slower while a large copy runs. What is copied
  is compressed like everything else between machines — looking further back than a terminal's
  stream does, since one file is often like the one before it.

### Forwarding ports

`/forward-port` forwards a port between this machine and the machine of a connected namespace,
with no ssh on either: what connects to the port on one machine reaches an address from the
other. It is listed once a namespace of another machine is connected, and asks, a step at a time:

1. Which way, each machine by its name — this one by its default namespace's, `laptop` say:
   `laptop -> devbox` listens on `laptop` and reaches an address from `devbox`, as `ssh -L` does;
   `devbox -> laptop` listens on `devbox` and reaches one from `laptop`, as `ssh -R`.
2. Where it goes: a list of the ports something listens on at the machine that reaches it, each
   with the command line of its process and whether it takes tcp, udp or both. Typing narrows it
   by either — `node`, `30` — and a port typed in full is that port's row. Or type what isn't
   listed: a port of that machine, or a `host:port` it can connect to.
3. The port to listen on: the same port unless you type another. `8080` listens on that machine's
   loopback address, so only that machine reaches it; `:8080` listens on every address it has,
   and `10.0.0.5:8080` on that one.
4. A name, proposed from the two ports: `8080 -> devbox:3000`.

`esc` goes back a step, with what was answered there.

- The list is what the reaching machine's tm sees when the step opens, asked for again each time
  it does: on Linux every port, with the process of those the user's own processes listen on; on
  macOS the ports of the user's own processes alone, the others being root's to see. A port
  listened on at every address or at the loopback one goes to `localhost`, one listened on at a
  single other address to that address. A port is listed once however many sockets and processes
  take it, with the process started first; one too long a command line has its middle left out.
  Of UDP, the sockets bound to a port and connected to nothing are listed, after the ports that
  take TCP. A machine that can't say — its tm is from before the list — is said to, and the
  address is typed.

- What forwards is a session, listed among that namespace's — and in `*` — with what it forwards
  where the others show their directory: `proxy laptop 8080 -> devbox 3000` listens on 8080 of
  `laptop` and goes to 3000 of `devbox`, the machine that listens first, as in the first step. An
  address is written as it would be typed: a port alone when it is that machine's loopback address
  or `localhost`, `*:8080` for every address. Its arrow is drawn in a color of its own, as in the
  first step, and its `proxy` underlined, as each row's `listens` is there: it is what tells a
  forwarded port from a shell. It is the one session there that runs on this machine: in
  place of a shell it runs tm itself, as the port's proxy (`tm __proxy`, kept in the session's
  `meta.json`). So a forwarded port is renamed, killed and looked at as any session is, and is
  [restarted](#restarting-sessions) with the others after a reboot.
- This machine's default namespace lists it too, the one its row names this machine by: so it is
  seen beside this machine's own sessions, without switching to the other's namespace. It is one
  session still, of the namespace it goes through, listed once in `*`, and what is done to it in
  either is done to it. A machine let into the default namespace isn't shown it: it could do nothing
  with it.
- The other machine lists it too, to its own tm, in the namespace it goes through: this machine's
  server tells that one's which ports it forwards through the namespace when it connects and each
  time that changes, and that one lists them, said the same way — `proxy laptop 8080 -> devbox
  3000` on `devbox` too —, until this machine says otherwise or its connection ends. There it can
  be looked at, with `Ctrl-I` or `tm session inspect`, which names the machine that runs it, and
  nothing more: attaching, renaming and killing it are refused, as it runs elsewhere. As it is
  never attached to, it would stay below every session used there, out of sight in a long list: so
  the lists put it right after their first session. A forward keeps the namespace connected
  meanwhile, so that list stays right; an older tm on either side neither says nor lists them.
- Attaching to it shows what the port is doing, a line each: where it listens, each connection as
  it opens and closes with how much it carried, and what failed. That is the session's history too
  (`/history`). `Ctrl-C` in it stops forwarding and ends the session, as `exit` ends a shell;
  `/kill-session` does the same from the menu.
- [`/inspect-session`](#status) says each address whole, host and port — `proxy laptop
  127.0.0.1:8080 -> devbox localhost:3000` — and how many bytes the port has carried since it was
  first forwarded, over tcp and udp: sent to the other machine, and received from it. The proxy
  counts them as they cross and saves the count every second it changed, so it outlives a restart
  of the session, but for that last second. The other machine is told it with the rest, every 15
  seconds at most, and says it as it sees it: what was sent here was received there. A proxy
  started by a tm from before this counts nothing, and no traffic is said of it until its session
  is started again.
- Both TCP and UDP of the port are forwarded. Each TCP connection is a stream of its own between
  the machines, so one that stalls holds up no other, and a connection half closed at one end is
  half closed at the other.
- UDP has no connections, so the datagrams of one sender are a *flow*: they leave the other
  machine from a socket of their own, where the answers come back to. A flow that carried nothing
  for a minute is forgotten at both ends, as a NAT forgets one. What crosses between the machines
  is ordered and loses nothing, which UDP is not: a datagram a slow link holds up delays the ones
  behind it. So only a few wait for the link, and what arrives meanwhile is dropped, as a full
  buffer on the way would: a program gets its datagrams a little late or not at all, never minutes
  old. A name with both an IPv4 and an IPv6 address is sent to at its IPv4 one.
- Nothing ends a forwarded port but stopping it. A port that is taken is said to be, once, and
  tried again every few seconds — for TCP and UDP apart, so one is forwarded while the other
  waits. While the other machine can't be reached, the session says so and keeps trying.
- A port listened on here keeps no connection to the other machine while nothing uses it: the
  namespace is [let go](#the-connecting-side) like any other, and comes back with the next
  connection or datagram. A port listened on there needs the connection, and keeps it.
- Only the machine that connected forwards a port, either way: its session opens every stream.
  The sharing machine connects where it is told and listens where it is told, as its user: no more
  than the shells of the namespace give. It lets go of a port as soon as the session ends, and of
  everything when the connection is lost.
- Dropping the namespace ends the ports forwarded to and from its machine.
- While tm's server is stopped (`tm server stop`) nothing is forwarded: the session doesn't
  start it again, the next `tm` does. A machine running a tm from before `/forward-port` says so
  when asked to forward.

### Reaching further

A machine let into a namespace gets real shells on the sharing machine, so it can reach whatever
that machine reaches, the way ssh does: run `tm` in one of the namespace's sessions, and its menu
is the sharing machine's, with all of its namespaces — the ones it connected from elsewhere too.

- Picking a session of the namespace you came in through switches to it, as anywhere. Picking one
  outside it starts a tm nested in the session you ran `tm` in, attached to the one you picked:
  your terminal shows that session through the one it is in. It chains: run `tm` in that session to
  go one machine further.
- `Ctrl-\` goes to the innermost tm, so it opens the nested tm's menu. Leaving that tm (`/exit`)
  takes you back to the session it runs in, and from there `Ctrl-\` is the outer tm's again.
  Picking that session in the nested tm's menu leaves it the same way.
- Each nested tm is one more terminal in between, so keystrokes take one more hop, and the session
  it runs in records the nested session's output in its own history too.

## Status

`/status` shows tm as a whole: how many sessions run (in total and in the current namespace), how
many namespaces there are, how much disk tm's home takes, where it keeps its files and sockets, and
the server's process id and uptime. A table lists the namespaces you share, and another the ones you
connected, with the machine each is on, how it is doing, its round-trip time and whether the connection
is direct, and at which address the other machine answers, or relayed, and through which of the relay's
regions, by its name and code: `relayed via Tokyo (tok)`. Those are as last measured, by the server or
by `/ping`, and stay for a namespace that was let go since. That address is the one this machine sees:
on the same network the other machine's own, across the internet usually its router's. Below that, each
session in the current namespace (every session of this machine, in `*`) with its worker's process id,
uptime and disk use — mostly its history log, so this is where to look before reaching for
`/clear-history`.

`/ping` says whether the machine of a namespace answers now, with the round trip to it and how it is
reached, or why it isn't: of the one picked, or, with `*`, which is on top, of every one of another
machine, all at the same time. `/status` leaves a namespace that isn't connected as it is; `/ping`
connects it first, and tries one that was offline again at once. Its page is there right away and fills
in as they answer, and while it is looked at each is pinged again two seconds after it last answered,
or was given up on, some 15 seconds for one whose machine is off, which holds up no other.
`tm namespace ping` pings them once.

`/inspect-namespace` shows one namespace, whichever the menu is in: its id, the machine it is on,
when it was made or connected, and its sessions with what they hold on disk. A namespace of another
machine is connected first, while the list it was picked from stays open; `esc` gives up. What else
it says is about the connection:

- For a namespace of another machine, since when it is connected and by which path, the round trip
  over that path, the relay region it goes through, and how much tm sent and received, compressed.
  Or why it can't be reached.
- For one of this machine, whether it is shared, its relay region — with
  [relays set](#relays-of-your-own), theirs and the fallback's —, how many machines it let in, and
  a table of those connected now: what each [says it is called](#machines-let-in), how it is reached,
  for how long it has been connected, and what went through its tunnel. None
  of this is told to a machine that came in through the namespace.

`/inspect-session` shows one session of the namespace the menu is in: its id, whether it runs —
stopped, and why, or started by an older `tm` that can only kill it —, its namespace and the machine
it is on, its shell and where it works now, or what it [forwards](#forwarding-ports) and how much
that carried, the process ids of its worker and shell, when it started and when the server last
restarted it, and what it holds on disk.

## Upgrading

`/self-upgrade` installs the latest release from the
[releases page](https://github.com/ysmood-org/tm/releases) in place of the `tm` you run — the file a
symlink to it names — once its download matches the release's checksums and the new binary runs.
Then it restarts the server from it and reopens the menu, now the new version's, which prints
`[tm upgraded to v...]`. The sessions keep running, and every attached `tm` reconnects to its
session — unless the new version changed how `tm` talks to its server, when it says so: run `tm`
again there.

`/remote-upgrade` has the machine of every connected namespace do the same to its own `tm`: each
downloads the latest release itself, installs it over the `tm` its server runs from, and restarts
that server from it. Its sessions keep running, and this machine reconnects to it. It is listed
once a namespace of another machine is connected, and leaves this machine's `tm` to
`/self-upgrade`.

- It first asks the machine of each namespace which it is, so one with several namespaces connected
  here is upgraded once, then asks every machine to upgrade, all at the same time. A machine that
  is off is waited for, and a release takes a while to download, so the menu gives way to a line
  with a bar that says how many have answered; `esc` gives up while the machines are still being
  asked which they are, and the upgrades are waited out.
- Each machine upgraded leaves `[tm upgraded <namespace> @ <host> to v...]` in the scrollback, and
  each that wasn't a line that says why: it is off, its `tm` isn't a release, it couldn't write
  next to its `tm`, or its `tm` is from before this command — run `/self-upgrade` there. The header
  counts them, and those on the latest release already.
- The request names neither the release nor where it comes from, so it lets a machine do nothing
  it couldn't already: one let into a namespace has shells on its machine, and could run
  `/self-upgrade` in one.

A `tm` built from a checkout isn't a release, so it is left alone. Where you can't write to the
directory `tm` is in, install the new version the way you installed it, then run
`tm server restart`.

## Settings

`/configure` lists tm's settings, and asks for a new value for the one picked, saying what it is set to
now, which is filled in. `/remote-configure` changes one on the machine of every connected namespace,
as `/remote-upgrade` upgrades them: each machine once, all at the same time, and a line in the
scrollback for each that says how it went, and what it was set to before. When a setting is picked it
asks the machines how they are set, and says that: `now: 2h on web @ devbox, 5m (default) on 3
machines`. The value is filled in when it is the same on all of them. The command is listed once a
namespace of another machine is connected, and leaves this machine's settings to `/configure`.

`/copy-settings` copies how one machine is set to others, any of them in reach. It looks for the
machines as [`/pass-namespaces`](#passing-namespaces) does, up to five machines away, and then asks, a
step at a time, `esc` going back one:

1. Whose settings: this machine's come first.
2. Which of them, in a list that selects several (see [The menu](#the-menu)), each with what it is set
   to. Those changed from their defaults are selected; one that isn't can be, and sets the others back.
3. To which machines, in another. Every one is selected but those out of reach just then.

It is done once: what is changed later, and a machine connected later, take another. A machine that
doesn't take one of the settings still gets the rest, and its line in the scrollback says why.

| Setting         | Default          | What it does                                                        |
| --------------- | ---------------- | ------------------------------------------------------------------- |
| `history-limit` | `500MiB`         | how large a session's [history](#history) may grow                  |
| `idle-timeout`  | `5m`             | how long an unused [connection](#the-connecting-side) is kept       |
| `relay`         | tailcat's relays | [relays of your own](#relays-of-your-own) to share namespaces through |

- A setting holds as soon as it is set: no server restarts, and the sessions that run go by it too,
  but for those an older `tm` started. A lower `history-limit` drops nothing until a session next adds
  to a history that is over it.
- The value `default` sets it back.
- The machine the setting is for checks the value, so one that is wrong, or can't work there,
  changes nothing there, and its line says why. A `tm` from before settings, or one that hasn't the
  setting, says that.
- What is set is kept in `~/.tm/config.json`, only what isn't the default. It can be edited by hand;
  the server reads it when it starts. A value it can't make sense of counts as the default, and one
  of a newer `tm` is kept.
- As with an upgrade, setting another machine's settings gives a machine nothing it couldn't take:
  one let into a namespace has shells there, and could run `tm config set` in one.
- A new setting is an entry in `settings.All` (`pkg/settings`), and a line where tm goes by it. The
  menu, the commands and the requests between machines know only names and values.

## The command line

The menu is for a person. A script, or an agent such as Claude, does the same things with
commands: `tm session ...`, `tm namespace ...`, `tm copy`, `tm port ...`, `tm status`,
`tm upgrade` and `tm config ...`. Each connects to the server, does one thing and leaves; none keeps anything between
runs. Every command of the menu has one, but the two that are about the terminal the menu is in,
`/detach-session` and `/exit`, and a test (`TestMenuCommandsHaveTwins`) fails when one is added to
the menu without.

| Menu                                   | Command line                                         |
| -------------------------------------- | ---------------------------------------------------- |
| `<session name>`                       | `tm session attach`                                  |
| `/new-session`                         | `tm session new`                                     |
| `/rename-session`, `/kill-session`     | `tm session rename`, `kill`                          |
| `/history`, `/export-history`          | `tm session read`                                    |
| `/clear-history`                       | `tm session clear`                                   |
| `/inspect-session`                     | `tm session inspect`                                 |
| typing in a session, and watching it   | `tm session send`, `key`, `wait`                     |
| `/use-namespace`                       | `-n`, `TM_NAMESPACE`, `tm namespace new`             |
| `/rename-namespace`, `/drop-namespace` | `tm namespace rename`, `drop`                        |
| `/inspect-namespace`                   | `tm namespace inspect`                               |
| `/ping`                                | `tm namespace ping`                                  |
| `/share-namespace`                     | `tm namespace share`, `machines`, `remove`, `unshare` |
| `/connect`                             | `tm namespace connect`                               |
| `/pass-namespaces`                     | `tm namespace reach`, `pass`                         |
| `/copy`                                | `tm copy`                                            |
| `/forward-port`                        | `tm port list`, `forward`                            |
| `/status`                              | `tm status`                                          |
| `/self-upgrade`, `/remote-upgrade`     | `tm upgrade`, `tm upgrade --remote`                  |
| `/configure`                           | `tm config list`, `get`, `set`                       |
| `/remote-configure`                    | `tm config list`, `get`, `set`, with `--remote`      |
| `/copy-settings`                       | `tm config copy`                                     |
| `/service`                             | `tm service`, `install`, with `--on`, `uninstall`    |
| `/stop-server`, `/help`                | `tm server stop`, `--help`                           |

- A session is named by its id, the start of its id (4 characters or more), its name, or, where
  two have the same name, the label the lists show: `api (3f2a)`. It is looked for in this
  machine's namespaces and those connected right now, or in the one `-n` names: a name, or the
  start of an id. A name that matches several is an error that lists them.
- `tm session new` lands where `/new-session` would: in `TM_NAMESPACE`, which a session's shell
  has, else the namespace last switched to. `-n` never makes a namespace, as a typo would. Its
  `--cwd` is taken from the directory it is run in, `~` being the home directory, or, for a
  namespace of another machine, from the home directory there, as `tm copy` takes a path of it. A
  directory this machine doesn't have is refused.
- What is wrong with what was asked leaves with status 2: an unknown session, a bad flag.
- A command that lists takes `--json`, as do `tm status`, `tm namespace inspect` and
  `tm session inspect`.

### Typing into a session

`tm session send` types text into a session and `tm session key` presses named keys, without
attaching to it: the session's worker is asked to (`MsgDrive`), as it is asked to kill a session or
to wipe its history. Nothing of what an attached terminal means to the worker is touched, so a
person can be in the same session meanwhile:

- nobody becomes the terminal that typed last, which a `tm` run in the session hands over, nor the
  one whose size the session takes, and nothing is repainted;
- an attach stream would also need the flow control an attached terminal has, and the server keeps
  track of each one.

The text goes in as a paste: its line ends become Enter, and it goes between the paste markers when
the session's program switched bracketed paste on, so a shell runs nothing of it until `--enter`
presses Enter, and an editor takes it whole. Enter comes a moment after a paste, as from a person: a
program may take all there is to read for the paste, as Python's REPL does. The marker that ends a
paste is taken out of the text first, as a terminal takes it out: text holding it would end the
paste there, and what followed would run. Keys are encoded by the worker, which knows the modes the
program set: the arrows follow the cursor-key mode. They go out in the old encoding, also to a
program that asked for the kitty keyboard protocol, which reads both.

The worker writes what is typed outside its lock. Its read loop takes the lock for every chunk the
session prints, so a write that waited under it for the program to read would keep the loop from
reading what the program printed, and a program that prints in answer to what it reads (a line
editor, a REPL, `cat`) would never read on.

`send` and `key` refuse the session they are run in, which would type into the program that ran
them; a session that forwards a port, which has no shell; and text over 128 KiB, since a request is
one frame.

### Waiting

`tm session wait`, and `send` and `key` once they have typed, wait for the session:

- `--for REGEX`: until it prints what matches;
- `--idle DURATION`: until it has printed nothing for that long;
- `--done`: until its command is over;
- `--timeout DURATION`: at most that long, 30 seconds unless said. A wait that ran out leaves with
  status 124, as `timeout` does.

What the session printed meanwhile is written to stdout, so one call runs a command and reads what
came of it: `tm session send api --enter 'go test ./...' --done`.

The worker does the waiting, since it has the session's screen and sees every chunk: nothing is
missed between two looks, and a session of another machine is waited on as one here is. The wait
begins before anything is typed.

- **What was printed since.** A screen is not a stream: lines scroll off it, and a program
  rewrites what is on it. So the wait marks the row the cursor is on when it begins, by a number
  that names the row however far it scrolls — the rows that have left the screen, plus its place
  on it — and what was printed since is the rows from there down: those that left the screen, kept
  as they leave, then those still on it. What was above the cursor can't match, nor what was
  before it on its row. A resize re-wraps the rows, after which the row can't be told: the wait
  then begins at the top of the screen.
- **As lines.** It is matched as plain text, a logical line a line: the rows the terminal wrapped
  are joined, since a session nobody is attached to is 80 columns wide and a match would break at
  the edge, and `^` and `$` are the start and the end of a line.
- **Not the echo.** After something was typed, the line it was typed on is not matched. It shows
  the command, which holds what its output is waited for: `sleep 2; echo done`, waited on for
  `done`, would otherwise match at once. Of text of several lines only the first is known to be
  echo.
- **Full-screen programs.** Inside one, the text is its screen, all of it, since such a program
  paints where it likes; it is matched only once something was printed after the wait began, so
  what the screen showed before doesn't end it.
- **`--done`** is read off the terminal: its foreground process group is the shell's own again,
  and has been for 200ms with nothing printed, which covers the moment a shell takes to start a
  command, and to print its prompt after one, however long that one had printed nothing. It
  needs no pattern, and it works for a command that prints nothing, which `--idle` would take for
  over at once. A command run inside something the shell runs (an ssh, a REPL) is not seen to end.
  Where the group can't be read (Windows) the wait is refused before anything is typed. tm doesn't
  know a command's exit status, which would take the shell's cooperation: have the command print
  it.
- **What is given back** fits a frame: the last 256 KiB of the text, from a line's start, with a
  line on stderr saying so. `tm session read` has the rest.

`tm session read --screen` prints what the session's screen shows now (`MsgView`): a full-screen
program's screen, which the history never has.

A worker from before these requests ignores them, and its session is said to be one an older tm
started, which can be attached but not typed into from a command. An older `tm` on another machine
refuses them as it refuses whatever it doesn't know, which says `tm` there is too old.

### The address, from a command

A namespace's [address](#the-address) is kept as private by the commands as by the menu:

- `tm namespace share` shows one on the same page of its own, on a terminal. It writes it to stdout
  only with `--print`, and is an error with neither, before anything is shared. A
  pipe alone is no sign that a script wants the address: stdout is a pipe for every command an
  agent runs, and the address would stay in its transcript.
- `tm namespace connect` reads the address from stdin, without echo on a terminal, and never takes
  it as an argument, which the shell's history and `ps` would keep.

### The agent skill

`tm skill` prints a `SKILL.md`: instructions for Claude Code, or any agent that reads one, on
running commands in tm's sessions. It is in the repository at `skills/tm/SKILL.md` and inside the
binary, so the skill a `tm` installs describes the commands that `tm` has, and it leaves the flags
to `--help`, which can't go stale. A test checks every command line in it against the commands.

`tm skill install` writes it to `$CLAUDE_CONFIG_DIR/skills/tm`, or `~/.claude/skills/tm`; `--dir`
names another directory of skills, such as a project's `.claude/skills`. An upgrade rewrites a
skill installed in the first place: the release it installed does, run for that
(`tm skill install --refresh`), since the `tm` that upgrades carries the old skill. It rewrites
only a file `tm` wrote, which a line in it says, and adds none.

## Environment variables

| Variable           | What it does                                                         |
| ------------------ | -------------------------------------------------------------------- |
| `TM_HOME`          | where tm keeps its state (default `~/.tm`); one server per home      |
| `TM_RUNTIME`       | where the sockets go (default `/tmp/tm-<uid>`)                       |
| `TM_NAMESPACE`     | the namespace tm opens in, instead of the last one switched to       |
| `TM_DERP_MAP_URL`  | a relay list in place of Tailscale's public relays, on every machine; the `relay` [setting](#settings) needs only one |
| `TM_DIRECT_SERVER` | start the server as tm's own process, not through launchd or systemd |
| `TM_DISK_ACCESS`   | `yes`, `no` or a file holding one: the server's Full Disk Access (tests) |
| `TM_INSTALL_DIR`   | `install.sh`: where to put `tm`                                      |
| `TM_VERSION`       | `install.sh`: the release to install, e.g. `v0.2.0`                  |
