package forward

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Timing of a forwarded port. Vars, so tests needn't wait them out.
var (
	// dialTimeout bounds a connection to the address a port goes to.
	dialTimeout = 10 * time.Second
	// retryEvery is how long an end waits before it tries again what failed:
	// to listen on a port that was taken, to reach the other machine.
	retryEvery = 5 * time.Second
	// claimTimeout is how long a connection the far end accepted waits to be
	// taken up before it is closed.
	claimTimeout = 15 * time.Second
)

// spliceBuf is how much of a connection is read into one frame.
const spliceBuf = 32 << 10

// Splice carries TCP connection nc over stream c, which the other end
// splices to its own connection, until both directions have ended or either
// is lost, and closes both. It returns how much went each way: sent to the
// other end, and received from it, which m counts too as it goes.
//
// An end whose connection has sent everything says so (MsgDone) and goes on
// receiving, so a connection half closed here is half closed there, and
// nothing still on its way is cut off by the close.
func Splice(nc net.Conn, c *proto.Conn, m *meter) (sent, received int64) {
	// Nothing crosses an idle connection, and nothing else would tell that
	// the way to the other machine is gone.
	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	var got atomic.Int64

	back := make(chan struct{})

	go func() {
		defer close(back)

		receive(nc, c, &got, m)
	}()

	buf := make([]byte, spliceBuf)

	for {
		n, err := nc.Read(buf)
		if n > 0 {
			if c.Write(proto.MsgData, buf[:n]) != nil {
				_ = nc.Close()

				break
			}

			sent += int64(n)

			m.send(n)
		}

		if err == nil {
			continue
		}

		// Its end is the other end's to pass on; anything else ends both ways.
		if !errors.Is(err, io.EOF) || c.Write(proto.MsgDone, nil) != nil {
			_ = c.Close()
		}

		break
	}

	<-back

	_ = nc.Close()
	_ = c.Close()

	return sent, got.Load()
}

// receive writes what stream c carries to connection nc, counting it in got
// and m, until the other end has sent everything or either is lost.
func receive(nc net.Conn, c *proto.Conn, got *atomic.Int64, m *meter) {
	for {
		mt, p, err := c.Read()
		if err != nil {
			_ = nc.Close()

			return
		}

		switch mt {
		case proto.MsgData:
			if _, err := nc.Write(p); err != nil {
				_ = c.Close()
				_ = nc.Close()

				return
			}

			got.Add(int64(len(p)))
			m.receive(len(p))
		case proto.MsgDone:
			closeWrite(nc)

			return
		case proto.MsgBye:
			// The stream is over at the other end, which waits to hear that it
			// is here too.
			_ = nc.Close()
			_ = c.Close()

			return
		}
	}
}

// closeWrite ends what nc sends and leaves it receiving, where the
// connection can; one that can't is closed.
func closeWrite(nc net.Conn) {
	if hc, ok := nc.(interface{ CloseWrite() error }); ok && hc.CloseWrite() == nil {
		return
	}

	_ = nc.Close()
}

// size renders a byte count in binary units, as /status does: "512 B",
// "4.0 KiB".
func size(n int64) string {
	const unit = 1024

	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}

	div, exp := int64(unit), 0
	for q := n / unit; q >= unit && exp < len("KMGTPE")-1; q /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
