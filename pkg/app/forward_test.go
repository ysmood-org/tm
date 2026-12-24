//go:build unix

package app_test

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// theirs is the session the other machine has in the namespace it shares
// (see sharedPair).
const theirs = "aaa"

// forwarded is what these tests call the session that forwards a port.
const forwarded = "web"

// freePort is an address of this machine nothing listens on, for TCP or UDP.
func (e *tmEnv) freePort() string {
	e.Helper()

	for range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		e.E(err)

		addr := ln.Addr().String()
		pc, err := net.ListenPacket("udp", addr)
		_ = ln.Close()

		if err == nil {
			_ = pc.Close()

			return addr
		}
	}

	e.Fatal("no port free for both tcp and udp")

	return ""
}

// self is what e's machine is called beside another: what its default
// namespace is.
func (e *tmEnv) self() string {
	e.Helper()

	list, err := e.client().Namespaces()
	e.E(err)

	for _, n := range list {
		if n.Default && !n.IsRemote() {
			return n.Name
		}
	}

	e.Fatal("no default namespace")

	return ""
}

// portOf is the port of addr, a host and a port.
func portOf(addr string) string {
	_, port, _ := net.SplitHostPort(addr)

	return port
}

// echoPort is an address of this machine whose TCP sends back what it is
// sent, and whose UDP does in capitals.
func (e *tmEnv) echoPort() string {
	e.Helper()

	addr := e.freePort()

	ln, err := net.Listen("tcp", addr)
	e.E(err)
	e.Cleanup(func() { _ = ln.Close() })

	pc, err := net.ListenPacket("udp", addr)
	e.E(err)
	e.Cleanup(func() { _ = pc.Close() })

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}

			go func() {
				_, _ = io.Copy(nc, nc)
				_ = nc.Close()
			}()
		}
	}()

	go func() {
		buf := make([]byte, 64<<10)

		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}

			_, _ = pc.WriteTo([]byte(strings.ToUpper(string(buf[:n]))), from)
		}
	}()

	return addr
}

// overTCP sends text to the TCP port at addr, ends what it sends, and
// returns all that comes back.
func (e *tmEnv) overTCP(addr, text string) string {
	e.Helper()

	nc, err := net.Dial("tcp", addr)
	e.E(err)

	defer func() { _ = nc.Close() }()

	_ = nc.SetDeadline(time.Now().Add(remoteTimeout))

	e.E(nc.Write([]byte(text)))
	e.E(nc.(*net.TCPConn).CloseWrite())

	back, err := io.ReadAll(nc)
	e.E(err)

	return string(back)
}

// overUDP sends text to the UDP port at addr until an answer comes back,
// which it returns: a datagram is not sent again by anything else.
func (e *tmEnv) overUDP(addr, text string) string {
	e.Helper()

	conn, err := net.Dial("udp", addr)
	e.E(err)

	defer func() { _ = conn.Close() }()

	buf := make([]byte, 64<<10)

	for deadline := time.Now().Add(remoteTimeout); time.Now().Before(deadline); {
		e.E(conn.Write([]byte(text)))

		_ = conn.SetReadDeadline(time.Now().Add(time.Second))

		if n, err := conn.Read(buf); err == nil {
			return string(buf[:n])
		}
	}

	e.Fatal("no answer from udp " + addr)

	return ""
}

// forwardMenu runs /forward-port on a menu that is up, answering each of its
// steps: the way — to the other machine, or from it —, where the port goes,
// typed as an address into the list of what listens there, the port to listen
// on, and the name. Each answer is typed once its step is up, over what it
// proposes. It returns the mark from which the terminal shows the session that
// forwards.
func (tm *term) forwardMenu(fromThere bool, listen, target, name string) int {
	tm.Helper()

	mark := tm.mark()
	tm.write("/forward-port" + keyEnter)
	tm.mustFrom(mark, "port:")

	if fromThere {
		tm.send(keyDown)
	}

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "forward to")

	mark = tm.mark()
	tm.write(target)
	tm.mustFrom(mark, "as typed")

	for _, step := range [][2]string{{"listen on", listen}, {"Name it:", name}} {
		mark = tm.mark()
		tm.write(keyEnter)
		tm.mustFrom(mark, step[0])
		tm.send(step[1])
	}

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, enteredMsg)

	return mark
}

