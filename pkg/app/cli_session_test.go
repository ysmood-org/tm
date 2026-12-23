//go:build unix

package app_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

// A session is called what it was asked to be, whatever the name holds, and one
// not given a name gets one no other session there has. It is named to the
// commands as it is called: after --, when the name starts with a dash.
func TestSessionNewNames(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	dir := t.TempDir()

	newIn := func(args ...string) string {
		e.Helper()

		id := strings.TrimSpace(e.tmRun(append([]string{cliSession, cliNew, "--cwd", dir}, args...)...))

		sess, err := c.Session("", id)
		e.E(err)

		return sess.Name
	}

	first := newIn()
	e.Has(first, lastPart(dir))
	e.Eq(newIn(), first+"-2")
	// An empty name is none.
	e.Eq(newIn("--name", ""), first+"-3")

	for _, name := range []string{"two words", "é かな 🎉", "a/b", "-dash", "api (1)", `"quoted"`} {
		e.Eq(newIn("--name", name), name)

		e.Has(e.tmRun(cliSession, cliList), name)
		e.tmRun(cliSession, "clear", "--", name)
		e.tmRun(cliSession, "kill", "--", name)

		said, code := e.tmFails(cliSession, "kill", "--", name)
		e.Desc("%q: %s", name, said).Eq(code, 2)
		e.Has(said, "no session")
	}

	// The name of one that ended is free again.
	e.tmRun(cliSession, "kill", first)
	e.Eq(newIn(), first)
}

// A directory that is not there, or is a file, starts no session, and leaves
// none behind in the list.
func TestSessionNewNoDirectory(t *testing.T) {
	e := setupTM(t)
	dir := t.TempDir()
	e.put(filepath.Join(dir, "file"), "")

	for _, name := range []string{"gone", "file"} {
		said, code := e.tmFails(cliSession, cliNew, "--cwd", filepath.Join(dir, name))
		e.Desc("%s: %s", name, said).Eq(code, 1)
		e.Has(said, "tm session new: ")
	}

	list, err := e.client().Sessions(proto.AllNamespaces)
	e.E(err)
	e.Len(list, 0)
}

// A name another session of the namespace has, or none, is refused and changes
// nothing; one's own name, and a name a session of another namespace has, are
// fine. The space around a name is no part of it.
func TestSessionRenameNames(t *testing.T) {
	e := setupTM(t)
	c := e.client()
	work := e.namespace("work")
	e.spawn(sessA, sessB)

	_, err := c.CreateSession(proto.CreateSession{ID: "other", NS: work, Name: site, Shell: testShell})
	e.E(err)

	named := func(want string) {
		e.Helper()

		sess, err := c.Session(e.ns, sessA)
		e.E(err)
		e.Eq(sess.Name, want)
	}

	for name, says := range map[string]string{
		sessB: "name already in use: " + sessB, "": "name cannot be empty", "  ": "name cannot be empty",
	} {
		said, code := e.tmFails(cliSession, "rename", sessA, name)
		e.Desc("%q: %s", name, said).Eq(code, 1)
		e.Has(said, says)
		named(sessA)
	}

	e.tmRun(cliSession, "rename", sessA, sessA)
	named(sessA)

	e.tmRun(cliSession, "rename", sessA, site)
	named(site)

	e.tmRun(cliSession, "rename", sessA, "  two words ")
	named("two words")

	// A session still goes by its id, whatever it is called.
	e.tmRun(cliSession, "rename", sessA, "again")
	named("again")
}

// Asked for more lines than there are, `tm session read` prints what there is:
// a session that printed nothing but its prompt has that, and one just cleared
// has nothing until it prints again.
func TestSessionReadShort(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA)

	prompt := strings.TrimSpace(testPrompt)

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo ONE$((40+2))", cliDone)
	e.Eq(e.tmRun(cliSession, "read", sessA, "--lines", "5000"), prompt+" echo ONE$((40+2))\nONE42\n"+prompt+"\n")
	e.Eq(e.tmRun(cliSession, "read", sessA, "--lines", "1"), prompt+"\n")

	e.tmRun(cliSession, "clear", sessA)
	e.Eq(e.tmRun(cliSession, "read", sessA), "")
	e.Eq(e.tmRun(cliSession, "read", sessA, "--lines", "0"), "")

	e.tmRun(cliSession, cliSend, sessA, cliEnter, "echo TWO", cliDone)

	out := e.tmRun(cliSession, "read", sessA)
	e.Has(out, "\nTWO\n")
	e.False(strings.Contains(out, "ONE"))
}

// A program can end the session it runs in, and `tm session attach` run in a
// session refuses to open that session on itself.
func TestSessionCommandsFromInside(t *testing.T) {
	e := setupTM(t)
	e.spawn(sessA, sessB)

	tm := e.attachRelay(sessA)

	mark := tm.mark()
	tm.write(e.bin + " session attach " + sessA + keyEnter)
	tm.mustFrom(mark, "this is session "+sessA+" already")
	tm.run("STILL-HERE")

	mark = tm.mark()
	tm.write(e.bin + " session kill $TM_SESSION" + keyEnter)
	tm.mustFrom(mark, exitedSess)
	tm.mustFrom(mark, menuRow)
	e.True(e.recordGone(sessA))

	tm.enter(sessB)
	tm.must(testPrompt)
	tm.detach()
	tm.waitExit()
}
