//go:build unix

package app_test

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
)

// The commands for the other machine, and a file the tests copy.
const (
	cliCopy  = "copy"
	cliPort  = "port"
	cliFwd   = "forward"
	notesTxt = "notes.txt"
)

// `tm copy` copies a file or a folder to or from the machine of a connected
// namespace, as /copy does: under its own name or the one given, and over
// what is there already only when told to.
func TestCopyCommand(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err := b.client().Connect(addr)
	b.E(err)

	src, there, back := b.shortDir(), a.shortDir(), b.shortDir()
	notes := filepath.Join(src, notesTxt)

	b.put(notes, "first")
	a.put(filepath.Join(there, "proj", "a"), "aaa")
	a.put(filepath.Join(there, "proj", "sub", "b"), "bbb")

	// Nobody watches: nothing is said of a copy that went through.
	b.Eq(b.tmRun(cliCopy, notes, lab+":"+there), "")
	a.Eq(a.read(filepath.Join(there, notesTxt)), "first")

	b.put(notes, "second")

	said, code := b.tmFails(cliCopy, notes, lab+":"+there)
	b.Eq(code, 1)
	b.Has(said, "tm copy: "+notesTxt+" is already in "+there)
	a.Eq(a.read(filepath.Join(there, notesTxt)), "first")

	b.tmRun(cliCopy, "--replace", notes, lab+":"+there)
	a.Eq(a.read(filepath.Join(there, notesTxt)), "second")

	b.tmRun(cliCopy, notes, lab+":"+there, "--as", "other.txt")
	a.Eq(a.read(filepath.Join(there, "other.txt")), "second")

	// A folder, back from there.
	b.tmRun(cliCopy, lab+":"+filepath.Join(there, "proj"), back)
	b.Eq(b.read(filepath.Join(back, "proj", "a")), "aaa")
	b.Eq(b.read(filepath.Join(back, "proj", "sub", "b")), "bbb")

	b.tmRun(cliCopy, lab+":"+filepath.Join(there, "proj", "a"), back, "--as", "one")
	b.Eq(b.read(filepath.Join(back, "one")), "aaa")

	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{cliCopy, notes, there}, 2, "one of the two is on another machine"},
		{[]string{cliCopy, lab + ":/a", lab + ":/b"}, 2, "one of the two is on another machine"},
		{[]string{cliCopy, notes}, 2, "tm copy takes <from> <to-directory>"},
		{[]string{cliCopy, notes, "elsewhere:" + there}, 2, `no namespace "elsewhere"`},
		// b's own namespace: there is no other machine to copy to.
		{[]string{cliCopy, notes, b.ns + ":" + there}, 2, "is this machine's"},
		{[]string{cliCopy, filepath.Join(src, "none"), lab + ":" + there}, 1, "no such file"},
		{[]string{cliCopy, lab + ":" + filepath.Join(there, "none"), back}, 1, "no such file"},
	} {
		said, code := b.tmFails(c.args...)
		b.Desc("%q: %s", c.args, said).Eq(code, c.code)
		b.Has(said, c.says)
	}
}

