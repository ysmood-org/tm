//go:build linux || darwin

package proc_test

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood/got"
)

// A port this process listens on is among the machine's, TCP and UDP, with
// the process and its command line.
func TestListeners(t *testing.T) {
	g := got.T(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	g.E(err)
	g.Cleanup(func() { _ = ln.Close() })

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	g.E(err)
	g.Cleanup(func() { _ = pc.Close() })

	list, err := proc.Listeners()
	g.E(err)

	find := func(udp bool, addr net.Addr) proc.Listener {
		at := netip.MustParseAddrPort(addr.String())

		for _, l := range list {
			if l.UDP == udp && l.PID == os.Getpid() && l.Addr == at.Addr() && l.Port == at.Port() {
				return l
			}
		}

		g.Fatalf("%v is not listed: %+v", addr, list)

		return proc.Listener{}
	}

	g.Has(find(false, ln.Addr()).Args, filepath.Base(os.Args[0]))
	g.Has(find(true, pc.LocalAddr()).Args, filepath.Base(os.Args[0]))
}
