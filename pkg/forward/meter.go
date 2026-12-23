package forward

import (
	"sync/atomic"

	"github.com/ysmood-org/tm/pkg/proto"
)

// meter counts the bytes a forwarded port carries as they cross, those of its
// connections and of its datagrams: sent to the other machine, and received
// from it. A nil one counts nothing.
type meter struct{ sent, received atomic.Int64 }

func (m *meter) send(n int) {
	if m != nil {
		m.sent.Add(int64(n))
	}
}

func (m *meter) receive(n int) {
	if m != nil {
		m.received.Add(int64(n))
	}
}

// Traffic is how much the port has carried until now, with what it had before
// this Near (see Near.Carried).
func (n *Near) Traffic() proto.Traffic {
	return proto.Traffic{
		Sent:     n.Carried.Sent + n.meter.sent.Load(),
		Received: n.Carried.Received + n.meter.received.Load(),
	}
}
