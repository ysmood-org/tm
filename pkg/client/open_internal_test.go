package client

import (
	"errors"
	"net"
	"testing"

	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/proto"
)

// dialTo is a dialer that reaches each of ends in turn, the last one again and
// again, and the count of how often it dialed. An end serves its side of the
// connection, and closes it as it returns.
func dialTo(ends ...func(*proto.Conn)) (dial Dialer, dialed *int) {
	dialed = new(int)

	return func() (net.Conn, error) {
		end := ends[min(*dialed, len(ends)-1)]
		*dialed++

		here, there := net.Pipe()

		go func() {
			c := proto.NewConn(there)
			defer func() { _ = c.Close() }()

			end(c)
		}()

		return here, nil
	}, dialed
}

// A server killed a moment ago may still take a connection, and is gone before
// it answers: the client dials again, and reaches the one that took its place.
// It does so once, and not for a server that answered, whatever it said.
func TestOpenDialsAgain(t *testing.T) {
	g := got.T(t)

	dying := func(c *proto.Conn) { _, _, _ = c.Read() }
	welcomes := func(c *proto.Conn) {
		_, _, _ = c.Read()
		_ = c.Write(proto.MsgWelcome, proto.Welcome{Proto: proto.Version, Host: "next"}.Encode())
		_, _, _ = c.Read() // until the client is done with it
	}
	refuses := func(c *proto.Conn) {
		_, _, _ = c.Read()
		_ = c.WriteString(proto.MsgError, "go away")
	}

	dial, dialed := dialTo(dying, welcomes)
	c := &Client{dial: dial}

	pc, w, err := c.open(proto.KindAttach)
	g.E(err)
	g.Eq(w.Host, "next")
	g.Eq(*dialed, 2)
	g.E(pc.Close())

	dial, dialed = dialTo(dying)
	c = &Client{dial: dial}

	_, _, err = c.open(proto.KindAttach)
	g.Err(err)
	g.Eq(*dialed, 2)

	dial, dialed = dialTo(refuses, welcomes)
	c = &Client{dial: dial}

	_, _, err = c.open(proto.KindAttach)

	var refused *proto.RemoteError

	g.True(errors.As(err, &refused))
	g.Eq(*dialed, 1)
}
