# Agent instructions

Guidance for AI coding agents working in this repo.

## Testing

Use [got](github.com/ysmood/got) for testing.

```bash
go test ./...
```

Most of tm's behavior is only observable through a terminal, so `pkg/app` drives the real
binary under a pseudo-terminal. Build those tests on the harness in
`pkg/app/harness_test.go` (`setupTM`, `term`) rather than starting PTYs by hand: it builds
the binary once, gives each test its own `TM_HOME`/`TM_RUNTIME`, and waits for what tm drew
instead of sleeping. Two rules keep the suite fast and non-flaky — never mutate this
process's environment (it forbids parallel tests; hand paths to children through their own
env), and synchronize on output (`term.must`, `term.mustFrom`) rather than on a timer.

Each test's installation gets its own `tm server`, started on demand like a user's, though as a
plain process (`TM_DIRECT_SERVER`, set in `pinEnv`) rather than through launchd or systemd, which
would keep a job loaded per test home. The harness stops it in cleanup (`tm server stop`)
before killing leftover workers — a worker restarts a server that dies without saying Bye.
Create sessions through the server (`e.spawn`, `e.client()`), not by writing records. Tests that
share or connect namespaces run a relay on localhost with `transporttest.Relay` and hand its URL
to tm as `TM_DERP_MAP_URL`, so they need no internet.

## Benchmarks

```bash
go test ./pkg/... -run '^$' -bench . -benchmem
```

They time what the user waits for: `pkg/app` the real binary (opening the menu, a key in it, a key's
echo in a session, attaching, a flood of output), the others the parts of it. Run them before and
after a change to what they cover, `-count 10` of each, and compare with `benchstat`; one by itself
says little, as they depend on the computer. The `round-trips/op` of `BenchmarkFarRequest`
(`pkg/server`) doesn't: it says how often a request to another machine crosses the link, which is
what is waited for over a slow one. More than one, and something waits for an answer it needn't.

## Menu screens

The menu renders inline, never on the alternate screen, and Bubble Tea's inline renderer drops
the top rows of a frame taller than the terminal — they are never drawn, so scrollback can't
reach them either. Keep what the menu draws itself short and bounded (the picker caps its list at
`maxRows` lines, fewer on a terminal too short for the frame that makes (`listRoom`), and a long
input line or status wraps to at most `maxInputRows` or `maxStatusRows`). Within those bounds
nothing is cut: text too long for its place — a path, a file's name, a notice — wraps to the rows
below (`pkg/tui/wrap.go`), in the input line, the list's rows, the header, any line of a box, and
the notices left in the scrollback. Don't truncate; wrap. A box has no sides, only the rules
above, between and below its sections, so the one upright in the list is the dim `|` before each
line a row wraps to (`moreGlyph`): it tells such a line from the next row. Anything whose length
grows with its content or could outgrow a short terminal — `/help`, `/status`,
`/inspect-namespace`, `/history` — is paged instead: the menu quits with the rendered text as its
result (`tui.ActionPage`) and `app` shows it in tm's own pager (`page` in `pkg/app/menu.go`,
`tui.ShowPages` in `pkg/tui/pager.go`), then reopens the menu. tm runs no `less`: many systems
have none. Cover such a page with a test on a short terminal (set `e.rows` before `e.start()`).

A list to pick several rows from is the same picker with `setMulti` (`pkg/tui/picker.go`): it
draws the boxes, takes space to select a row, and says what is selected (`checked`). Don't give a
command rows and keys of its own for it. What makes the user wait on other machines, and can't be
left to finish behind the menu, shows how far it is on a screen of its own (`viewProgress`,
`pkg/tui/pass.go`): two lines, never the menu frozen.

A request that another machine may have to answer is never made while the menu handles a key: ask
with `look`, or `change` for what changes something there, and run any other in a `patient`
command (`pkg/tui/wait.go`). They say what is waited for, with moving dots. `TestMenuNeverStuck`
walks every command and fails on one that blocks.

## Commands

What a person does in the menu, a script or an agent does with a command (`commands.go`, and
`pkg/app` for what each does; "The command line" in `docs/DESIGN.md`). Keep the two in step:

- A command added to the menu gets a twin on the command line, or a place among those with none:
  `TestMenuCommandsHaveTwins` (`skill_test.go`) fails otherwise. What both do lives in one place,
  which the menu calls too (`client.Reach`, `tui.StatusPage`, `runCopy`), not in a copy.
- A command that types into a session or waits on it must not attach to it: it asks the session's
  worker (`MsgDrive`, `MsgView`), so the terminals attached are left alone. And the worker never
  writes to the PTY while it holds its lock.
- `skills/tm/SKILL.md` is what agents learn tm from. A command or a flag it names that changes is
  changed there too; `TestSkillNamesRealCommands` checks each of its command lines.
- A namespace's address is never an argument, and reaches stdout only when asked (`--print`).

## Linting

```bash
go run github.com/ysmood/golangci-lint@latest -v 2.15.0
```

It will use golangci-lint v2.15.0 to lint the project.