// showsRow reports whether the terminal's screen comes to show a row that
// reads text, wherever the row was wrapped: what a row too long for the
// terminal holds. hint is what the row has at the right of its first line,
// which is then in the middle of what it reads. The screen is read, not what
// was sent to the terminal: of a row drawn where another was, only the cells
// that differ are.
func (tm *term) showsRow(text, hint string) bool {
	tm.Helper()

	squash := strings.NewReplacer(hint, "", " ", "", "\n", "", "|", "")
	shown := func(v *vt) string { return squash.Replace(v.screen()) }

	v := tm.waitScreen(func(v *vt) bool { return strings.Contains(shown(v), text) })

	ok := strings.Contains(shown(v), text)
	if !ok {
		tm.Logf("no row reads %q; the screen: %q", text, shown(v))
	}

	return ok
}

// /forward-port lists what listens on the machine the port goes to, each
// port with the command line of its process, and forwards to the one picked:
// the same port is proposed to listen on.
func TestForwardPortListsWhatListens(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	_, err := b.client().Connect(addr)
	b.E(err)

	// The other machine is this one, in a test, and what listens there is
	// this process.
	port, target := b.freePort(), a.echoPort()
	_, there, err := net.SplitHostPort(target)
	b.E(err)

	tm := b.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/forward-port" + keyEnter)
	tm.mustFrom(mark, "port:")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "forward to, on "+lab)

	// Its port finds the row, which names this process: the test's binary.
	tm.send(there)
	b.True(tm.showsRow(there+filepath.Dir(os.Args[0]), "tcp udp"))

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "listen on at "+b.self())
	tm.mustFrom(mark, "127.0.0.1:"+there)
	tm.mustFrom(mark, "localhost:"+there+" on "+lab)

	// The same port is taken here, in a test: another is typed.
	tm.send(port)

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "Name it:")

	mark = tm.mark()
	tm.write(keyEnter)
	tm.mustFrom(mark, "forwarding proxy "+b.self()+" "+portOf(port)+" -> "+lab+" "+there+", tcp and udp")
	tm.mustFrom(mark, "tcp: listening on "+port)

	b.Eq(b.overTCP(port, "hello"), "hello")
}

