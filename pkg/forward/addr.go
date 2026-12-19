// Package forward carries a forwarded port (/forward-port) between two
// machines: the TCP connections made to it and the UDP datagrams sent to it,
// over the streams tm's servers relay (see proto.KindForward).
//
// One machine listens and the other reaches the target. Near is the end the
// port's session runs: this machine's, which opens every stream. Far is the
// other machine's, in its server.
package forward

import (
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/ysmood/tm/pkg/proto"
)

// ListenAddr completes what was typed for the address to listen on. A port
// alone listens on the machine's loopback address, so only that machine
// reaches the port; ":port" or "*:port" listens on every address it has.
func ListenAddr(typed string) (string, error) {
	host, port, err := split(typed, "127.0.0.1")
	if err != nil {
		return "", err
	}

	if host == "*" {
		host = ""
	}

	return net.JoinHostPort(host, port), nil
}

// TargetAddr completes what was typed for the address a forwarded port goes
// to. A port alone is that port of the machine reaching it.
func TargetAddr(typed string) (string, error) {
	host, port, err := split(typed, "localhost")
	if err != nil {
		return "", err
	}

	if host == "" || host == "*" {
		return "", errors.New("name the host the port is on, as in localhost:" + port)
	}

	return net.JoinHostPort(host, port), nil
}

// Port is the port of address addr, or "" when it has none.
func Port(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}

	return port
}

// split takes typed apart into a host and a port, the host being alone when
// only a port was typed.
func split(typed, alone string) (host, port string, err error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return "", "", errors.New("type a port, as in 8080")
	}

	host, port = alone, typed

	if strings.Contains(typed, ":") {
		if host, port, err = net.SplitHostPort(typed); err != nil {
			return "", "", errors.New("not an address: " + typed + " (type a port, or host:port)")
		}
	}

	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", "", errors.New("not a port: " + port + " (1 to 65535)")
	}

	return host, port, nil
}

// Check completes the addresses of f, as ListenAddr and TargetAddr do what was
// typed.
func Check(f proto.Forward) (proto.Forward, error) {
	var err error

	if f.Listen, err = ListenAddr(f.Listen); err != nil {
		return f, err
	}

	if f.Target, err = TargetAddr(f.Target); err != nil {
		return f, err
	}

	return f, nil
}

// Describe says what f forwards, peer being what the other machine is
// called: where it listens, then where that goes.
func Describe(f proto.Forward, peer string) string {
	if f.Remote {
		return f.Listen + " on " + peer + " -> " + f.Target + " here"
	}

	return f.Listen + " here -> " + f.Target + " on " + peer
}

// why is err without the address and the operation a net error leads with,
// which the line it goes into already says.
func why(err error) string {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err.Error()
	}

	return err.Error()
}