// What a file is called makes no difference to a copy — spaces, what isn't
// ASCII, a dash, a colon behind a "./" — nor that it is empty, and a script
// arrives as one that runs. A path of this machine may start where tm runs, and
// one of the other at its home directory.
func TestCopyNames(t *testing.T) {
	a := setupTM(t)
	home, src, back := a.shortDir(), a.shortDir(), a.shortDir()

	// Before a's server starts, which withRelay has it do: a path there starts at
	// the home directory that server has, which must not be the user's.
	a.env = append(a.env, "HOME="+home)
	opt := a.withRelay(t)

	b := a.otherHome()
	b.useRelay(opt)

	addr, err := a.client().ShareNamespace(a.ns)
	a.E(err)
	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err = b.client().Connect(addr)
	b.E(err)

	// copyIn runs tm copy in directory dir.
	copyIn := func(dir string, args ...string) {
		b.Helper()

		cmd := exec.Command(b.bin, append([]string{cliCopy}, args...)...)
		cmd.Env, cmd.Dir = b.env, dir
		out, err := cmd.CombinedOutput()
		b.Desc("%q: %s", args, out).E(err)
	}

	b.E(os.Mkdir(filepath.Join(home, "in box"), 0o755))

	for name, text := range map[string]string{
		"two words.txt": "words", "é かな 🎉": "text", "a:b": "colon", "-dash": "dash", "empty": "", ".hidden": "dot",
	} {
		b.put(filepath.Join(src, name), text)

		// There, from the directory tm runs in, and back into it.
		copyIn(src, "./"+name, lab+":in box")
		a.Desc("%q", name).Eq(a.read(filepath.Join(home, "in box", name)), text)

		copyIn(back, lab+":~/in box/"+name, ".")
		b.Desc("%q", name).Eq(b.read(filepath.Join(back, name)), text)
	}

	script := filepath.Join(src, "run.sh")
	b.put(script, "#!/bin/sh\n")
	b.E(os.Chmod(script, 0o755))
	copyIn(src, "run.sh", lab+":")

	info, err := os.Stat(filepath.Join(home, "run.sh"))
	a.E(err)
	a.Eq(info.Mode().Perm(), os.FileMode(0o755))

	// A folder named with the slash a shell completes it with is that folder.
	b.E(os.Mkdir(filepath.Join(src, "none in it"), 0o755))
	copyIn(src, "none in it/", lab+":")

	entries, err := os.ReadDir(filepath.Join(home, "none in it"))
	a.E(err)
	a.Len(entries, 0)

	// A link is what it leads to, either way: the other machine may not have that.
	b.E(os.Symlink("two words.txt", filepath.Join(src, "latest")))
	b.E(os.Symlink(".", filepath.Join(src, "none in it", "loop")))
	b.E(os.Symlink("none in it", filepath.Join(src, "folder")))
	copyIn(src, "latest", lab+":")
	a.Eq(a.read(filepath.Join(home, "latest")), "words")

	info, err = os.Lstat(filepath.Join(home, "latest"))
	a.E(err)
	a.True(info.Mode().IsRegular())

	a.E(os.Symlink(filepath.Join(home, "in box"), filepath.Join(home, "box")))
	copyIn(back, lab+":box", ".")
	b.Eq(b.read(filepath.Join(back, "box", "two words.txt")), "words")

	// One that leads to a folder it is in is left out, which is said.
	cmd := exec.Command(b.bin, cliCopy, filepath.Join(src, "folder"), lab+":")
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	b.Desc("%s", out).E(err)
	b.Has(string(out), "copied folder (0 files, 0 B) to "+lab+":~, left out: loop")

	// What has no name of its own — the home directory, for one — needs one: it
	// would be a folder called "~" here.
	for _, from := range []string{"", "~", "~/", ".", "..", "in box/.."} {
		said, code := b.tmFails(cliCopy, lab+":"+from, back)
		b.Desc("%q: %s", from, said).Eq(code, 2)
		b.Has(said, lab+":"+from+" has no name to be copied under: give it one with --as")
	}

	b.tmRun(cliCopy, lab+":~", back, "--as", "their home")
	b.Eq(b.read(filepath.Join(back, "their home", "in box", "a:b")), "colon")

	// One tm runs in goes by its own name.
	copyIn(filepath.Join(back, "their home"), ".", lab+":in box")
	a.Eq(a.read(filepath.Join(home, "in box", "their home", "run.sh")), "#!/bin/sh\n")

	// A directory that isn't there is not made for the copy.
	said, code := b.tmFails(cliCopy, script, lab+":nowhere")
	b.Desc("%s", said).Eq(code, 1)

	_, err = os.Stat(filepath.Join(home, "nowhere"))
	b.True(os.IsNotExist(err))
}

// `tm port list` shows what listens, here or at a namespace's machine, and
// `tm port forward` starts the session that forwards a port either way.
func TestPortCommands(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	ns, err := b.client().Connect(addr)
	b.E(err)

	port, target := b.freePort(), a.echoPort()
	_, num, err := net.SplitHostPort(target)
	b.E(err)

	b.Has(b.tmRun(cliPort, cliList), "localhost:"+num)
	b.Has(b.tmRun(cliPort, cliList, lab), "localhost:"+num)
	b.Has(b.tmRun(cliPort), "localhost:"+num)

	var ports []proto.Port

	b.E(json.Unmarshal([]byte(b.tmRun(cliPort, cliList, lab, cliJSON)), &ports))
	b.Gt(len(ports), 0)

	id := strings.TrimSpace(b.tmRun(cliPort, cliFwd, lab, target, "--listen", port, "--name", forwarded))
	b.True(b.logged(ns.ID, id, "tcp: listening on "+port))
	b.Eq(b.overTCP(port, "hello"), "hello")

	// What forwards is a session, listed and ended as one.
	b.Has(b.tmRun(cliSession, cliList, cliNS, lab), forwarded)
	b.Has(b.tmRun(cliSession, cliList, cliNS, lab), "forwards "+port+" to "+target+" there")

	// It has no shell to type into.
	said, code := b.tmFails(cliSession, cliSend, forwarded, "x")
	b.Eq(code, 1)
	b.Has(said, "forwards a port: it has no shell to type into")

	b.tmRun(cliSession, "kill", forwarded)
	b.True(gone(func() bool {
		nc, err := net.Dial("tcp", port)
		if err == nil {
			_ = nc.Close()
		}

		return err != nil
	}))

	// The other way: that machine listens, and this one reaches the target.
	port, target = a.freePort(), b.echoPort()

	id = strings.TrimSpace(b.tmRun(cliPort, cliFwd, "--reverse", lab, target, "--listen", port))
	b.True(b.logged(ns.ID, id, "tcp: listening on "+port))
	a.Eq(a.overTCP(port, "hello"), "hello")

	sess, err := b.client().Session(ns.ID, id)
	b.E(err)
	b.Eq(sess.Name, lab+":"+forwardPort(port)+" -> "+forwardPort(target))

	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{cliPort, cliFwd, lab, "http"}, "not a port: http"},
		{[]string{cliPort, cliFwd, lab}, "tm port forward takes <namespace> <target>"},
		{[]string{cliPort, cliFwd, "elsewhere", "80"}, `no namespace "elsewhere"`},
		{[]string{cliPort, cliList, lab, cliExtra}, "tm port list takes [<namespace>]"},
	} {
		said, code := b.tmFails(c.args...)
		b.Desc("%q: %s", c.args, said).Eq(code, 2)
		b.Has(said, c.says)
	}
}

// forwardPort is the port of address addr.
func forwardPort(addr string) string {
	_, port, _ := net.SplitHostPort(addr)

	return port
}
