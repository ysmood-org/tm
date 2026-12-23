package forward

import (
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// UDP crosses between the machines on a stream, which is ordered and loses
// nothing: a datagram the link is slow to carry holds up the ones behind it,
// where UDP would have lost it. So an end lets only a few wait for the link,
// and drops what arrives meanwhile, as a full buffer on the way would: what a
// program gets is late by a little, or missing, never minutes old.
//
// The datagrams of one sender are a flow: they leave the other machine from a
// socket of their own, so its answers find their way back to that sender. A
// flow that carried nothing for a while is forgotten at both ends, as a NAT
// forgets one.
const (
	// udpQueue is how many datagrams wait for the link before more are dropped.
	udpQueue = 256
	// maxFlows is how many flows an end keeps at once: each holds a socket.
	maxFlows = 1024
	// maxDatagram is the most one datagram holds.
	maxDatagram = 65535
)

// Vars, so tests needn't wait them out.
var (
	// udpIdle is how long a flow carries nothing before it is forgotten.
	udpIdle = 60 * time.Second
	// udpSweep is how often the idle flows are looked for.
	udpSweep = 10 * time.Second
)

// queue is the frames waiting for a stream (see FlowFrame).
type queue chan []byte

// put adds the frame of flow id's datagram, which m counts as sent, or drops
// it when the queue is full.
func (q queue) put(id uint32, datagram []byte, m *meter) {
	select {
	case q <- proto.FlowFrame(id, datagram):
		m.send(len(datagram))
	default:
	}
}

// pump sends the frames of q on c until c fails or stop is closed.
func pump(c *proto.Conn, q queue, stop <-chan struct{}) {
	for {
		select {
		case frame := <-q:
			if c.Write(proto.MsgData, frame) != nil {
				return
			}
		case <-stop:
			return
		}
	}
}

// sweepUntil has the idle flows forgotten, with sweep, every udpSweep until
// stop is closed.
func sweepUntil(sweep func(now time.Time) int, stop <-chan struct{}) {
	t := time.NewTicker(udpSweep)
	defer t.Stop()

	for {
		select {
		case now := <-t.C:
			sweep(now)
		case <-stop:
			return
		}
	}
}

// counts is what a flow carried, in datagrams: sent to the other machine,
// and received from it.
type counts struct{ sent, got int }

func (n counts) String() string {
	return strconv.Itoa(n.sent) + " datagrams sent, " + strconv.Itoa(n.got) + " received"
}

// udpListen is the listening end of a port's UDP: the datagrams that arrive
// on pc go out as frames, a flow a sender, and the frames that come back are
// sent to the sender of their flow.
type udpListen struct {
	pc    net.PacketConn
	out   queue
	meter *meter
	// note is told when a flow starts and ends; nil keeps it quiet.
	note func(line string)

	mu     sync.Mutex
	byAddr map[string]*inFlow
	byID   map[uint32]*inFlow
	next   uint32
}

type inFlow struct {
	counts

	id   uint32
	addr net.Addr
	last time.Time
}

func newUDPListen(pc net.PacketConn, out queue, m *meter, note func(string)) *udpListen {
	return &udpListen{
		pc: pc, out: out, meter: m, note: note,
		byAddr: map[string]*inFlow{}, byID: map[uint32]*inFlow{},
	}
}

// read queues what arrives on the socket, until it is closed.
func (u *udpListen) read() {
	buf := make([]byte, maxDatagram)

	for {
		n, addr, err := u.pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}

			// A sender's port that went away comes back as an error on some
			// systems: the socket is fine.
			time.Sleep(10 * time.Millisecond)

			continue
		}

		if id, ok := u.flow(addr); ok {
			u.out.put(id, buf[:n], u.meter)
		}
	}
}

// flow is the id of sender addr's flow, started when it has none; false when
// there are too many to start another.
func (u *udpListen) flow(addr net.Addr) (uint32, bool) {
	key := addr.String()

	u.mu.Lock()

	f := u.byAddr[key]
	started := f == nil

	if started {
		if len(u.byID) >= maxFlows {
			u.mu.Unlock()

			return 0, false
		}

		u.next++
		f = &inFlow{id: u.next, addr: addr}
		u.byAddr[key], u.byID[f.id] = f, f
	}

	f.last = time.Now()
	f.sent++
	u.mu.Unlock()

	if started && u.note != nil {
		u.note("udp " + key + " opened")
	}

	return f.id, true
}

