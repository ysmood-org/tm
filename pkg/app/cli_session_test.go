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
	cliStatus  = "status"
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
	// An empty name is none, and so is one that is only space.
	e.Eq(newIn("--name", ""), first+"-3")
	e.Eq(newIn("--name", "  "), first+"-4")
	e.Eq(newIn("--name", " spaced "), "spaced")

	// One that would break the list it is shown in is refused, and starts nothing.
	for _, name := range []string{"a\nb", "\x1b[31mred", "a\tb"} {
		said, code := e.tmFails(cliSession, cliNew, "--cwd", dir, "--name", name)
		e.Desc("%q: %s", name, said).Eq(code, 1)
		e.Has(said, "name cannot hold a line break or another control character")
	}

	list, err := c.Sessions(e.ns)
	e.E(err)
	e.Len(list, 5)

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

// --cwd is a directory as any command takes one: a relative one is from where tm
// is run, not from where its server is, and "~" is the home directory also where
// the shell left it as it is.
func TestSessionNewCwd(t *testing.T) {
	e := setupTM(t)

	home, err := filepath.EvalSymlinks(e.shortDir())
	e.E(err)
	e.E(os.MkdirAll(filepath.Join(home, "proj", "my pkg"), 0o755))

	e.env = append(e.env, "HOME="+home)
	proj := filepath.Join(home, "proj")

	for _, c := range []struct{ cwd, want, name string }{
		{"", proj, lastPart(home) + "/proj"},
		{".", proj, lastPart(home) + "/proj-2"},
		{"..", home, ""},
		{"my pkg", filepath.Join(proj, "my pkg"), "proj/my pkg"},
		{"./my pkg/", filepath.Join(proj, "my pkg"), "proj/my pkg-2"},
		{proj + "//my pkg/", filepath.Join(proj, "my pkg"), "proj/my pkg-3"},
		{"~", home, ""},
		{"~/proj/", proj, lastPart(home) + "/proj-3"},
	} {
		cmd := exec.Command(e.bin, cliSession, cliNew, "--cwd", c.cwd)
		cmd.Env, cmd.Dir = e.env, proj
		out, err := cmd.CombinedOutput()
		e.Desc("%q: %s", c.cwd, out).E(err)

		id := strings.TrimSpace(string(out))

		sess, err := e.st.GetSession(id)
		e.E(err)
		e.Desc("%q", c.cwd).Eq(sess.Cwd, c.want)

		if c.name != "" {
			e.Desc("%q", c.cwd).Eq(sess.Name, c.name)
		}

		// Its shell is there, not only its record.
		e.Desc("%q", c.cwd).Has(e.tmRun(cliSession, cliSend, id, cliEnter, "echo AT=$(pwd)", cliDone), "AT="+c.want+"\n")
	}
}

// On another machine --cwd is a directory there, one that starts nowhere being
// from its home directory. One it doesn't have is left for that of the
// namespace's last session, or, when that is gone, for the home directory.
func TestSessionNewCwdElsewhere(t *testing.T) {
	a := setupTM(t)

	home, err := filepath.EvalSymlinks(a.shortDir())
	a.E(err)

	proj, last := filepath.Join(home, "proj"), filepath.Join(home, "last")
	a.E(os.Mkdir(proj, 0o755))
	a.E(os.Mkdir(last, 0o755))

	// Before the server starts: it is what says where home is.
	a.env = append(a.env, "HOME="+home)
	opt := a.withRelay(t)

	b := a.otherHome()
	b.useRelay(opt)

	addr, err := a.client().ShareNamespace(a.ns)
	a.E(err)
	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err = b.client().Connect(addr)
	b.E(err)

	starts := func(cwd, want string) string {
		b.Helper()

		id := strings.TrimSpace(b.tmRun(cliSession, cliNew, cliNS, lab, "--cwd", cwd))

		sess, err := a.st.GetSession(id)
		a.E(err)
		a.Desc("%q", cwd).Eq(sess.Cwd, want)

		return id
	}

	// No session yet to start beside.
	starts("nowhere", home)
	starts("proj", proj)
	starts("~/proj/", proj)
	starts("~", home)
	id := starts(last, last)
	starts("nowhere", last)

	b.tmRun(cliSession, "kill", cliNS, lab, id)
	a.E(os.RemoveAll(last))
	starts("", home)
}

// A directory that is not there, or is a file, starts no session, says so, and
// leaves none behind in the list. Nor does tm run where the directory it is run
// in was deleted.
func TestSessionNewNoDirectory(t *testing.T) {
	e := setupTM(t)
	dir := t.TempDir()
	e.put(filepath.Join(dir, "file"), "")

	for name, says := range map[string]string{
		"gone": "no such directory: ", "file": "not a directory: ", "file/x": "no such directory: ",
	} {
		said, code := e.tmFails(cliSession, cliNew, "--cwd", filepath.Join(dir, name))
		e.Desc("%s: %s", name, said).Eq(code, 1)
		e.Has(said, "tm session new: "+says+filepath.Join(dir, name))
	}

	// One that can't be entered; to root any can.
	if os.Getuid() != 0 {
		locked := filepath.Join(dir, "locked")
		e.E(os.Mkdir(locked, 0))

		said, code := e.tmFails(cliSession, cliNew, "--cwd", locked)
		e.Desc("%s", said).Eq(code, 1)
		e.Has(said, "permission denied: "+locked)
	}

	cmd := exec.Command(testShell, "-c", `mkdir "$1" && cd "$1" && rmdir "$1" && exec "$2" session new`,
		"sh", filepath.Join(dir, "deleted"), e.bin)
	cmd.Env = e.env
	out, err := cmd.CombinedOutput()
	e.Desc("%s", out).Err(err)

	list, err := e.client().Sessions(proto.AllNamespaces)
	e.E(err)
	e.Len(list, 0)
}

