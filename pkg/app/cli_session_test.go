//go:build unix

package app_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
)

// Words of the command line the tests type again and again.
const (
	cliSession = "session"
	cliList    = "list"
	cliNew     = "new"
	cliJSON    = "--json"
	cliNS      = "-n"

	sessA = "aaa"
	sessB = "bbb"
	// site is what the tests rename a session to.
	site = "site"
)

// tmFails runs tm with args, which it must refuse, and returns what it said and
// the status it left with.
func (e *tmEnv) tmFails(args ...string) (string, int) {
	e.Helper()

	return e.tmFailsWith("", args...)
}

// tmFailsWith is tmFails with input for tm to read from stdin.
func (e *tmEnv) tmFailsWith(input string, args ...string) (string, int) {
	e.Helper()

	cmd := exec.Command(e.bin, args...)
	cmd.Env = e.env
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError

	if !errors.As(err, &exit) {
		e.Fatalf("%.200q was not refused (%v): %s", args, err, out)
	}

	return string(out), exit.ExitCode()
}

// tmIn is tmRun with extra added to tm's environment.
func (e *tmEnv) tmIn(extra []string, args ...string) string {
	e.Helper()

	cmd := exec.Command(e.bin, args...)
	cmd.Env = append(append([]string{}, e.env...), extra...)
	out, err := cmd.CombinedOutput()
	e.Desc("%s", out).E(err)

	return string(out)
}

// namespace makes a namespace called name and returns its id.
func (e *tmEnv) namespace(name string) string {
	e.Helper()

	ns, err := e.client().CreateNamespace(name)
	e.E(err)

	return ns.ID
}

// `tm session new` starts a session and prints its id; it lands where the
// menu's /new-session would, or where -n says, and -n never makes a namespace.
func TestSessionNew(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	work, play := e.namespace("work"), e.namespace("play")

	at := func(id string) proto.Session {
		e.Helper()

		sess, err := c.Session("", strings.TrimSpace(id))
		e.E(err)

		return sess
	}

	dir := t.TempDir()
	sess := at(e.tmRun(cliSession, cliNew, "--name", "api", "--cwd", dir))
	e.Eq(sess.Name, "api")
	e.Eq(sess.Namespace, e.ns)
	e.Gt(sess.PID, 0)

	// Unnamed, it is named as the menu proposes: after its directory.
	cmd := exec.Command(e.bin, cliSession, cliNew)
	cmd.Env, cmd.Dir = e.env, dir
	out, err := cmd.Output()
	e.E(err)
	e.Has(at(string(out)).Name, lastPart(dir))

	e.Eq(at(e.tmRun(cliSession, cliNew, cliNS, "work")).Namespace, work)
	e.Eq(at(e.tmIn([]string{config.EnvNamespace + "=play"}, cliSession, cliNew)).Namespace, play)

	e.E(e.st.SaveLastNamespace(work))
	e.Eq(at(e.tmRun(cliSession, cliNew)).Namespace, work)

	// A name there is no namespace of is refused, and makes none.
	said, code := e.tmFails(cliSession, cliNew, cliNS, "elsewhere")
	e.Eq(code, 2)
	e.Has(said, `no namespace "elsewhere"`)

	list, err := c.Namespaces()
	e.E(err)
	e.Len(list, 3)
}

// lastPart is the last element of path.
func lastPart(path string) string {
	return path[strings.LastIndex(path, string(os.PathSeparator))+1:]
}

// `tm session list` lists the sessions of the namespace the menu would open in,
// of the one -n names, or of every one; --json has what a script needs.
func TestSessionList(t *testing.T) {
	e := setupTM(t)
	work := e.namespace("work")
	e.spawn(sessA)

	_, err := e.client().CreateSession(proto.CreateSession{ID: sessB, NS: work, Name: sessB, Shell: testShell})
	e.E(err)

	out := e.tmRun(cliSession, cliList)
	e.Has(out, "NAME")
	e.Has(out, sessA)
	e.False(strings.Contains(out, sessB))

	// Alone, `tm session` is the list.
	e.Eq(e.tmRun(cliSession), out)

	out = e.tmRun(cliSession, cliList, cliNS, "work")
	e.Has(out, sessB)
	e.False(strings.Contains(out, sessA))

	var rows []struct {
		ID, Name, Namespace, NamespaceID string
	}

	e.E(json.Unmarshal([]byte(e.tmRun(cliSession, cliList, cliNS, "*", cliJSON)), &rows))
	e.Len(rows, 2)

	for _, r := range rows {
		if r.ID == sessB {
			e.Eq(r.Namespace, "work")
			e.Eq(r.NamespaceID, work)
		}
	}

	// No session is no output, and an empty list for a script.
	e.namespace("empty")
	e.Eq(e.tmRun(cliSession, cliList, cliNS, "empty"), "")
	e.Eq(strings.TrimSpace(e.tmRun(cliSession, cliList, cliNS, "empty", cliJSON)), "[]")
}

