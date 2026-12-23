package forward

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Far is the end of forwarded ports a machine's server holds for the
// machines that connected its namespaces: it reaches the targets of the ports
// they listen on, and listens on the ports that reach theirs.
type Far struct {
	mu        sync.Mutex
	listeners map[string]*listener
}

// NewFar makes a Far that holds no port yet.
func NewFar() *Far { return &Far{listeners: map[string]*listener{}} }

// Serve serves forward stream c, which opened with req, to its end.
func (f *Far) Serve(c *proto.Conn, req proto.ForwardReq) {
	switch req.Op {
	case proto.ForwardDial:
		serveDial(c, req.Addr)
	case proto.ForwardUDP:
		serveUDP(c, req.Addr)
	case proto.ForwardListen:
		f.serveListen(c, req.Addr)
	case proto.ForwardClaim:
		f.serveClaim(c, req)
	default:
		_ = c.WriteString(proto.MsgError, "unknown forward request: "+req.Op)
	}
}

// serveDial connects to addr and carries the connection on c.
func serveDial(c *proto.Conn, addr string) {
	nc, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		_ = c.WriteString(proto.MsgError, "can't reach "+addr+": "+why(err))

		return
	}

	if c.Write(proto.MsgOK, nil) != nil {
		_ = nc.Close()

		return
	}

	Splice(nc, c, nil)
}

// serveUDP sends the datagrams c carries to addr, and what it answers back.
func serveUDP(c *proto.Conn, addr string) {
	if c.Write(proto.MsgOK, nil) != nil {
		return
	}

	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	u := newUDPDial(addr, make(queue, udpQueue), nil, nil)
	defer u.close()

	done := make(chan struct{})
	defer close(done)

	go pump(c, u.out, done)
	go sweepUntil(u.sweep, done)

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
}

// listener is a port this machine listens on for another, for as long as
// the stream that asked for it is open.
type listener struct {
	c    *proto.Conn
	addr string
	out  queue

	mu sync.Mutex
	// st is what the other end was last told of the listener.
	st proto.ForwardListening
	// pending is the connections accepted and not taken up yet, by id.
	pending map[uint64]net.Conn
	next    uint64
	// udp is the port's UDP end once it listens, and open what to close when
	// the listener ends, which closed says it has.
	udp    *udpListen
	open   []interface{ Close() error }
	closed bool
	done   chan struct{}
}

// serveListen listens on addr, TCP and UDP, until c ends: it announces the
// connections made to it there, for the other end to take up, and carries
// its datagrams. A protocol whose port is taken is tried again every
// retryEvery, and c is told when that changed.
func (f *Far) serveListen(c *proto.Conn, addr string) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		_ = c.WriteString(proto.MsgError, "not an address to listen on: "+addr)

		return
	}

	l := newListener(c, addr)

	f.mu.Lock()
	f.listeners[l.st.Listener] = l
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		delete(f.listeners, l.st.Listener)
		f.mu.Unlock()

		l.close()
	}()

	tcp, udp := l.listenTCP(), l.listenUDP()

	if !l.report() {
		return
	}

	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	go pump(c, l.out, l.done)
	go l.sweep()

	if !tcp || !udp {
		go l.retry(tcp, udp)
	}

	l.receive()
}

// newListener makes the listener stream c asked for on addr, which listens
// on nothing yet, under a name nothing else could guess: whoever names it
// takes up its connections.
func newListener(c *proto.Conn, addr string) *listener {
	token := make([]byte, 16)
	_, _ = rand.Read(token)

	return &listener{
		c: c, addr: addr, out: make(queue, udpQueue),
		st:      proto.ForwardListening{Listener: hex.EncodeToString(token)},
		pending: map[uint64]net.Conn{},
		done:    make(chan struct{}),
	}
}

// receive sends the datagrams the listener's stream carries to the senders
// of their flows, until the stream ends — or says, with a Bye, that it is
// over at the other end: the port is then let go, and closing the stream says
// so.
func (l *listener) receive() {
	for {
		mt, p, err := l.c.Read()
		if err != nil || mt == proto.MsgBye {
			return
		}

		if mt != proto.MsgData {
			continue
		}

		l.mu.Lock()
		u := l.udp
		l.mu.Unlock()

		if u != nil {
			u.deliver(p)
		}
	}
}

