//go:build unix

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/store"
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
	tm.write("/inspect" + keyEnter)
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