// deliver sends the datagram of frame, which came back from the other
// machine, to the sender of its flow. One for a flow since forgotten is
// dropped.
func (u *udpListen) deliver(frame []byte) {
	id, datagram, ok := proto.CutFlowFrame(frame)
	if !ok {
		return
	}

	u.mu.Lock()

	f := u.byID[id]
	if f != nil {
		f.last = time.Now()
		f.got++
	}
	u.mu.Unlock()

	if f != nil {
		u.meter.receive(len(datagram))

		_, _ = u.pc.WriteTo(datagram, f.addr)
	}
}

// sweep forgets the flows that carried nothing for udpIdle, and reports how
// many are left.
func (u *udpListen) sweep(now time.Time) int {
	var ended []*inFlow

	u.mu.Lock()

	for key, f := range u.byAddr {
		if now.Sub(f.last) >= udpIdle {
			delete(u.byAddr, key)
			delete(u.byID, f.id)

			ended = append(ended, f)
		}
	}

	left := len(u.byID)
	u.mu.Unlock()

	if u.note != nil {
		for _, f := range ended {
			u.note("udp " + f.addr.String() + " closed, " + f.String())
		}
	}

	return left
}

// udpDial is the end of a port's UDP that reaches the target: the datagram
// of each frame is sent to it from the socket of the frame's flow, and what
// the target answers there goes back as frames of that flow.
type udpDial struct {
	target string
	out    queue
	meter  *meter
	// note is told when a flow starts and ends; nil keeps it quiet.
	note func(line string)

	mu     sync.Mutex
	flows  map[uint32]*outFlow
	closed bool
}

type outFlow struct {
	counts

	conn net.Conn
	last time.Time
}

func newUDPDial(target string, out queue, m *meter, note func(string)) *udpDial {
	return &udpDial{target: target, out: out, meter: m, note: note, flows: map[uint32]*outFlow{}}
}

// deliver sends the datagram of frame to the target, from its flow's socket,
// opened when the flow has none.
func (u *udpDial) deliver(frame []byte) {
	id, datagram, ok := proto.CutFlowFrame(frame)
	if !ok {
		return
	}

	u.mu.Lock()

	f := u.flows[id]
	started := false

	if f == nil && !u.closed && len(u.flows) < maxFlows {
		if conn, err := dialUDP(u.target); err == nil {
			f, started = &outFlow{conn: conn}, true
			u.flows[id] = f

			go u.answers(id, f)
		}
	}

	if f != nil {
		f.last = time.Now()
		f.sent++
	}
	u.mu.Unlock()

	if started && u.note != nil {
		u.note("udp flow " + strconv.FormatUint(uint64(id), 10) + " opened")
	}

	if f != nil {
		u.meter.receive(len(datagram))

		_, _ = f.conn.Write(datagram)
	}
}

// dialUDP opens a socket that sends to target. A name with both kinds of
// address is reached at its IPv4 one, where a datagram is the likelier to be
// expected: nothing says whether one arrived, to try the other.
func dialUDP(target string) (net.Conn, error) {
	if conn, err := net.Dial("udp4", target); err == nil {
		return conn, nil
	}

	return net.Dial("udp", target)
}

// answers queues what the target sends flow id's socket, until it is closed.
func (u *udpDial) answers(id uint32, f *outFlow) {
	buf := make([]byte, maxDatagram)

	for {
		n, err := f.conn.Read(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}

			// Nothing listening at the target comes back as an error on the
			// next read: something may listen there later.
			time.Sleep(10 * time.Millisecond)

			continue
		}

		u.mu.Lock()
		f.last = time.Now()
		f.got++
		u.mu.Unlock()

		u.out.put(id, buf[:n], u.meter)
	}
}

// sweep forgets the flows that carried nothing for udpIdle, closing their
// sockets, and reports how many are left.
func (u *udpDial) sweep(now time.Time) int {
	u.mu.Lock()
	defer u.mu.Unlock()

	for id, f := range u.flows {
		if now.Sub(f.last) >= udpIdle {
			u.end(id, f)
		}
	}

	return len(u.flows)
}

// close forgets every flow, and starts no more.
func (u *udpDial) close() {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.closed = true

	for id, f := range u.flows {
		u.end(id, f)
	}
}

// end forgets flow id. The caller holds u.mu.
func (u *udpDial) end(id uint32, f *outFlow) {
	delete(u.flows, id)

	_ = f.conn.Close()

	if u.note != nil {
		u.note("udp flow " + strconv.FormatUint(uint64(id), 10) + " closed, " + f.String())
	}
}
