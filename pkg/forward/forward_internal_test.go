package forward

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// The waits a forwarded port makes are cut short for every test here, once:
// the tests run in parallel, and none changes them.
func init() {
	retryEvery = 50 * time.Millisecond
	claimTimeout = 2 * time.Second
	dialTimeout = 2 * time.Second
	udpIdle = time.Second
	udpSweep = 50 * time.Millisecond
}

// lines is what a port logged, to wait on.
type lines struct {
	mu   sync.Mutex
	all  []string
	more chan struct{}
}

func newLines() *lines { return &lines{more: make(chan struct{}, 1)} }

func (l *lines) log(line string) {
	l.mu.Lock()
	l.all = append(l.all, line)
	l.mu.Unlock()

	select {
	case l.more <- struct{}{}:
	default:
	}
}

// must waits for a line that holds part, and returns it.
func (l *lines) must(g got.G, part string) string {
	g.Helper()

	deadline := time.After(10 * time.Second)

	for {
		l.mu.Lock()
		for _, line := range l.all {
			if strings.Contains(line, part) {
				l.mu.Unlock()

				return line
			}
		}

		all := strings.Join(l.all, "\n")
		l.mu.Unlock()

		select {
		case <-l.more:
		case <-deadline:
			g.Fatalf("no line with %q in:\n%s", part, all)
		}
	}
}

// link is the way between the two machines: every stream a Near opens over
// it is served by far, as the servers in between would have it.
func link(g got.G, far *Far) Opener {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	g.E(err)
	g.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}

			go func() {
				c := proto.NewConn(nc)
				defer func() { _ = c.Close() }()

				mt, payload, err := c.Read()

				var req proto.ForwardReq
				if err != nil || mt != proto.MsgForward || json.Unmarshal(payload, &req) != nil {
					return
				}

				far.Serve(c, req)
			}()
		}
	}()

	return func(req proto.ForwardReq) (*proto.Conn, []byte, error) {
		nc, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return nil, nil, err
		}

		c := proto.NewConn(nc)

		data, err := json.Marshal(req)
		if err == nil {
			err = c.Write(proto.MsgForward, data)
		}

		var ok []byte
		if err == nil {
			ok, err = proto.ReadReply(c)
		}

		if err != nil {
			_ = c.Close()

			return nil, nil, err
		}

		return c, ok, nil
	}
}

// freePort is an address of this machine nothing listens on, for TCP or UDP.
func freePort(g got.G) string {
	g.Helper()

	for range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		g.E(err)

		addr := ln.Addr().String()
		pc, err := net.ListenPacket("udp", addr)
		_ = ln.Close()

		if err == nil {
			_ = pc.Close()

			return addr
		}
	}

	g.Fatal("no port free for both tcp and udp")

	return ""
}

// echoTCP is a server that sends back what it is sent, then closes.
func echoTCP(g got.G) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	g.E(err)
	g.Cleanup(func() { _ = ln.Close() })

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

	return ln.Addr().String()
}

// echoUDP is a socket that sends back each datagram it is sent, in capitals.
func echoUDP(g got.G) string {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	g.E(err)
	g.Cleanup(func() { _ = pc.Close() })

	go func() {
		buf := make([]byte, maxDatagram)

		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}

			_, _ = pc.WriteTo([]byte(strings.ToUpper(string(buf[:n]))), addr)
		}
	}()

	return pc.LocalAddr().String()
}

// run forwards f until the test ends, and returns what it logs.
func run(g got.G, f proto.Forward) *lines {
	_, log := runNear(g, f)

	return log
}

// runNear is run, with the end that forwards.
func runNear(g got.G, f proto.Forward) (*Near, *lines) {
	log := newLines()
	n := &Near{NS: "ns", Peer: "devbox", Forward: f, Open: link(g, NewFar()), Log: log.log}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		n.Run(ctx)
	}()

	g.Cleanup(func() {
		cancel()
		<-done
	})

	return n, log
}

