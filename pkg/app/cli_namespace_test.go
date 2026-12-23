//go:build unix

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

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
