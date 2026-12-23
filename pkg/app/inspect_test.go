//go:build unix

package app_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/store"
)

// /inspect-namespace pages how a namespace of another machine is doing, which
// is connected for it, and its session there. On a terminal shorter than the
// page the rest is a scroll away. Quitting less returns to the menu.
func TestInspectNamespacePage(t *testing.T) {
	a, b, addr := sharedPair(t)
	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err := b.client().Connect(addr)
	b.E(err)

	b.env = append(b.env, pagerEnv)
	b.rows = 12

	tm := b.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/inspect-namespace" + keyEnter)
	tm.mustFrom(mark, "Inspect namespace: ")

	mark = tm.mark()
	tm.write(lab + keyEnter)
	tm.mustFromRemote(mark, "tm - namespace")
	tm.mustFrom(mark, "round trip")

	mark = tm.mark()
	tm.write("G") // less: to the end
	tm.mustFrom(mark, "aaa")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, menuRow)

	tm.write(keyEsc)
	tm.waitExit()
}

// `tm namespace inspect` prints what /inspect-namespace pages, or JSON for a
// script, never with the namespace's address. That a namespace can't be
// reached is what it says, not an error.
func TestNamespaceInspectCommand(t *testing.T) {
	a, b, addr := sharedPair(t)
	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err := b.client().Connect(addr)
	b.E(err)

	const inspect = "inspect"

	out := a.tmRun(cliNamespace, inspect, lab)
	a.Has(out, "Namespace "+lab)
	a.Has(out, "this one")
	a.Has(out, "yes, it can't be dropped")
	a.Has(out, "1 running")
	a.Has(out, "aaa")
	a.False(strings.Contains(out, "\x1b"))

	out = b.tmRun(cliNamespace, inspect, lab)
	// A long hostname, as a CI machine's, wraps.
	b.Has(strings.Join(strings.Fields(out), ""), store.HostName())
	b.Has(out, "connected")
	b.Has(out, " via ")
	b.Has(out, "1 running")
	b.Has(out, "aaa")
	b.False(strings.Contains(out, addr))

	for _, row := range []string{"round trip", "relay", "traffic"} {
		b.Has(out, "\n  "+row+" ")
	}

	// The machine sharing it says who is connected.
	out = a.tmRun(cliNamespace, inspect, lab)
	a.Has(out, "1 machine, 1 connected")
	a.Has(out, "Connected machines")
	a.False(strings.Contains(out, addr))

	out = b.tmRun(cliNamespace, inspect, a.ns, cliJSON)
	b.False(strings.Contains(out, addr))

	var n client.Inspection

	b.E(json.Unmarshal([]byte(out), &n))
	b.Eq(n.ID, a.ns)
	b.Eq(n.Name, lab)
	b.Eq(n.Host, store.HostName())
	b.Eq(n.State, "")
	b.Neq(n.Via, "")
	b.Len(n.Sessions, 1)
	b.Gt(n.Disk, int64(0))

	a.E(a.client().UnshareNamespace(a.ns))
	b.True(waitLong(func() bool { return strings.HasPrefix(b.stateOf(a.ns), "offline") }))

	out = b.tmRun(cliNamespace, inspect, lab)
	b.Has(out, "offline")
	b.Has(out, "not known: its machine can't be reached")

	said, code := b.tmFails(cliNamespace, inspect, "nothing")
	b.Eq(code, 2)
	b.Has(said, `no namespace "nothing"`)
}

// On the main menu Ctrl-R renames the session the cursor is on, and Ctrl-I, the
// byte of Tab, pages how it is doing.
func TestHighlightedSessionKeys(t *testing.T) {
	e := setupTM(t)
	e.env = append(e.env, pagerEnv)
	e.spawn("aaa")

	tm := e.start()
	tm.must(renameRow)

	mark := tm.mark()
	tm.write("\x12")
	tm.mustFrom(mark, renameTo)

	tm.write("-zzz" + keyEnter)
	tm.mustFrom(mark, "aaa -> aaa-zzz")

	mark = tm.mark()
	tm.write("\t")
	tm.mustFrom(mark, "tm - session")
	tm.mustFrom(mark, "disk usage")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, renameRow)
}

// /inspect-session pages how a session is doing, on a terminal shorter than
// the page too. Quitting less returns to the menu.
func TestInspectSessionPage(t *testing.T) {
	e := setupTM(t)
	e.env = append(e.env, pagerEnv)
	e.rows = 12
	pid := strconv.Itoa(e.spawn("alpha"))

	tm := e.start()
	tm.must("alpha")

	mark := tm.mark()
	tm.write("/inspect-session" + keyEnter)
	tm.mustFrom(mark, "Inspect session: ")

	mark = tm.mark()
	tm.write("alpha" + keyEnter)
	tm.mustFrom(mark, "tm - session")

	mark = tm.mark()
	tm.write("G") // less: to the end
	tm.mustFrom(mark, "worker pid "+pid)
	tm.mustFrom(mark, "disk usage")

	mark = tm.mark()
	tm.write("q")
	tm.mustFrom(mark, menuRow)

	tm.write(keyEsc)
	tm.waitExit()
}

// `tm session inspect` prints what /inspect-session pages, or JSON for a
// script.
func TestSessionInspectCommand(t *testing.T) {
	e := setupTM(t)
	pid := e.spawn("alpha")

	const inspect = "inspect"

	out := e.tmRun(cliSession, inspect, "alpha")
	e.Has(out, "Session alpha")
	e.Has(out, "running")
	e.Has(out, "this one")
	e.Has(out, "worker pid "+strconv.Itoa(pid))
	e.Has(out, "disk usage")
	e.False(strings.Contains(out, "\x1b"))

	var s client.SessionInspection

	e.E(json.Unmarshal([]byte(e.tmRun(cliSession, inspect, "alpha", cliJSON)), &s))
	e.Eq(s.ID, "alpha")
	e.Eq(s.Label, "alpha")
	e.Eq(s.Namespace, e.ns)
	e.Eq(s.PID, pid)
	e.Gt(s.ShellPID, 0)
	e.Eq(s.Host, "")

	said, code := e.tmFails(cliSession, inspect, "nothing")
	e.Eq(code, 2)
	e.Has(said, `no session "nothing"`)
}
