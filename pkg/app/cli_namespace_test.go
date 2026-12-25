//go:build unix

package app_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// The namespace commands, and names the tests give namespaces.
const (
	cliNamespace = "namespace"
	nsWork       = "work"
)

// `tm namespace new|rename|drop|list` do what the menu's namespace commands
// do: a dropped namespace's sessions run on in the default one, which can't be
// dropped itself.
func TestNamespaceCommands(t *testing.T) {
	e := setupTM(t)
	c := e.client()

	work := strings.TrimSpace(e.tmRun(cliNamespace, cliNew, nsWork))

	list, err := c.Namespaces()
	e.E(err)
	e.Len(list, 2)

	_, err = c.CreateSession(proto.CreateSession{ID: sessA, NS: work, Name: sessA, Shell: testShell})
	e.E(err)

	out := e.tmRun(cliNamespace, cliList)
	e.Has(out, "SESSIONS")
	e.Has(out, "default")
	e.Has(out, work[:8]+"  "+nsWork)

	// Alone, `tm namespace` is the list.
	e.Eq(e.tmRun(cliNamespace), out)

	var rows []struct {
		ID, Name string
		Default  bool
		Sessions int
	}

	e.E(json.Unmarshal([]byte(e.tmRun(cliNamespace, cliList, cliJSON)), &rows))
	e.Len(rows, 2)

	for _, r := range rows {
		e.Eq(r.Default, r.ID == e.ns)

		if r.ID == work {
			e.Eq(r.Name, nsWork)
			e.Eq(r.Sessions, 1)
		}
	}

	// The menu's /use-namespace lists what was made, under its new name.
	e.tmRun(cliNamespace, "rename", nsWork, "play")

	tm := e.start()
	tm.must(menuRow)
	tm.write(keyCtrlG)
	tm.must("play")
	tm.write(keyCtrlC)
	tm.waitExit()

	// By the start of its id, too.
	e.tmRun(cliNamespace, "drop", work[:6])

	sess, err := c.Session("", sessA)
	e.E(err)
	e.Eq(sess.Namespace, e.ns)
	e.Gt(sess.PID, 0)

	list, err = c.Namespaces()
	e.E(err)
	e.Len(list, 1)

	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{cliNamespace, "drop", e.ns}, 1, "the default namespace can't be dropped"},
		{[]string{cliNamespace, "drop", "play"}, 2, `no namespace "play"`},
		{[]string{cliNamespace, "rename", "play"}, 2, "tm namespace rename takes <namespace> <name>"},
		{[]string{cliNamespace, cliNew}, 2, "tm namespace new takes <name>"},
		{[]string{cliNamespace, "use"}, 2, `tm namespace: unknown command "use"`},
	} {
		said, code := e.tmFails(c.args...)
		e.Desc("%q: %s", c.args, said).Eq(code, c.code)
		e.Has(said, c.says)
	}
}

// Names of namespaces: one there is already, none, and the one that means every
// namespace are refused; any other is the namespace's, less the space around it,
// and names it to every command.
func TestNamespaceNames(t *testing.T) {
	e := setupTM(t)
	work := e.namespace(nsWork)

	const taken, invalid = "already in use: " + nsWork, "invalid namespace name"

	for name, says := range map[string]string{
		nsWork: taken, " " + nsWork + " ": taken, "": invalid, "  ": invalid, "*": invalid,
	} {
		said, code := e.tmFails(cliNamespace, cliNew, name)
		e.Desc("new %q: %s", name, said).Eq(code, 1)
		e.Has(said, says)

		// Renaming another to it is refused just so.
		said, code = e.tmFails(cliNamespace, "rename", e.ns, name)
		e.Desc("rename %q: %s", name, said).Eq(code, 1)
		e.Has(said, says)
	}

	// Its own name is no other's.
	e.tmRun(cliNamespace, "rename", nsWork, nsWork)

	for _, name := range []string{"my project", "é かな", "a/b"} {
		e.tmRun(cliNamespace, "rename", work, name)
		e.Has(e.tmRun(cliNamespace, cliList), name)

		id := strings.TrimSpace(e.tmRun(cliSession, cliNew, cliNS, name))

		sess, err := e.client().Session("", id)
		e.E(err)
		e.Eq(sess.Namespace, work)
	}
}