// roundTrip sends text to the TCP port at addr, ends what it sends, and
// returns all that comes back.
func roundTrip(g got.G, addr, text string) string {
	g.Helper()

	nc, err := net.Dial("tcp", addr)
	g.E(err)

	defer func() { _ = nc.Close() }()

	g.E(nc.Write([]byte(text)))
	g.E(nc.(*net.TCPConn).CloseWrite())

	_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))

	// A connection that is refused ends with an error or without one, as
	// what it had sent was read or not: what came back is what counts.
	back, _ := io.ReadAll(nc)

	return string(back)
}

// ask sends text to the UDP port at addr until an answer comes back: a
// datagram sent before the port listens is lost, as UDP's are.
func ask(g got.G, addr, text string) string {
	g.Helper()

	conn, err := net.Dial("udp", addr)
	g.E(err)

	defer func() { _ = conn.Close() }()

	buf := make([]byte, maxDatagram)

	for range 50 {
		g.E(conn.Write([]byte(text)))

		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))

		if n, err := conn.Read(buf); err == nil {
			return string(buf[:n])
		}
	}

	g.Fatal("no answer from " + addr)

	return ""
}

func TestListenHere(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	port := freePort(g)
	log := run(g, proto.Forward{Listen: port, Target: echoTCP(g)})

	log.must(g, "tcp: listening on "+port)

	big := strings.Repeat("0123456789", 30_000) // several frames each way

	g.Eq(roundTrip(g, port, "hello"), "hello")
	g.Eq(roundTrip(g, port, big), big)

	g.Has(log.must(g, "closed, 5 B sent, 5 B received"), "tcp 127.0.0.1:")
}

func TestListenHereUDP(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	port := freePort(g)
	log := run(g, proto.Forward{Listen: port, Target: echoUDP(g)})

	log.must(g, "udp: listening on "+port)

	g.Eq(ask(g, port, "ping"), "PING")
	g.Eq(ask(g, port, "again"), "AGAIN") // another sender, another flow

	log.must(g, "opened")
	// A flow nothing uses is forgotten, and says what it carried.
	g.Has(log.must(g, "datagrams sent"), "closed")
}

func TestListenThere(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	port := freePort(g)
	log := run(g, proto.Forward{Remote: true, Listen: port, Target: echoTCP(g)})

	log.must(g, "tcp: listening on "+port+" on devbox")
	log.must(g, "udp: listening on "+port+" on devbox")

	big := strings.Repeat("0123456789", 30_000)

	g.Eq(roundTrip(g, port, "hello"), "hello")
	g.Eq(roundTrip(g, port, big), big)

	log.must(g, "closed, 5 B sent, 5 B received")
}

func TestListenThereUDP(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	port := freePort(g)
	log := run(g, proto.Forward{Remote: true, Listen: port, Target: echoUDP(g)})

	log.must(g, "udp: listening on "+port+" on devbox")

	g.Eq(ask(g, port, "ping"), "PING")

	log.must(g, "udp flow 1 opened")
	log.must(g, "udp flow 1 closed, 1 datagrams sent, 1 received")
}

// What a port carries is counted as it crosses, while a connection is still
// open too, whichever machine listens: sent is what went to the other one, and
// received what came from it.
func TestTraffic(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	for _, remote := range []bool{false, true} {
		// It answers "hi" with more than it was sent.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		g.E(err)
		g.Cleanup(func() { _ = ln.Close() })

		go func() {
			nc, err := ln.Accept()
			if err != nil {
				return
			}

			_, _ = io.ReadFull(nc, make([]byte, 2))
			_, _ = nc.Write([]byte("hello"))
			_, _ = io.Copy(io.Discard, nc) // open until the test is done with it
			_ = nc.Close()
		}()

		port := freePort(g)
		n, log := runNear(g, proto.Forward{Remote: remote, Listen: port, Target: ln.Addr().String()})
		log.must(g, "tcp: listening on "+port)
		g.Eq(n.Traffic(), proto.Traffic{})

		nc, err := net.Dial("tcp", port)
		g.E(err)
		g.Cleanup(func() { _ = nc.Close() })

		g.E(nc.Write([]byte("hi")))
		_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))
		g.E(io.ReadFull(nc, make([]byte, 5)))

		want := proto.Traffic{Sent: 2, Received: 5}
		if remote {
			want = proto.Traffic{Sent: 5, Received: 2}
		}

		g.Desc("remote %v", remote).Eq(settled(n, want), want)
	}
}