// rename, clear and kill do to a session what the menu's commands do, and a
// session is named by its id, the start of it, its name or its label.
func TestSessionRenameClearKill(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	work := e.namespace("work")
	e.spawn(sessA, "abcdef")

	e.tmRun(cliSession, "rename", sessA, site)

	sess, err := c.Session(e.ns, sessA)
	e.E(err)
	e.Eq(sess.Name, site)

	// A name two sessions have is refused, with the labels that tell them apart.
	_, err = c.CreateSession(proto.CreateSession{ID: "zzz111", NS: work, Name: site, Shell: testShell})
	e.E(err)

	said, code := e.tmFails(cliSession, "kill", site)
	e.Eq(code, 2)
	e.Has(said, "session site is ambiguous: site (aaa), site (zzz1)")

	e.tmRun(cliSession, "kill", "site (zzz1)")
	e.tmRun(cliSession, "kill", cliNS, e.ns, site)
	e.tmRun(cliSession, "clear", "abcd")

	list, err := c.Sessions(proto.AllNamespaces)
	e.E(err)
	e.Len(list, 1)
	e.Eq(list[0].ID, "abcdef")
}

// `tm session read` prints the end of a session's history, plain unless asked
// for its colors.
func TestSessionRead(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	tm := e.attachRelay(sessA)
	tm.write(`seq 1 300; printf '\033[31mred\033[0m text\n'` + keyEnter)
	tm.must("red")
	tm.must("text\r\n" + testPrompt)

	out := e.tmRun(cliSession, "read", sessA, "--lines", "4")
	e.Eq(out, "299\n300\nred text\n"+strings.TrimRight(testPrompt, " ")+"\n")

	e.Has(e.tmRun(cliSession, "read", sessA, "--lines", "2", "--color"), "\x1b[31mred")

	all := e.tmRun(cliSession, "read", "--lines", "0", sessA)
	e.Has(all, "\n1\n2\n3\n")
	e.Has(all, "\n300\nred text\n")

	// The default is the last 200 lines: what scrolled off further up is left out.
	out = e.tmRun(cliSession, "read", sessA)
	e.Eq(strings.Count(out, "\n"), 200)
	e.False(strings.Contains(out, "\n50\n"))
}

// `tm session attach` opens tm on a session, with the menu a key away.
func TestSessionAttach(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA, sessB)

	tm := e.startCmd(e.bin, cliSession, "attach", sessA)
	tm.must(enteredMsg)
	tm.must(testPrompt)

	tm.write("echo WHO=$TM_SESSION" + keyEnter)
	tm.must("WHO=" + sessA)

	mark := tm.mark()
	tm.write(keyMenu)
	tm.mustFrom(mark, sessionHint)
	tm.resume()

	// Run in the session's shell, it hands this terminal to the session named.
	mark = tm.mark()
	tm.write(e.bin + " session attach " + sessB + keyEnter)
	tm.mustFrom(mark, switchedMsg)
	tm.mustFrom(mark, testPrompt)
	tm.quiet()

	tm.write("echo WHO=$TM_SESSION" + keyEnter)
	tm.must("WHO=" + sessB)

	tm.detach()
	tm.waitExit()

	said, code := e.tmFails(cliSession, "attach", sessA)
	e.Eq(code, 2)
	e.Has(said, "attach needs a terminal")
}

// What a session command can't make sense of is refused with status 2.
func TestSessionUsage(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{cliSession, "kill", "nope"}, `tm session kill: no session "nope"`},
		{[]string{cliSession, "kill"}, "tm session kill takes <session> (see tm session kill --help)"},
		{[]string{cliSession, "rename", sessA}, "tm session rename takes <session> <name>"},
		{[]string{cliSession, "clear", sessA, cliExtra}, "tm session clear takes <session>"},
		{[]string{cliSession, "read", sessA, "--lines", "-1"}, "--lines takes a number of lines"},
		{[]string{cliSession, cliList, cliExtra}, `tm session list: unknown argument "now"`},
		{[]string{cliSession, "halt"}, `tm session: unknown command "halt"`},
	} {
		said, code := e.tmFails(c.args...)
		e.Desc("%q: %s", c.args, said).Eq(code, 2)
		e.Has(said, c.says)
	}

	// The session is still there.
	_, err := e.client().Session(e.ns, sessA)
	e.E(err)
}
