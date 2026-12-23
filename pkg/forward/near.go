package forward

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Opener opens a forward stream to the other machine with req, returning it
// once that machine accepted it, with what its OK carried.
type Opener func(req proto.ForwardReq) (*proto.Conn, []byte, error)

// Near is the end of a forwarded port its session runs: this machine's.
type Near struct {
	// NS is the connected namespace whose machine is the other end, and Peer
	// what that machine is called in what Log is told.
	NS   string
	Peer string
	// Forward is what is forwarded.
	Forward proto.Forward
	// Open opens the streams to the other machine.
	Open Opener
	// Log is told, a line at a time, what the port is doing: where it listens,
	// each connection and flow, and what failed.
	Log func(line string)
	// Carried is what the port carried before, which Traffic counts on from.
	Carried proto.Traffic

	meter meter
}

// maxBackoff caps the wait between attempts to reach the other machine.
const maxBackoff = 30 * time.Second

// Run forwards the port until ctx is done. Nothing ends it before: what
// fails — a port that is taken, a machine out of reach — is said once and
// tried again, so a port that couldn't be forwarded is, once it can.
func (n *Near) Run(ctx context.Context) {
	if n.Forward.Remote {
		n.listenThere(ctx)

		return
	}

	var wg sync.WaitGroup

	wg.Go(func() { n.listenTCP(ctx) })
	wg.Go(func() { n.listenUDP(ctx) })
	wg.Wait()
}

// open opens a stream for op to the other machine.
func (n *Near) open(req proto.ForwardReq) (*proto.Conn, []byte, error) {
	req.NS = n.NS

	return n.Open(req)
}

// said keeps a line that would repeat from being logged again: what fails is
// tried every few seconds, and fails the same way each time.
type said struct {
	log  func(string)
	last string
}

// say logs line unless it is what was said last.
func (s *said) say(line string) {
	if line != s.last {
		s.last = line
		s.log(line)
	}
}

// wait sleeps d, reporting false when ctx is done first.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// listenTCP listens on the port here and carries each connection made to it
// to the target on the other machine, a stream each.
func (n *Near) listenTCP(ctx context.Context) {
	s := said{log: n.Log}
	addr := n.Forward.Listen

	for ctx.Err() == nil {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			s.say("tcp: can't listen on " + addr + ": " + why(err) + " (trying again)")

			if !wait(ctx, retryEvery) {
				return
			}

			continue
		}

		s.say("tcp: listening on " + addr)

		stop := context.AfterFunc(ctx, func() { _ = ln.Close() })

		for {
			nc, err := ln.Accept()
			if err != nil {
				break
			}

			go n.carry(nc)
		}

		stop()

		_ = ln.Close()

		// A listener that failed is opened again, but not at once: what failed
		// it — no descriptors left, say — may still hold.
		if !wait(ctx, time.Second) {
			return
		}
	}
}

// carry carries connection nc, made to the port here, to the target on the
// other machine.
func (n *Near) carry(nc net.Conn) {
	from := nc.RemoteAddr().String()

	c, _, err := n.open(proto.ForwardReq{Op: proto.ForwardDial, Addr: n.Forward.Target})
	if err != nil {
		_ = nc.Close()

		n.Log("tcp " + from + " refused: " + err.Error())

		return
	}

	n.spliced(nc, c, from)
}

// spliced carries connection nc over stream c, logging that it opened and
// what it carried.
func (n *Near) spliced(nc net.Conn, c *proto.Conn, from string) {
	n.Log("tcp " + from + " opened")

	sent, got := Splice(nc, c, &n.meter)

	n.Log("tcp " + from + " closed, " + size(sent) + " sent, " + size(got) + " received")
}

// listenUDP listens on the port here and carries what is sent to it to the
// target on the other machine.
func (n *Near) listenUDP(ctx context.Context) {
	s := said{log: n.Log}
	addr := n.Forward.Listen

	for ctx.Err() == nil {
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			s.say("udp: can't listen on " + addr + ": " + why(err) + " (trying again)")

			if !wait(ctx, retryEvery) {
				return
			}

			continue
		}

		s.say("udp: listening on " + addr)

		u := newUDPListen(pc, make(queue, udpQueue), &n.meter, n.Log)
		lctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(lctx, func() { _ = pc.Close() })

		linked := make(chan struct{})

		go func() {
			defer close(linked)

			n.linkUDP(lctx, u)
		}()

		u.read()
		cancel()
		stop()

		<-linked
	}
}

