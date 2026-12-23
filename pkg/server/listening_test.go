//go:build unix

package server

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// The sockets that listen are listed a port at a time: once for each host it
// is reached at, with the process that takes its TCP, those that take TCP
// first.
func TestListedPorts(t *testing.T) {
	g := got.T(t)

	ip := netip.MustParseAddr

	g.Eq(listedPorts([]proc.Listener{
		{UDP: true, Addr: netip.IPv4Unspecified(), Port: 5353, PID: 40, Args: "browser"},
		{UDP: true, Addr: netip.IPv4Unspecified(), Port: 5353, PID: 30, Args: "player"},
		// A server on both families, its workers holding the socket too, and
		// its UDP in another process.
		{Addr: ip("127.0.0.1"), Port: 3000, PID: 12, Args: "node worker"},
		{Addr: ip("::1"), Port: 3000, PID: 11, Args: "node server.js"},
		{UDP: true, Addr: ip("127.0.0.1"), Port: 3000, PID: 5, Args: "quic"},
		// One address alone, and the IPv6 loopback alone.
		{Addr: ip("10.0.0.5"), Port: 53, PID: 7, Args: "dnsmasq"},
		{Addr: ip("::1"), Port: 9000, PID: 8, Args: "six"},
		// Another user's.
		{Addr: netip.IPv6Unspecified(), Port: 22},
	}), []proto.Port{
		{Host: localhost, Port: 22, TCP: true},
		{Host: "10.0.0.5", Port: 53, TCP: true, PID: 7, Args: "dnsmasq"},
		{Host: localhost, Port: 3000, TCP: true, UDP: true, PID: 11, Args: "node server.js"},
		{Host: "::1", Port: 9000, TCP: true, PID: 8, Args: "six"},
		{Host: localhost, Port: 5353, UDP: true, PID: 30, Args: "player"},
	})
}

// /forward-port learns what listens on the machine of a connected namespace
// from its server, and on this machine from this one's: the port, and the
// process that listens.
func TestRemotePorts(t *testing.T) {
	a, b, work := connected(t, "")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	a.E(err)
	a.Cleanup(func() { _ = ln.Close() })

	port := ln.Addr().(*net.TCPAddr).Port

	find := func(list []proto.Port, err error) proto.Port {
		a.E(err)

		for _, p := range list {
			if p.Port == port {
				return p
			}
		}

		a.Fatalf("port %d is not listed: %+v", port, list)

		return proto.Port{}
	}

	b.eventually("the namespace is connected", func() bool {
		_, err := b.c.Ports(work)

		return err == nil
	})

	for _, p := range []proto.Port{find(b.c.Ports(work)), find(b.c.Ports("")), find(a.c.Ports(work))} {
		a.Eq(p.Host, localhost)
		a.True(p.TCP)
		a.Eq(p.PID, os.Getpid())
		a.Has(p.Args, filepath.Base(os.Args[0]))
	}
}
