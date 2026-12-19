package proc

import (
	"net/netip"
	"strings"
	"syscall"
	"unicode"

	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// Listener is a socket of this machine that takes what is sent to a port: a
// TCP socket that listens, or a UDP socket bound to a port and connected to
// nothing.
type Listener struct {
	// UDP says the socket is a UDP one, TCP otherwise.
	UDP bool
	// Addr is the address the socket is bound to: the unspecified one when it
	// takes what reaches any address of the machine.
	Addr netip.Addr
	Port uint16
	// PID is the process that has the socket, and Args its command line; 0 and
	// "" when the process can't be told, as one of another user's can't.
	PID  int
	Args string
}

// Listeners is the sockets of this machine that take what is sent to a port,
// each with the command line of its process, as far as the user running tm
// may see them: on macOS, where lsof is asked, that is only the sockets of
// that user's own processes, and on Linux every socket, with the process of
// those. They are in no order, and a socket several processes share is there
// once for each.
func Listeners() ([]Listener, error) {
	conns, err := net.Connections("inet")
	if err != nil {
		return nil, err
	}

	var (
		list []Listener
		args = map[int32]string{}
	)

	for _, c := range conns {
		l, ok := listener(c)
		if !ok {
			continue
		}

		if _, asked := args[c.Pid]; !asked && c.Pid > 0 {
			args[c.Pid] = ""

			if p, err := process.NewProcess(c.Pid); err == nil {
				argv, _ := p.CmdlineSlice()
				args[c.Pid] = cmdline(argv)
			}
		}

		l.Args = args[c.Pid]
		list = append(list, l)
	}

	return list, nil
}

// listening is the state of a TCP socket that listens.
const listening = "LISTEN"

// listener is socket c as a Listener, when it is one: a TCP socket in the
// listening state, or a UDP one with no address at its other end.
func listener(c net.ConnectionStat) (Listener, bool) {
	udp := c.Type == syscall.SOCK_DGRAM
	if c.Laddr.Port == 0 || c.Laddr.Port > 0xffff || udp && c.Raddr.Port != 0 || !udp && c.Status != listening {
		return Listener{}, false
	}

	// Every address is "*" where lsof says it.
	addr := netip.IPv6Unspecified()

	if c.Laddr.IP != "*" {
		var err error
		if addr, err = netip.ParseAddr(c.Laddr.IP); err != nil {
			return Listener{}, false
		}
	}

	return Listener{UDP: udp, Addr: addr.Unmap().WithZone(""), Port: uint16(c.Laddr.Port), PID: int(c.Pid)}, true
}

// The most of a command line that is kept, and how much of that is its end:
// a long one — a class path, a browser's flags — says what it runs at its
// start and often again at its end.
const (
	maxArgs  = 240
	tailArgs = 80
)

// cmdline is a command line made of args, on one line: what is not printable
// in them is a space, and one too long has its middle left out.
func cmdline(args []string) string {
	line := strings.Join(strings.FieldsFunc(strings.Join(args, " "), func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")

	if r := []rune(line); len(r) > maxArgs {
		const gap = " ... "

		line = string(r[:maxArgs-tailArgs-len(gap)]) + gap + string(r[len(r)-tailArgs:])
	}

	return line
}
