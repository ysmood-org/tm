//go:build unix

package app_test

import (
	"testing"

	"github.com/ysmood/tm/pkg/proto"
)

// A machine that connected another's namespace takes over, with
// /import-namespaces, what that one has connected itself and is selected in
// the list of it: w, which connected x, lists the session of y, which only x
// had connected — and attaches to it with x's server stopped.
func TestImportNamespaces(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	y.spawn("yyy")

	addr, err := y.client().ShareNamespace(y.ns)
	y.E(err)

	_, err = x.client().Connect(addr)
	x.E(err)

	addr, err = x.client().ShareNamespace(x.ns)
	x.E(err)

	_, err = w.client().Connect(addr)
	w.E(err)

	tm := w.startInNS(proto.AllNamespaces)
	tm.must(menuRow)

	// What x has connected is listed, selected.
	mark := tm.mark()
	tm.write("/import-namespaces" + keyEnter)
	tm.mustFromRemote(mark, "Import from ")
	tm.mustScreen("[x] ")

	// Space deselects it, and enter then has nothing to import.
	tm.write(" ")
	tm.mustScreen("[ ] ")
	tm.write(keyEnter)
	tm.mustScreen("nothing is selected")

	// Tab turns selecting by range on, and space selects the range: the row.
	mark = tm.mark()
	tm.write("\t")
	tm.mustScreen("space selects or deselects the range")
	tm.write(" ")
	tm.mustScreen("[x] ")
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "[tm imported ")
	tm.mustScreen("imported 1 namespace from ")
	tm.mustFromRemote(mark, "yyy  (")

	x.stopTestServer()

	tm.enterRemote("yyy")
	tm.run("REMOTE")
	tm.mustBeIn("yyy")

	tm.detach()
	tm.waitExit()
}