// Sessions started at once in one directory, as a script starts several, each
// get a name of their own.
func TestSessionNewAtOnce(t *testing.T) {
	e := setupTM(t)
	e.client() // the server is up, so they start together

	dir := t.TempDir()

	const many = 8

	started := make([]chan ended, many)
	for i := range started {
		started[i] = e.tmBeside(cliSession, cliNew, "--cwd", dir)
	}

	ids := map[string]bool{}

	for _, s := range started {
		got := <-s
		e.Desc("%s", got.out).Eq(got.code, 0)
		ids[strings.TrimSpace(got.out)] = true
	}

	e.Len(ids, many)

	list, err := e.client().Sessions(e.ns)
	e.E(err)
	e.Len(list, many)

	names := map[string]bool{}

	for _, s := range list {
		e.Desc("%s", s.ID).True(ids[s.ID])
		names[s.Name] = true
	}

	e.Desc("%v", names).Len(names, many)
}

// A shell that isn't there, or that leaves at once, starts no session, and tm
// says that is why.
func TestSessionNewBadShell(t *testing.T) {
	e := setupTM(t)
	dir := t.TempDir()

	newWith := func(shell string) (string, bool) {
		e.Helper()

		cmd := exec.Command(e.bin, cliSession, cliNew)
		cmd.Env = append(append([]string{}, e.env...), "SHELL="+shell)
		out, err := cmd.CombinedOutput()

		return string(out), err == nil
	}

	missing := filepath.Join(dir, "fish")
	said, ok := newWith(missing)
	e.Desc("%s", said).False(ok)
	e.Has(said, "tm session new: the session didn't start: ")
	e.Has(said, missing)

	leaves := filepath.Join(dir, "leaves")
	e.put(leaves, "#!/bin/sh\nexit 1\n")
	e.E(os.Chmod(leaves, 0o755))

	for range 5 {
		// It may be seen before it leaves: then it is a session that ended.
		if said, ok := newWith(leaves); !ok {
			e.Has(said, "tm session new: the session ended as soon as it started")
		}
	}

	e.True(gone(func() bool { return e.tmRun(cliSession, cliList) == "" }))

	// It ended, so it is not started again as one that died is.
	e.False(strings.Contains(e.read(e.paths.ServerLog()), "restarted session"))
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

// `tm session attach` opens what names one session: by its name, whatever is in
// it, or the start of its id; what names none, or several, is refused, and the
// terminal is left as it was.
func TestSessionAttachByName(t *testing.T) {
	e := setupTM(t)
	c := e.client()

	const spaced, first, second, third = "in two words", "3f2a1111", "5b1e2222", "7d443333"

	for _, req := range []proto.CreateSession{
		{ID: first, Name: spaced}, {ID: second, Name: site}, {ID: third, Name: site},
	} {
		req.NS, req.Shell = e.ns, testShell

		_, err := c.CreateSession(req)
		e.E(err)
	}

	for sel, id := range map[string]string{spaced: first, "site (7d44)": third, "5b1e": second} {
		tm := e.startCmd(e.bin, cliSession, "attach", sel)
		tm.must(testPrompt)
		tm.write("echo WHO=$TM_SESSION" + keyEnter)
		tm.must("WHO=" + id)
		tm.detach()
		tm.waitExit()
	}

	for sel, says := range map[string]string{
		site: "session site is ambiguous: site (5b1e), site (7d44)", "none": `no session "none"`, "5b1": `no session "5b1"`,
	} {
		tm := e.startCmd(e.bin, cliSession, "attach", sel)
		tm.must("tm session attach: " + says)
		tm.waitExit()
		e.Desc("%s", sel).Eq(tm.cmd.ProcessState.ExitCode(), 2)
		e.Desc("%s", sel).False(strings.Contains(tm.out.String(), "\x1b"))
	}
}

// --json is JSON whatever a name holds, with the characters in it as they are.
func TestSessionListJSONNames(t *testing.T) {
	e := setupTM(t)

	const name = `<b> & "c" \d 'e' é かな 🎉`

	ns := strings.TrimSpace(e.tmRun("namespace", cliNew, name))
	id := strings.TrimSpace(e.tmRun(cliSession, cliNew, cliNS, name, "--name", name, "--cwd", "/"))

	out := e.tmRun(cliSession, cliList, cliNS, name, cliJSON)
	e.Has(out, "<b> & ")

	var rows []struct{ ID, Name, Namespace, NamespaceID, Cwd string }

	e.E(json.Unmarshal([]byte(out), &rows))
	e.Len(rows, 1)
	e.Eq(rows[0].ID, id)
	e.Eq(rows[0].Name, name)
	e.Eq(rows[0].Namespace, name)
	e.Eq(rows[0].NamespaceID, ns)
	e.Eq(rows[0].Cwd, "/")

	// What reads only the start of a list doesn't have tm fail, or say anything.
	cmd := exec.Command(testShell, "-c",
		`"$0" session list -n '*' | head -n 1; "$0" session read "$1" --lines 0 | true`, e.bin, id)
	cmd.Env = e.env
	got, err := cmd.CombinedOutput()
	e.E(err)
	e.Has(string(got), "ID ")
	e.Eq(strings.Count(string(got), "\n"), 1)
}
