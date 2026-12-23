package proto

// A forwarded port (/forward-port) is listened on at one machine and reaches
// an address from the other: the machine a session runs on, and the machine
// of the connected namespace the session is listed in. Both TCP and UDP of the
// port are forwarded. The session's program holds this machine's end, and
// opens every stream; the other machine's server holds the other end.
//
// A forward stream (KindForward) opens with a MsgForward, which the other
// machine's server answers with a MsgOK. What follows depends on its Op:
//
//   - ForwardDial: the other machine connects to Addr over TCP, and the stream
//     carries that connection: MsgData frames of its bytes each way, and a
//     MsgDone from an end whose side sent all it had. One stream a connection.
//   - ForwardUDP: the stream carries datagrams to and from Addr on the other
//     machine, a MsgData each, led by the id of its flow (see FlowFrame): the
//     datagrams of one sender, which get a socket of their own there.
//   - ForwardListen: the other machine listens on Addr, TCP and UDP, for as
//     long as the stream is open. Its MsgOK is a ForwardListening. It then
//     announces each TCP connection with a MsgEntry (a ForwardConn), which is
//     taken up on a stream of its own (ForwardClaim), and carries the UDP
//     datagrams as a ForwardUDP stream does, the flows being the senders
//     there. A later MsgOK says again what it listens on, once that changed.
//   - ForwardClaim: the stream carries connection Conn of listener Listener,
//     as a ForwardDial stream carries the one it made — or, with Drop, the
//     connection is closed: where it was to go can't be reached.

// Forward ops (see ForwardReq.Op).
const (
	ForwardDial   = "dial"
	ForwardUDP    = "udp"
	ForwardListen = "listen"
	ForwardClaim  = "claim"
)

// Forward is a port forwarded between this machine and the machine of a
// connected namespace.
type Forward struct {
	// Remote says the port is listened on at the other machine and reaches
	// Target from this one; otherwise it is listened on here and reaches Target
	// from the other.
	Remote bool `json:"remote,omitempty"`
	// Listen is the address listened on, host and port, and Target the one its
	// connections and datagrams go to.
	Listen string `json:"listen"`
	Target string `json:"target"`
}

// Traffic is how many bytes a forwarded port has carried, of its TCP
// connections and UDP datagrams: sent to the other machine, and received from
// it.
type Traffic struct {
	Sent     int64 `json:"sent"`
	Received int64 `json:"received"`
}

// Port is a port of a machine that something there listens on: what
// /forward-port lists to forward to (see OpPortsList).
type Port struct {
	// Host is where the machine reaches the port itself: "localhost" for one
	// listened on at its loopback address or at every address it has, else the
	// one address it is listened on at.
	Host string `json:"host"`
	Port int    `json:"port"`
	// TCP and UDP say which of the two the port takes.
	TCP bool `json:"tcp,omitempty"`
	UDP bool `json:"udp,omitempty"`
	// PID is the process that listens, and Args its command line: 0 and ""
	// for one the machine's tm may not look at, as another user's.
	PID  int    `json:"pid,omitempty"`
	Args string `json:"args,omitempty"`
}

// ForwardReq is the payload of a MsgForward frame, in JSON.
type ForwardReq struct {
	// NS is the connected namespace whose machine is the other end.
	NS string `json:"ns"`
	// Op is what the stream is for, one of the Forward* ops.
	Op string `json:"op"`
	// Addr is the address the other machine connects or sends to, or listens
	// on.
	Addr string `json:"addr,omitempty"`
	// Listener and Conn name the connection a ForwardClaim takes up, and Drop
	// has it closed instead.
	Listener string `json:"listener,omitempty"`
	Conn     uint64 `json:"conn,omitempty"`
	Drop     bool   `json:"drop,omitempty"`
}

// ForwardListening is the payload, in JSON, of the MsgOK that answers a
// ForwardListen, and of each that follows it.
type ForwardListening struct {
	// Listener names the listener, for the claims of its connections.
	Listener string `json:"listener"`
	// TCP and UDP are why the port isn't listened on for that protocol — it is
	// taken, say — or empty when it is. The other machine keeps trying.
	TCP string `json:"tcp,omitempty"`
	UDP string `json:"udp,omitempty"`
}

// ForwardConn is the payload, in JSON, of the MsgEntry that announces a TCP
// connection a ForwardListen stream's listener accepted.
type ForwardConn struct {
	// ID names the connection in its claim, and From is who connected.
	ID   uint64 `json:"id"`
	From string `json:"from"`
}

// FlowFrame makes the payload of a MsgData frame that carries a UDP
// datagram: the id of its flow, then the datagram.
func FlowFrame(flow uint32, datagram []byte) []byte {
	b := make([]byte, 4, 4+len(datagram))
	b[0], b[1], b[2], b[3] = byte(flow>>24), byte(flow>>16), byte(flow>>8), byte(flow)

	return append(b, datagram...)
}

// CutFlowFrame parses a FlowFrame.
func CutFlowFrame(p []byte) (flow uint32, datagram []byte, ok bool) {
	if len(p) < 4 {
		return 0, nil, false
	}

	return uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3]), p[4:], true
}
