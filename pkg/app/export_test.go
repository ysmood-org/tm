//go:build unix

package app_test

import (
	"testing"

	"github.com/ysmood/tm/pkg/proto"
)

// A machine has one it connected connect, with /export-namespaces, what it
// has connected of another: w, which connected x and y, exports y's
// namespace to x, which then lists y's session itself.
func TestExportNamespaces(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	y.spawn("yyy")

	// Their default namespaces are called the same, after the one machine the
	// test runs on: named apart, each can be picked by its name.
	x.E(x.client().RenameNamespace(x.ns, "xbox"))
	y.E(y.client().RenameNamespace(y.ns, "yard"))

	for _, shared := range []*tmEnv{x, y} {
		addr, err := shared.client().ShareNamespace(shared.ns)
		shared.E(err)

		_, err = w.client().Connect(addr)
		w.E(err)
	}

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/export-namespaces" + keyEnter)
	tm.mustFrom(mark, "Export namespaces to")
	tm.write("xbox" + keyEnter)
	tm.mustFromRemote(mark, "Export to xbox")
	tm.mustScreen("[x] yard")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(mark, "[tm exported ")
	tm.mustScreen("exported 1 namespace to xbox")

	// x has it now, on a connection of its own.
	x.True(gone(func() bool {
		list, _ := x.client().Sessions(y.ns)

		return len(list) == 1 && list[0].ID == "yyy"
	}))

	far, err := x.client().Namespaces()
	x.E(err)

	names := map[string]proto.Namespace{}
	for _, ns := range far {
		names[ns.ID] = ns
	}

	x.True(names[y.ns].IsRemote())

	tm.write(keyEsc)
	tm.waitExit()
}