// linkUDP carries u's datagrams to the other machine, on a stream opened
// with the first of them and closed once every flow was forgotten: a port
// nothing uses keeps no connection to the other machine.
func (n *Near) linkUDP(ctx context.Context, u *udpListen) {
	s := said{log: n.Log}

	sweep := time.NewTicker(udpSweep)
	defer sweep.Stop()

	for {
		var first []byte

		select {
		case first = <-u.out:
		case now := <-sweep.C:
			u.sweep(now)

			continue
		case <-ctx.Done():
			return
		}

		c, _, err := n.open(proto.ForwardReq{Op: proto.ForwardUDP, Addr: n.Forward.Target})
		if err != nil {
			// The datagram is lost, as on any way that is down.
			s.say("udp: " + err.Error() + " (trying again)")

			if !wait(ctx, retryEvery) {
				return
			}

			continue
		}

		s.last = ""

		n.streamUDP(ctx, c, u, first, sweep)
	}
}

// streamUDP carries u's datagrams over stream c, first being the one it was
// opened for, until no flow is left, the stream is lost or ctx is done.
func (n *Near) streamUDP(ctx context.Context, c *proto.Conn, u *udpListen, first []byte, sweep *time.Ticker) {
	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	// A write the link holds up is let go when the port stops.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	lost := make(chan struct{})

	go func() {
		defer close(lost)

		for {
			mt, p, err := c.Read()
			if err != nil {
				return
			}

			switch mt {
			case proto.MsgData:
				u.deliver(p)
			case proto.MsgBye:
				return
			}
		}
	}()

	frame, open := first, true

	for open && c.Write(proto.MsgData, frame) == nil {
		for frame = nil; open && frame == nil; {
			select {
			case frame = <-u.out:
			case now := <-sweep.C:
				open = u.sweep(now) > 0
			case <-lost:
				open = false
			}
		}
	}

	stop()

	_ = c.Close()

	<-lost
}

// listenThere has the other machine listen on the port, and carries what
// reaches it there to the target from this machine.
func (n *Near) listenThere(ctx context.Context) {
	s := said{log: n.Log}
	backoff := time.Second

	for ctx.Err() == nil {
		c, ok, err := n.open(proto.ForwardReq{Op: proto.ForwardListen, Addr: n.Forward.Listen})
		if err != nil {
			s.say(err.Error() + " (trying again)")

			if !wait(ctx, backoff) {
				return
			}

			backoff = min(2*backoff, maxBackoff)

			continue
		}

		backoff = time.Second

		n.follow(ctx, c, ok, &s)

		_ = c.Close()

		if ctx.Err() == nil {
			s.say("lost " + n.Peer + " (trying again)")
		}
	}
}

// follow serves the listener the other machine opened for stream c, whose OK
// carried ok, until the stream is lost or ctx is done: it takes up the
// connections the listener announces, and sends its datagrams on.
func (n *Near) follow(ctx context.Context, c *proto.Conn, ok []byte, s *said) {
	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	u := newUDPDial(n.Forward.Target, make(queue, udpQueue), &n.meter, n.Log)
	defer u.close()

	done := make(chan struct{})
	defer close(done)

	go pump(c, u.out, done)
	go sweepUntil(u.sweep, done)

	var (
		st       proto.ForwardListening
		tcp, udp said
	)

	tcp.log, udp.log = n.Log, n.Log
	s.last = ""

	listening := func(payload []byte) {
		// Anew each time: what is left out of the payload is what no longer
		// fails.
		var now proto.ForwardListening
		if json.Unmarshal(payload, &now) != nil {
			return
		}

		st = now

		tcp.say(n.there("tcp", st.TCP))
		udp.say(n.there("udp", st.UDP))
	}

	listening(ok)

	for {
		mt, p, err := c.Read()
		if err != nil {
			return
		}

		switch mt {
		case proto.MsgBye:
			// A server on the way is stopping, or restarting.
			return
		case proto.MsgOK:
			listening(p)
		case proto.MsgData:
			u.deliver(p)
		case proto.MsgEntry:
			var conn proto.ForwardConn
			if json.Unmarshal(p, &conn) == nil {
				go n.claim(st.Listener, conn)
			}
		}
	}
}

// there says whether the other machine listens on the port for protocol
// network: failed is why it doesn't, or empty.
func (n *Near) there(network, failed string) string {
	on := n.Forward.Listen + " on " + n.Peer

	if failed != "" {
		return network + ": can't listen on " + on + ": " + failed + " (trying again)"
	}

	return network + ": listening on " + on
}

// claim takes up connection conn, which the other machine's listener
// accepted, and carries it to the target from here — or has it closed, when
// the target can't be reached.
func (n *Near) claim(listener string, conn proto.ForwardConn) {
	req := proto.ForwardReq{Op: proto.ForwardClaim, Listener: listener, Conn: conn.ID}

	nc, err := net.DialTimeout("tcp", n.Forward.Target, dialTimeout)
	if err != nil {
		n.Log("tcp " + conn.From + " refused: can't reach " + n.Forward.Target + ": " + why(err))

		req.Drop = true

		if c, _, err := n.open(req); err == nil {
			_ = c.Close()
		}

		return
	}

	c, _, err := n.open(req)
	if err != nil {
		_ = nc.Close()

		n.Log("tcp " + conn.From + " refused: " + err.Error())

		return
	}

	n.spliced(nc, c, conn.From)
}