// A port of this machine is forwarded to the machine of a connected
// namespace with /forward-port, TCP and UDP: a session listed among that
// namespace's does it, and its screen says where it listens and what it
// carried. Ctrl-C in it ends the session, and the port with it.
func TestForwardPortToAnotherMachine(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	ns, err := b.client().Connect(addr)
	b.E(err)

	port, target := b.freePort(), a.echoPort()

	tm := b.start()
	tm.must(menuRow)

	mark := tm.forwardMenu(false, port, target, forwarded)
	tm.mustFrom(mark, "forwarding proxy "+b.self()+" "+portOf(port)+" -> "+lab+" "+target+", tcp and udp")
	tm.mustFrom(mark, "tcp: listening on "+port)
	tm.mustFrom(mark, "udp: listening on "+port)

	big := strings.Repeat("0123456789", 30_000)

	b.Eq(b.overTCP(port, "hello"), "hello")
	b.Eq(b.overTCP(port, big), big)
	tm.mustFromRemote(mark, "closed, 5 B sent, 5 B received")

	b.Eq(b.overUDP(port, "ping"), "PING")
	tm.mustFrom(mark, "udp 127.0.0.1:")

	// It is one of the namespace's sessions here, beside the other machine's
	// own, which doesn't have it.
	names := func(list []proto.Session, err error) []string {
		b.E(err)

		out := make([]string, 0, len(list))
		for _, s := range list {
			out = append(out, s.Name)
		}

		return out
	}

	b.Eq(names(b.client().Sessions(ns.ID)), []string{theirs, forwarded})

	// This machine's own namespace lists it too: it runs here.
	b.Has(names(b.client().Sessions(b.ns)), forwarded)
	b.Has(b.tmRun(cliSession, cliList, "-n", b.ns), forwarded)

	// The other machine lists it too, said the same way, and only to look at.
	a.True(waitLong(func() bool { return slices.Equal(names(a.client().Sessions(a.ns)), []string{theirs, forwarded}) }))
	a.Has(a.tmRun(cliSession, cliList), "forwarded by "+b.self()+", which runs it")

	desc := "proxy " + b.self() + " " + portOf(port) + " -> " + lab + " " + target

	// A menu opened on this machine shows it without leaving its own namespace,
	// and attaches to it from there.
	beside := b.start()
	beside.mustScreen("namespace: " + b.self())
	beside.mustScreen(desc)
	beside.write(keyEnter)
	beside.mustScreen("tcp: listening on " + port)

	// Looked at, on either machine, it says each address whole; where it runs,
	// what it has carried too. A long hostname, as a CI machine's, wraps.
	whole := strings.Join([]string{"proxy", b.self(), port, "->", lab, target}, "")
	inspect := func(e *tmEnv, args ...string) string {
		out := e.tmRun(append([]string{cliSession, "inspect", forwarded}, args...)...)

		return strings.Join(strings.Fields(out), "")
	}

	a.Has(inspect(a), whole)
	b.True(waitLong(func() bool {
		return strings.Contains(inspect(b, "-n", ns.ID), "traffic293.0KiBsent,293.0KiBreceived")
	}))
	b.Has(inspect(b, "-n", ns.ID), whole)

	said, _ := a.tmFails(cliSession, "kill", forwarded)
	a.Has(said, "can only be looked at here")

	// The menu opened over it is in this machine's namespace still: the session
	// is of the other's, and attaching to it is no switch.
	own, err := b.client().Namespaces()
	b.E(err)

	mark = tm.menu()

	for _, n := range own {
		if n.ID == b.ns {
			tm.mustFrom(mark, "namespace: "+n.Name)
		}
	}

	tm.resume()

	mark = tm.mark()
	tm.write(keyCtrlC)
	tm.mustFrom(mark, exitedSess)

	b.True(gone(func() bool {
		nc, err := net.Dial("tcp", port)
		if err == nil {
			_ = nc.Close()
		}

		return err != nil
	}))
	b.Eq(names(b.client().Sessions(ns.ID)), []string{theirs})
	b.False(slices.Contains(names(b.client().Sessions(b.ns)), forwarded))
	a.True(waitLong(func() bool { return slices.Equal(names(a.client().Sessions(a.ns)), []string{theirs}) }))
}

// The other way around, the other machine listens on the port, and what
// reaches it there goes to an address this machine reaches.
func TestForwardPortFromAnotherMachine(t *testing.T) {
	a, b, addr := sharedPair(t)

	a.E(a.client().RenameNamespace(a.ns, lab))

	ns, err := b.client().Connect(addr)
	b.E(err)

	port, target := a.freePort(), b.echoPort()

	tm := b.start()
	tm.must(menuRow)

	mark := tm.forwardMenu(true, port, target, "back")
	tm.mustFrom(mark, "forwarding proxy "+lab+" "+portOf(port)+" -> "+b.self()+" "+target+", tcp and udp")
	tm.mustFromRemote(mark, "tcp: listening on "+port+" on "+lab)
	tm.mustFrom(mark, "udp: listening on "+port+" on "+lab)

	a.Eq(a.overTCP(port, "hello"), "hello")
	tm.mustFromRemote(mark, "closed, 5 B sent, 5 B received")

	a.Eq(a.overUDP(port, "ping"), "PING")
	tm.mustFrom(mark, "udp flow 1 opened")

	// Dropping the namespace ends what forwards to it: the port is let go on
	// the other machine too.
	list, err := b.client().Sessions(ns.ID)
	b.E(err)
	b.Len(list, 2)

	b.E(b.client().DropNamespace(ns.ID))

	left, err := b.st.ListSessions()
	b.E(err)
	b.Len(left, 0)

	a.True(gone(func() bool {
		nc, err := net.Dial("tcp", port)
		if err == nil {
			_ = nc.Close()
		}

		return err != nil
	}))
}

