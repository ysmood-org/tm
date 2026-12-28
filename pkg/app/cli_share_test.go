//go:build unix

package app_test

import (
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
)

// shared reports whether this installation shares namespace id.
func (e *tmEnv) shared(id string) bool {
	e.Helper()

	list, err := e.client().Namespaces()
	e.E(err)

	for _, ns := range list {
		if ns.ID == id {
			return ns.Shared
		}
	}

	return false
}

// `tm namespace share` shows a namespace's address as privately as the menu
// does — on a page that leaves nothing behind, or on stdout only when asked —
// and `tm namespace connect` takes it from stdin, never as an argument.
// `machines` lists the machines let in, remove cuts off those named, and unshare
// stops the sharing.
func TestNamespaceShareAndConnect(t *testing.T) {
	a := setupTM(t)
	opt := a.withRelay(t)

	const laptop = "laptop" // what b says it is called: what its default namespace is

	b := a.otherHome()
	b.useRelay(opt)
	b.E(b.client().RenameNamespace(b.ns, laptop))

	a.spawn(theirs)
	a.E(a.client().RenameNamespace(a.ns, lab))

	const share, printIt = "share", "--print"

	// With no terminal and nobody asking for the address, nothing is shared.
	said, code := a.tmFails(cliNamespace, share, lab)
	a.Eq(code, 2)
	a.Has(said, "--print writes it to stdout instead")
	a.False(a.shared(a.ns))

	addr := strings.TrimSpace(a.tmRun(cliNamespace, share, lab, printIt))
	a.True(a.shared(a.ns))
	a.Gt(len(addr), 20)
	a.False(strings.ContainsAny(addr, " \n"))

	said, code = b.tmFails(cliNamespace, "connect", addr)
	b.Eq(code, 2)
	b.Has(said, "unknown argument")

	said, code = b.tmFails(cliNamespace, "connect")
	b.Eq(code, 2)
	b.Has(said, "no address: it is read from stdin")

	b.Eq(strings.TrimSpace(b.tmStdin(addr+"\n", cliNamespace, "connect")), a.ns)
	b.Has(b.tmRun(cliSession, cliList, cliNS, lab), theirs)
	b.Has(b.tmRun(cliNamespace, cliList), "of ")

	// On a terminal the address is on a page of its own, in the alternate
	// screen: nothing of it is left on the terminal once a key closes the page.
	tm := a.startCmd(a.bin, cliNamespace, share, lab)
	tm.must("next 3 minutes")
	tm.must("Press any key")
	tm.write(keyEnter)
	tm.waitExit()

	drawn := tm.out.String()
	enter, leave := strings.Index(drawn, "\x1b[?1049h"), strings.LastIndex(drawn, "\x1b[?1049l")
	a.Gt(enter, -1)
	a.Gt(leave, enter)

	next := shownAddress(drawn[enter:leave])
	a.Neq(next, "")
	a.Neq(next, addr) // which let b in, and lets in no other
	a.False(strings.Contains(drawn[:enter]+drawn[leave:], next))

	const machines, remove = "machines", "remove"

	a.Has(a.tmRun(cliNamespace, machines, lab), laptop)
	a.Has(a.tmRun(cliNamespace, machines, lab, "--json"), `"connected": true`)

	said, code = a.tmFails(cliNamespace, remove, lab)
	a.Eq(code, 2)
	a.Has(said, "takes <namespace> <machine>...")

	said, code = a.tmFails(cliNamespace, remove, lab, "elsewhere")
	a.Eq(code, 2)
	a.Has(said, "no machine \"elsewhere\" was let in")

	a.tmRun(cliNamespace, remove, lab, laptop)
	a.Eq(a.tmRun(cliNamespace, machines, lab), "")
	b.True(waitLong(func() bool {
		// It is told, or refused, when it was asking something just then.
		state := b.stateOf(a.ns)

		return strings.HasSuffix(state, proto.ByeRemoved) || strings.HasSuffix(state, proto.ByeNotLetIn)
	}))

	a.tmRun(cliNamespace, "unshare", lab)
	a.False(a.shared(a.ns))

	said, code = a.tmFails(cliNamespace, machines, lab)
	a.Eq(code, 1)
	a.Has(said, "the namespace isn't shared")
}
