//go:build unix

package app_test

import (
	"strings"
	"testing"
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
// rotate cuts off a machine let in, and unshare stops the sharing.
func TestNamespaceShareAndConnect(t *testing.T) {
	a := setupTM(t)
	opt := a.withRelay(t)

	b := a.otherHome()
	b.useRelay(opt)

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
	a.Has(drawn[enter:leave], "\r\n"+addr+"\r\n")
	a.False(strings.Contains(drawn[:enter]+drawn[leave:], addr))

	// A new address: the machine that was let in is cut off.
	rotated := strings.TrimSpace(a.tmRun(cliNamespace, "rotate", lab, printIt))
	a.Neq(rotated, addr)
	a.Gt(len(rotated), 20)
	b.True(waitLong(func() bool { return b.stateOf(a.ns) != "" }))

	a.tmRun(cliNamespace, "unshare", lab)
	a.False(a.shared(a.ns))

	said, code = a.tmFails(cliNamespace, "rotate", lab, printIt)
	a.Eq(code, 1)
	a.Has(said, "tm namespace rotate: ")
}