// Sessions of one name that a dropped namespace brings together stay apart: each
// keeps running, and is told from the other by its label.
func TestNamespaceDropSameNames(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	work := e.namespace(nsWork)

	for _, req := range []proto.CreateSession{{ID: "aaaa1111", NS: e.ns}, {ID: "bbbb2222", NS: work}} {
		req.Name, req.Shell = site, testShell

		_, err := c.CreateSession(req)
		e.E(err)
	}

	e.tmRun(cliSession, "clear", cliNS, nsWork, site)
	e.tmRun(cliNamespace, "drop", nsWork)

	said, code := e.tmFails(cliSession, "clear", site)
	e.Eq(code, 2)
	e.Has(said, "session site is ambiguous: site (aaaa), site (bbbb)")

	e.Has(e.tmRun(cliSession, cliSend, "site (bbbb)", cliEnter, "echo WHO=$TM_SESSION", cliDone), "WHO=bbbb2222\n")
	e.tmRun(cliSession, "rename", "site (bbbb)", "other")
	e.tmRun(cliSession, "kill", site)

	list, err := c.Sessions(e.ns)
	e.E(err)
	e.Len(list, 1)
	e.Eq(list[0].ID, "bbbb2222")

	// Dropped once, it is there no more.
	said, code = e.tmFails(cliNamespace, "drop", nsWork)
	e.Eq(code, 2)
	e.Has(said, `no namespace "work"`)
}

// What is no address adds no namespace.
func TestNamespaceConnectNoAddress(t *testing.T) {
	e := setupTM(t)

	for _, blank := range []string{"", "\n", "  \n"} {
		said, code := e.tmFailsWith(blank, cliNamespace, "connect")
		e.Desc("%q: %s", blank, said).Eq(code, 2)
		e.Has(said, "no address: it is read from stdin")
	}

	said, code := e.tmFailsWith("not-an-address\n", cliNamespace, "connect")
	e.Desc("%s", said).Eq(code, 1)
	e.Has(said, "tm namespace connect: ")

	list, err := e.client().Namespaces()
	e.E(err)
	e.Len(list, 1)
}

// `tm namespace ping` pings the machines of the connected namespaces, as /ping
// does, and fails when one of them doesn't answer.
func TestNamespacePing(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x, yard: y})

	const ping = "ping"

	said, code := w.tmFails(cliNamespace, ping)
	w.Eq(code, 1)
	w.Has(said, "no namespace of another machine is connected")

	w.connects(x, y)

	for _, args := range [][]string{{cliNamespace, ping}, {cliNamespace, ping, "*"}} {
		out := w.tmRun(args...)
		w.Has(out, "ROUND TRIP")
		w.Has(out, xbox)
		w.Has(out, yard)
		w.Eq(strings.Count(out, " via "), 2)
	}

	var one []struct {
		Name, Path, Error string
		RTT               time.Duration
	}

	w.E(json.Unmarshal([]byte(w.tmRun(cliNamespace, ping, xbox, cliJSON)), &one))
	w.Len(one, 1)
	w.Eq(one[0].Name, xbox)
	w.Gt(one[0].RTT, time.Duration(0))
	w.Eq(one[0].Error, "")

	said, code = w.tmFails(cliNamespace, ping, wbox)
	w.Eq(code, 2)
	w.Has(said, "is this machine's: there is no other to ping")

	// `tm status` connects none of them, whichever it is asked about: with the
	// server started anew they stay as they are until something needs them.
	w.stopTestServer()

	for _, args := range [][]string{{cliStatus}, {cliStatus, cliNS, xbox}, {cliStatus, cliNS, "*"}, {cliStatus}} {
		out := w.tmRun(args...)
		w.Desc("%q: %s", args, out).Eq(strings.Count(out, " idle "), 2)
	}

	w.Has(w.tmRun(cliStatus, cliNS, xbox), "not known: idle")

	// Once pinged, it says what that came to.
	w.tmRun(cliNamespace, ping)
	w.Eq(strings.Count(w.tmRun(cliStatus), " via "), 2)

	y.stopTestServer()

	said, code = w.tmFails(cliNamespace, ping)
	w.Eq(code, 1)
	w.Has(said, "no: namespace "+yard+" is offline")
	w.Has(said, "1 of 2 didn't answer")
}

// The page of /ping changes by itself while it is looked at: a machine that goes
// away is said to, and one that is back too, with no key pressed.
func TestPingPageUpdates(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w, y := x.otherHome(), x.otherHome()
	w.useRelay(opt)
	y.useRelay(opt)

	named(map[string]*tmEnv{wbox: w, xbox: x, yard: y})
	w.connects(x, y)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/ping" + keyEnter)
	tm.mustFrom(mark, "every one: 2 namespaces")
	tm.write(keyEnter)
	tm.mustScreen("2 of 2 answer, pinged every 2s")

	y.stopTestServer()
	tm.mustScreen("1 of 2 answer")
	tm.mustScreen("no: namespace " + yard + " is offline")

	y.startServer()
	tm.mustScreen("2 of 2 answer")

	tm.write("q")
	tm.mustScreen("Ping namespace:")
	tm.write(keyCtrlC)
	tm.waitExit()
}
