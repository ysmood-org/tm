package proc

import (
	"net/netip"
	"strings"
	"syscall"
	"testing"

	"github.com/shirou/gopsutil/v4/net"
	"github.com/ysmood/got"
)

// A command line is kept on one line, and one too long keeps its start and
// its end.
func TestCmdline(t *testing.T) {
	g := got.T(t)

	g.Eq(cmdline([]string{"node", "a b.js\n", "", "\x1b[1m--port", "3000"}), "node a b.js [1m--port 3000")

	long := cmdline([]string{"java", "-cp", strings.Repeat("x", 500), "com.example.Main"})
	g.Len([]rune(long), maxArgs)
	g.True(strings.HasPrefix(long, "java -cp xxx"))
	g.True(strings.HasSuffix(long, "xxx com.example.Main"))
	g.Has(long, " ... ")
}

// Of the machine's sockets, those that take what is sent to a port are kept:
// a TCP one that listens, a UDP one connected to nothing. Every address is
// the unspecified one, however the system says it.
func TestListener(t *testing.T) {
	g := got.T(t)

	sock := func(kind uint32, local string, port uint32, status string, far uint32) net.ConnectionStat {
		return net.ConnectionStat{
			Type: kind, Status: status, Pid: 7,
			Laddr: net.Addr{IP: local, Port: port}, Raddr: net.Addr{Port: far},
		}
	}

	keep := func(c net.ConnectionStat) Listener {
		l, ok := listener(c)
		g.True(ok)

		return l
	}

	const tcp, udp = syscall.SOCK_STREAM, syscall.SOCK_DGRAM

	g.Eq(keep(sock(tcp, "127.0.0.1", 8080, listening, 0)),
		Listener{Addr: netip.MustParseAddr("127.0.0.1"), Port: 8080, PID: 7})
	g.Eq(keep(sock(tcp, "*", 22, listening, 0)), Listener{Addr: netip.IPv6Unspecified(), Port: 22, PID: 7})
	g.Eq(keep(sock(tcp, "::ffff:10.0.0.5", 53, listening, 0)),
		Listener{Addr: netip.MustParseAddr("10.0.0.5"), Port: 53, PID: 7})
	g.Eq(keep(sock(udp, "fe80::1%en0", 5353, "", 0)),
		Listener{UDP: true, Addr: netip.MustParseAddr("fe80::1"), Port: 5353, PID: 7})

	for _, c := range []net.ConnectionStat{
		sock(tcp, "127.0.0.1", 8080, "ESTABLISHED", 51000),
		sock(udp, "10.0.0.5", 60424, "", 443),
		sock(udp, "*", 0, "", 0),
		sock(tcp, "nowhere", 80, listening, 0),
	} {
		_, ok := listener(c)
		g.False(ok)
	}
}
