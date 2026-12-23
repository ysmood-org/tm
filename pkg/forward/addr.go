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

// The hosts an address has when only its port was typed: listened on at the
// loopback address, and reached at localhost.
const (
	listenAlone = "127.0.0.1"
	targetAlone = "localhost"
)

// ListenAddr completes what was typed for the address to listen on. A port
// alone listens on the machine's loopback address, so only that machine
// reaches the port; ":port" or "*:port" listens on every address it has.
func ListenAddr(typed string) (string, error) {
	host, port, err := split(typed, listenAlone)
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
	host, port, err := split(typed, targetAlone)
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
// called: where it listens, then where that goes, each address as short as it
// can be typed (see brief): "listen 8080 -> devbox 5432" listens on 8080 here
// and goes to 5432 of devbox, and "listen 8080 <- devbox 5432" listens on 8080
// of devbox and goes to 5432 here. The arrow points from the machine that
// listens, as /forward-port's "here -> devbox" and "here <- devbox" do.
func Describe(f proto.Forward, peer string) string {
	arrow := " -> "
	if f.Remote {
		arrow = " <- "
	}

	return "listen " + brief(f.Listen, listenAlone) + arrow + peer + " " + brief(f.Target, targetAlone)
}

// brief is addr as short as it can be typed: its port alone when its host is
// alone, the host a port typed alone has, and "*:port" when it is every
// address the machine has.
func brief(addr, alone string) string {
	host, port, err := net.SplitHostPort(addr)

	switch {
	case err != nil:
		return addr
	case host == alone:
		return port
	case host == "":
		return "*:" + port
	}

	return addr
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