// The datagrams of a port are counted with its connections, and all of it on
// top of what it had carried before.
func TestTrafficUDP(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	for _, remote := range []bool{false, true} {
		port := freePort(g)
		n, log := runNear(g, proto.Forward{Remote: remote, Listen: port, Target: echoUDP(g)})
		log.must(g, "udp: listening on "+port)

		g.Eq(ask(g, port, "ping"), "PING")

		want := proto.Traffic{Sent: 4, Received: 4}
		g.Desc("remote %v", remote).Eq(settled(n, want), want)
	}

	g.Eq((&Near{Carried: proto.Traffic{Sent: 1, Received: 2}}).Traffic(), proto.Traffic{Sent: 1, Received: 2})
}

// settled is what n has carried once that is want, or what it is after a
// while: a byte is counted right after it was passed on.
func settled(n *Near, want proto.Traffic) proto.Traffic {
	for deadline := time.Now().Add(5 * time.Second); n.Traffic() != want && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}

	return n.Traffic()
}

// A port that is taken is said to be, once, and listened on when it is free.
func TestPortTaken(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	for _, remote := range []bool{false, true} {
		port := freePort(g)

		holder, err := net.Listen("tcp", port)
		g.E(err)

		log := run(g, proto.Forward{Remote: remote, Listen: port, Target: echoTCP(g)})

		g.Has(log.must(g, "tcp: can't listen on "+port), "address already in use")
		log.must(g, "udp: listening on "+port) // the other protocol is forwarded meanwhile

		g.E(holder.Close())

		log.must(g, "tcp: listening on "+port)
		g.Eq(roundTrip(g, port, "late"), "late")
	}
}

// A connection whose target can't be reached is closed, and the log says why.
func TestTargetDown(t *testing.T) {
	g := got.T(t)
	g.Parallel()

	for _, remote := range []bool{false, true} {
		port, target := freePort(g), freePort(g)
		log := run(g, proto.Forward{Remote: remote, Listen: port, Target: target})

		log.must(g, "tcp: listening on "+port)

		g.Eq(roundTrip(g, port, "anyone?"), "")
		g.Has(log.must(g, "refused: can't reach "+target), "connection refused")
	}
}

func TestAddrs(t *testing.T) {
	g := got.T(t)

	const loopback, local = "127.0.0.1:8080", "localhost:3000"

	listen := func(s string) string {
		addr, err := ListenAddr(s)
		g.E(err)

		return addr
	}

	g.Eq(listen("8080"), loopback)
	g.Eq(listen(" :8080 "), ":8080")
	g.Eq(listen("*:8080"), ":8080")
	g.Eq(listen("[::1]:53"), "[::1]:53")

	target, err := TargetAddr("3000")
	g.E(err)
	g.Eq(target, local)

	for _, bad := range []string{"", "0", "70000", "http", "host:", "a:b:c"} {
		_, err := ListenAddr(bad)
		g.Desc("%q", bad).Is(err != nil, true)
	}

	_, err = TargetAddr(":3000")
	g.Has(err.Error(), "name the host")

	g.Eq(Port("localhost:3000"), "3000")
	g.Eq(Describe(proto.Forward{Listen: loopback, Target: local}, "home", "work"),
		"proxy home 8080 -> work 3000")
	g.Eq(Describe(proto.Forward{Remote: true, Listen: loopback, Target: local}, "home", "work"),
		"proxy work 8080 -> home 3000")
	g.Eq(Describe(proto.Forward{Listen: ":8080", Target: "db:5432"}, "home", "work"), "proxy home *:8080 -> work db:5432")
	g.Eq(Describe(proto.Forward{Remote: true, Listen: "[::1]:8080", Target: "127.0.0.1:3000"}, "home", "work"),
		"proxy work [::1]:8080 -> home 127.0.0.1:3000")

	g.Eq(DescribeFull(proto.Forward{Listen: loopback, Target: local}, "home", "work"),
		"proxy home 127.0.0.1:8080 -> work localhost:3000")
	g.Eq(DescribeFull(proto.Forward{Remote: true, Listen: ":8080", Target: "[::1]:3000"}, "home", "work"),
		"proxy work *:8080 -> home [::1]:3000")
}
