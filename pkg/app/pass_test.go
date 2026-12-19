//go:build unix

package app_test

import (
	"testing"
)

// named gives the test's machines' default namespaces names of their own:
// they are all called after the one machine the test runs on, and each is
// picked in the menu by its name.
func named(envs map[string]*tmEnv) {
	for name, e := range envs {
		e.E(e.client().RenameNamespace(e.ns, name))
	}
}

// connects has e connect the default namespace of each of others.
func (e *tmEnv) connects(others ...*tmEnv) {
	e.Helper()

	for _, o := range others {
		addr, err := o.client().ShareNamespace(o.ns)
		o.E(err)

		_, err = e.client().Connect(addr)
		e.E(err)
	}
}

// A machine takes over, with /pass-namespaces, what a machine it connected
// has connected itself: w, which connected x, finds y's namespace, which only
// x had connected, passes it to itself — the machine listed first — and
// attaches to y's session with x's server stopped.
func TestPassNamespaces(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{"wbox": w, "xbox": x, "yard": y})

	y.spawn("yyy")
	x.connects(y)
	w.connects(x)

	tm := w.start()
	tm.must(menuRow)

	// The machines are asked first, then which is to connect: this one.
	mark := tm.mark()
	tm.write("/pass-namespaces" + keyEnter)
	tm.mustFromRemote(mark, "Pass namespaces to")
	tm.mustScreen("this machine")

	// What x has connected is listed, selected.
	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "Pass to wbox")
	tm.mustScreen("[x] yard")

	// Space deselects it, and enter then has nothing to pass.
	tm.write(" ")
	tm.mustScreen("[ ] yard")
	tm.write(keyEnter)
	tm.mustScreen("nothing is selected")

	// Tab turns selecting by range on, and space selects the range: the row.
	mark = tm.mark()
	tm.write("\t")
	tm.mustScreen("space selects or deselects the range")
	tm.write(" ")
	tm.mustScreen("[x] yard")
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "[tm passed ")
	tm.mustScreen("passed 1 namespace to wbox")

	x.stopTestServer()

	mark = tm.mark()
	tm.write("/use-namespace" + keyEnter)
	tm.mustFrom(mark, "Use namespace")
	tm.write("yard" + keyEnter)
	tm.mustFromRemote(mark, "yyy")

	tm.enterRemote("yyy")
	tm.run("REMOTE")
	tm.mustBeIn("yyy")

	tm.detach()
	tm.waitExit()
}

// A machine passes what it has connected, and a namespace of its own, to
// another it has connected: w, which connected x and y, has x connect y's
// namespace and w's, which x then lists the sessions of itself.
func TestPassToAnotherMachine(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{"wbox": w, "xbox": x, "yard": y})

	w.spawn("wmine")
	y.spawn("yyy")
	w.connects(x, y)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/pass-namespaces" + keyEnter)
	tm.mustFromRemote(mark, "Pass namespaces to")

	// To x: y's namespace is selected, and w's own is listed, to select.
	mark = tm.mark()
	tm.write("xbox" + keyEnter)
	tm.mustFrom(mark, "Pass to xbox")
	tm.mustScreen("[x] yard")
	tm.mustScreen("[ ] wbox")

	tm.write("wbox ")
	tm.mustScreen("[x] wbox")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "passed 2 namespaces to xbox")

	// x has both now, on connections of its own.
	for ns, session := range map[string]string{y.ns: "yyy", w.ns: "wmine"} {
		x.True(gone(func() bool {
			list, _ := x.client().Sessions(ns)

			return len(list) == 1 && list[0].ID == session
		}))
	}

	tm.write(keyEsc)
	tm.waitExit()
}