// logged reports whether the history of session id, in namespace ns, comes
// to hold text: what a session that forwards a port wrote to its screen.
func (e *tmEnv) logged(ns, id, text string) bool {
	e.Helper()

	c := e.client()

	return gone(func() bool {
		hist, err := c.History(ns, id)
		if err != nil {
			return false
		}

		defer func() { _ = hist.Close() }()

		data, _ := io.ReadAll(hist)

		return strings.Contains(string(data), text)
	})
}

// A session that forwards a port is this machine's, though it is listed in
// another's namespace: it is renamed and paged here, and restarted with its
// port when its processes die, as after a reboot. One can't be started for a
// namespace of this machine, or for what is no address.
func TestForwardPortSession(t *testing.T) {
	a, b, addr := sharedPair(t)

	ns, err := b.client().Connect(addr)
	b.E(err)

	port, target := b.freePort(), a.echoPort()
	c := b.client()

	// A port alone is the loopback address's, and localhost's.
	_, hostPort, err := net.SplitHostPort(port)
	b.E(err)

	sess, err := c.CreateSession(proto.CreateSession{
		NS: ns.ID, Name: forwarded, Forward: &proto.Forward{Listen: hostPort, Target: target},
	})
	b.E(err)
	b.Eq(sess.Namespace, ns.ID)
	b.Eq(sess.Forward, &proto.Forward{Listen: port, Target: target})

	b.True(b.logged(ns.ID, sess.ID, "tcp: listening on "+port))
	b.Eq(b.overTCP(port, "hello"), "hello")

	b.E(c.RenameSession(ns.ID, sess.ID, "site"))

	got, err := c.Session(ns.ID, sess.ID)
	b.E(err)
	b.Eq(got.Name, "site")

	st, err := c.Status(ns.ID, proto.LinksAll)
	b.E(err)
	b.Len(st.Rows, 2) // the other machine's session, and this one

	carried := func(want int64) bool {
		return waitLong(func() bool {
			s, err := c.Session(ns.ID, sess.ID)
			b.E(err)

			return s.Traffic != nil && *s.Traffic == proto.Traffic{Sent: want, Received: want}
		})
	}
	b.True(carried(5))

	// Its processes die without a word, and the server starts it again.
	b.crash(got.PID, got.ShellPID)

	b.True(b.logged(ns.ID, sess.ID, "[tm restarted this session]"))
	b.True(gone(func() bool {
		nc, err := net.Dial("tcp", port)
		if err == nil {
			_ = nc.Close()
		}

		return err == nil
	}))
	b.Eq(b.overTCP(port, "again"), "again")
	b.True(carried(10)) // on top of what it had

	_, err = c.CreateSession(proto.CreateSession{
		NS: b.ns, Name: "own", Forward: &proto.Forward{Listen: port, Target: target},
	})
	b.Has(err.Error(), "a namespace of another machine")

	_, err = c.CreateSession(proto.CreateSession{
		NS: ns.ID, Name: "bad", Forward: &proto.Forward{Listen: "web", Target: target},
	})
	b.Has(err.Error(), "not a port: web")

	b.E(c.KillSession(ns.ID, sess.ID))
	b.True(b.recordGone(sess.ID))
}
