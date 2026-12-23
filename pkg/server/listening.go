package server

import (
	"cmp"
	"slices"

	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood-org/tm/pkg/proto"
)

// Ports is the ports something listens on at this machine, each with the
// process that does: what /forward-port lists to forward to, here or on
// another machine, which sees no more of this one than a shell of the
// namespace it came in through shows it.
func (c *Core) Ports(string) ([]proto.Port, error) {
	list, err := proc.Listeners()
	if err != nil {
		return nil, err
	}

	return listedPorts(list), nil
}

// localhost is the host a port listened on at the loopback address, or at
// every address, is reached at from its own machine.
const localhost = "localhost"

// listedPorts makes the list of ports out of the sockets that listen: a port
// once for each host it is reached at, whether TCP, UDP or both take it and
// however many sockets and processes do — a server listens on IPv4 and IPv6
// apart, and its workers each have the socket. The process named is one that
// takes its TCP, when any does, and of those the one with the lowest id, the
// first started as a rule. Ports that take TCP come first, the rest after
// them, each lot by port.
func listedPorts(list []proc.Listener) []proto.Port {
	type key struct {
		host string
		port uint16
	}

	// The first socket of a port, in this order, is the one whose process is
	// named.
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b proc.Listener) int {
		return cmp.Or(falseFirst(a.UDP, b.UDP), falseFirst(a.PID == 0, b.PID == 0), cmp.Compare(a.PID, b.PID))
	})

	var (
		ports []proto.Port
		at    = map[key]int{}
		// only6 says, for each port, that it is listened on at the IPv6
		// loopback address alone: "localhost" may not be that address to what
		// forwards.
		only6 []bool
	)

	for _, l := range list {
		host, six := localhost, l.Addr.Is6() && l.Addr.IsLoopback()
		if !l.Addr.IsUnspecified() && !l.Addr.IsLoopback() {
			host = l.Addr.String()
		}

		i, ok := at[key{host, l.Port}]
		if !ok {
			i, at[key{host, l.Port}] = len(ports), len(ports)
			ports = append(ports, proto.Port{Host: host, Port: int(l.Port), PID: l.PID, Args: l.Args})
			only6 = append(only6, true)
		}

		ports[i].TCP, ports[i].UDP = ports[i].TCP || !l.UDP, ports[i].UDP || l.UDP
		only6[i] = only6[i] && six
	}

	for i, six := range only6 {
		if six {
			ports[i].Host = "::1"
		}
	}

	slices.SortStableFunc(ports, func(a, b proto.Port) int {
		return cmp.Or(falseFirst(!a.TCP, !b.TCP), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Host, b.Host))
	})

	return ports
}

// falseFirst orders false before true.
func falseFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}
