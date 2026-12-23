//go:build unix

package app_test

import (
	"encoding/json"
	"net"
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
