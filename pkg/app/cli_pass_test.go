//go:build unix

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
)

// The machines of these tests, by the names of their namespaces.
const (
	wbox = "wbox"
	xbox = "xbox"
	yard = "yard"
)

// has reports whether this installation has a namespace called name.
func (e *tmEnv) has(name string) bool {
	e.Helper()

	list, err := e.client().Namespaces()
	e.E(err)

	for _, ns := range list {
		if ns.Name == name {
			return true
		}
	}

	return false
}

// `tm namespace reach` lists the machines in reach and what each has
// connected, and `tm namespace pass` has one of them connect what another
// has, as /pass-namespaces does: w, which connected x, finds y's namespace,
// which only x had connected, and passes it to itself; then it passes one of
// its own to x, which shares it, and so only when told to.
func TestNamespaceReachAndPass(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x, yard: y})

	y.spawn("yyy")
	x.connects(y)
	w.connects(x)

	const reach, pass, to = "reach", "pass", "--to"

	var rows []struct {
		Machine   string
		Connected []struct{ Name string }
	}

	w.E(json.Unmarshal([]byte(w.tmRun(cliNamespace, reach, cliJSON)), &rows))
	w.Len(rows, 3)
	w.Eq(rows[0].Machine, ".")
	w.Eq(rows[0].Connected[0].Name, xbox)
	w.Eq(rows[1].Machine, xbox)
	w.Eq(rows[1].Connected[0].Name, yard)
	w.Eq(rows[2].Machine, xbox+"/"+yard)
	w.Len(rows[2].Connected, 0)

	out := w.tmRun(cliNamespace, reach)
	w.Has(out, "HAS CONNECTED")
	w.Has(out, xbox+"/"+yard)

	w.False(w.has(yard))
	w.Has(w.tmRun(cliNamespace, pass, yard, to, "."), ": passed to "+wbox)
	w.True(w.has(yard))
	w.Has(w.tmRun(cliSession, cliList, cliNS, yard), "yyy")
	w.Has(w.tmRun(cliNamespace, pass, yard, to, "."), wbox+" has it already")

	// One of this machine's own, to x: sharing it is said, not assumed.
	said, code := w.tmFails(cliNamespace, pass, wbox, to, xbox)
	w.Eq(code, 2)
	w.Has(said, "is this machine's own, and passing it shares it: say so with --own")
	x.False(x.has(wbox))

	w.Has(w.tmRun(cliNamespace, pass, "--own", wbox, to, xbox), wbox+": passed to "+xbox)
	x.True(x.has(wbox))

	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		// w has y's namespace itself now, so y is reached by it.
		{[]string{cliNamespace, pass, yard, to, "elsewhere"}, 2, `no machine "elsewhere" in reach: there is ., xbox, yard`},
		{[]string{cliNamespace, pass, "nothing", to, "."}, 2, `no namespace "nothing" in reach`},
		{[]string{cliNamespace, pass, to, "."}, 2, "tm namespace pass takes <namespace>..."},
		{[]string{cliNamespace, pass, yard}, 2, `Required flag "to" not set`},
		{[]string{cliNamespace, pass, yard, to, yard}, 1, "it is that machine's own"},
	} {
		said, code := w.tmFails(c.args...)
		w.Desc("%q: %s", c.args, said).Eq(code, c.code)
		w.Has(said, c.says)
	}
}

// `tm status` prints what /status pages, as plain text where nobody draws it,
// and as what the server said for a script.
func TestStatusCommand(t *testing.T) {
	e := setupTM(t)
	work := e.namespace(nsWork)
	e.spawn(sessA, sessB)

	_, err := e.client().CreateSession(proto.CreateSession{ID: "ccc", NS: work, Name: "ccc", Shell: testShell})
	e.E(err)

	const status = "status"

	out := e.tmRun(status)
	e.Has(out, "tm - status")
	e.Has(out, "3 running, 2 in ")
	e.Has(out, sessA)
	e.False(strings.Contains(out, "ccc"))
	e.False(strings.Contains(out, "\x1b"))

	e.Has(e.tmRun(status, cliNS, nsWork), "3 running, 1 in "+nsWork)
	e.Has(e.tmRun(status, cliNS, "*"), "Sessions in all namespaces")

	var st proto.Status

	e.E(json.Unmarshal([]byte(e.tmRun(status, cliJSON)), &st))
	e.Eq(st.Sessions, 3)
	e.Eq(st.Namespaces, 2)
	e.Len(st.Rows, 2)
	e.Gt(st.ServerPID, 0)

	// On a short terminal it is drawn, and all of it is there to scroll back to.
	e.rows = 8

	tm := e.startCmd(e.bin, status)
	tm.must("tm - status")
	tm.must(sessB)
	tm.waitExit()
	e.Has(tm.out.String(), "\x1b[")
}

// `tm upgrade` and `tm upgrade --remote` do what /self-upgrade and
// /remote-upgrade do: a tm built from the checkout, as the tests' is, is no
// release, so each machine says so and is left alone.
func TestUpgradeCommandDevBuild(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w := x.otherHome()
	w.useRelay(opt)

	const desk, rack = "desk", "rack"

	named(map[string]*tmEnv{desk: w, rack: x})

	x.spawn("xxx")

	const upgrade, remote = "upgrade", "--remote"

	said, code := w.tmFails(upgrade, remote)
	w.Eq(code, 1)
	w.Has(said, "no namespace of another machine is connected")

	w.connects(x)

	said, code = w.tmFails(upgrade)
	w.Eq(code, 1)
	w.Has(said, "tm upgrade: this tm isn't a release build")

	for _, args := range [][]string{{upgrade, remote}, {upgrade, remote, rack}} {
		said, code = w.tmFails(args...)
		w.Eq(code, 1)
		w.Has(said, rack+" @ ")
		w.Has(said, "not upgraded: tm there isn't a release build")
		w.Has(said, "tm upgrade: 1 not upgraded")
	}

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{upgrade, rack}, "namespaces are named with --remote"},
		{[]string{upgrade, remote, desk}, "is this machine's: plain tm upgrade upgrades this one"},
		{[]string{upgrade, remote, "nothing"}, `no namespace "nothing"`},
	} {
		said, code = w.tmFails(c.args...)
		w.Desc("%q: %s", c.args, said).Eq(code, 2)
		w.Has(said, c.says)
	}

	// x's server was left running: its session is still there.
	w.Has(w.tmRun(cliSession, cliList, cliNS, rack), "xxx")
}
