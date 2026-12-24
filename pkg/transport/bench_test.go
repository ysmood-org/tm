package transport_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transport"
	"github.com/ysmood-org/tm/pkg/transport/transporttest"
	"github.com/ysmood/got"
)

// tunneled is the two ends of a stream through a tunnel on this computer, and
// what dials another, its end elsewhere read and dropped.
func tunneled(b *testing.B) (here, there net.Conn, dial func() net.Conn) {
	b.Helper()

	g := got.T(b)
	opt := transport.Options{DERPMapURL: transporttest.Relay(b), Identity: transport.NewIdentity()}

	share, err := transport.Listen(context.Background(), transport.NewKeys(), opt)
	g.E(err)
	b.Cleanup(func() { _ = share.Close() })

	tun := transport.NewTunnel(share.Addr(), opt)

	b.Cleanup(func() { _ = tun.Close() })

	accepted := make(chan net.Conn, 1)

	go func() {
		for {
			c, err := share.Accept()
			if err != nil {
				return
			}

			if _, err := share.Identify(c); err == nil {
				accepted <- c
			}
		}
	}()

	pair := func() (net.Conn, net.Conn) {
		c, err := tun.Dial(context.Background())
		g.E(err)

		return c, <-accepted
	}

	here, there = pair()

	return here, there, func() net.Conn {
		c, other := pair()
		_ = other.Close()

		return c
	}
}

// How fast what one machine sends another crosses: what a terminal prints, which
// compresses well, and what doesn't at all.
func BenchmarkTunnelThroughput(b *testing.B) {
	random := make([]byte, 64<<10)
	_, _ = rand.Read(random)

	var log bytes.Buffer
	for i := 0; log.Len() < len(random); i++ {
		_, _ = fmt.Fprintf(&log, "2026-01-02 15:04:05 INFO request %d served in %dms\r\n", i, i%97)
	}

	for _, what := range []struct {
		name string
		data []byte
	}{{"log", log.Bytes()}, {"random", random}} {
		b.Run(what.name, func(b *testing.B) {
			g := got.T(b)
			here, there, _ := tunneled(b)
			a, z := proto.NewConn(here), proto.NewConn(there)

			// What was written and not read yet, so that what is measured is what
			// crossed, not what waits on the way.
			under := make(chan struct{}, 16)

			go func() {
				for {
					if _, _, err := z.Read(); err != nil {
						return
					}

					<-under
				}
			}()

			b.SetBytes(int64(len(what.data)))

			for b.Loop() {
				under <- struct{}{}

				g.E(a.Write(proto.MsgOutput, what.data))
			}
		})
	}
}

// How long a key takes there and its echo back, on this computer: what the
// tunnel adds to the link's own round trip.
func BenchmarkTunnelRoundTrip(b *testing.B) {
	g := got.T(b)
	here, there, _ := tunneled(b)

	go func() { _, _ = io.Copy(there, there) }()

	buf := make([]byte, 1)

	for b.Loop() {
		_, err := here.Write([]byte("k"))
		g.E(err)

		_, err = io.ReadFull(here, buf)
		g.E(err)
	}
}

// How long another stream through a tunnel that is up takes to open, as each
// attach and each history does.
func BenchmarkTunnelDial(b *testing.B) {
	_, _, dial := tunneled(b)

	for b.Loop() {
		_ = dial().Close()
	}
}