// report tells the other end what the listener listens on, reporting whether
// it could.
func (l *listener) report() bool {
	l.mu.Lock()
	data, err := json.Marshal(l.st)
	l.mu.Unlock()

	return err == nil && l.c.Write(proto.MsgOK, data) == nil
}

// retry tries the protocols that don't listen yet (tcp and udp say which do)
// every retryEvery, until both do or the listener ends.
func (l *listener) retry(tcp, udp bool) {
	t := time.NewTicker(retryEvery)
	defer t.Stop()

	for !tcp || !udp {
		select {
		case <-t.C:
		case <-l.done:
			return
		}

		l.mu.Lock()
		before := l.st
		l.mu.Unlock()

		if !tcp {
			tcp = l.listenTCP()
		}

		if !udp {
			udp = l.listenUDP()
		}

		l.mu.Lock()
		changed := l.st != before
		l.mu.Unlock()

		if changed && !l.report() {
			return
		}
	}
}

// keep records listener ln, which came up — or err, why it didn't — as what
// *failed says of its protocol, reporting whether it is kept: not when it
// failed, nor when the listener ended meanwhile.
func (l *listener) keep(ln interface{ Close() error }, err error, failed *string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if err != nil {
		*failed = why(err)

		return false
	}

	if l.closed {
		_ = ln.Close()

		return false
	}

	*failed = ""

	l.open = append(l.open, ln)

	return true
}

// listenTCP starts listening for TCP connections, reporting whether it does.
func (l *listener) listenTCP() bool {
	ln, err := net.Listen("tcp", l.addr)
	if !l.keep(ln, err, &l.st.TCP) {
		return false
	}

	go l.accept(ln)

	return true
}

// listenUDP starts listening for datagrams, reporting whether it does.
func (l *listener) listenUDP() bool {
	pc, err := net.ListenPacket("udp", l.addr)
	if !l.keep(pc, err, &l.st.UDP) {
		return false
	}

	u := newUDPListen(pc, l.out, nil, nil)

	l.mu.Lock()
	l.udp = u
	l.mu.Unlock()

	go u.read()

	return true
}

// accept announces the connections made to ln, each of which waits to be
// taken up for claimTimeout.
func (l *listener) accept(ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}

		l.mu.Lock()

		if l.closed {
			l.mu.Unlock()

			_ = nc.Close()

			return
		}

		l.next++
		id := l.next
		l.pending[id] = nc
		l.mu.Unlock()

		drop := func() {
			if nc := l.take(id); nc != nil {
				_ = nc.Close()
			}
		}

		data, err := json.Marshal(proto.ForwardConn{ID: id, From: nc.RemoteAddr().String()})
		if err != nil || l.c.Write(proto.MsgEntry, data) != nil {
			drop()

			return
		}

		time.AfterFunc(claimTimeout, drop)
	}
}

// take hands connection id over, which is then no longer waiting; nil when
// it isn't.
func (l *listener) take(id uint64) net.Conn {
	l.mu.Lock()
	defer l.mu.Unlock()

	nc := l.pending[id]
	delete(l.pending, id)

	return nc
}

// sweep has the listener's idle UDP flows forgotten until it ends.
func (l *listener) sweep() {
	sweepUntil(func(now time.Time) int {
		l.mu.Lock()
		u := l.udp
		l.mu.Unlock()

		if u == nil {
			return 0
		}

		return u.sweep(now)
	}, l.done)
}

// close stops listening and closes the connections nothing took up. Those
// taken up carry on, each on its own stream.
func (l *listener) close() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return
	}

	l.closed = true
	close(l.done)

	for _, ln := range l.open {
		_ = ln.Close()
	}

	for id, nc := range l.pending {
		_ = nc.Close()

		delete(l.pending, id)
	}
}

// serveClaim carries the connection req names, which a listener of this
// machine accepted, on c — or closes it, when req says to drop it.
func (f *Far) serveClaim(c *proto.Conn, req proto.ForwardReq) {
	f.mu.Lock()
	l := f.listeners[req.Listener]
	f.mu.Unlock()

	var nc net.Conn
	if l != nil {
		nc = l.take(req.Conn)
	}

	if nc == nil {
		_ = c.WriteString(proto.MsgError, "the connection is gone")

		return
	}

	if req.Drop || c.Write(proto.MsgOK, nil) != nil {
		_ = nc.Close()
		_ = c.Write(proto.MsgOK, nil)

		return
	}

	Splice(nc, c, nil)
}
