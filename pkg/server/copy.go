package server

import (
	"encoding/json"
	"log"
	"time"

	"github.com/ysmood-org/tm/pkg/dirs"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/transfer"
)

// serveCopy serves a copy stream (see proto.KindCopy). One about a namespace
// of another machine is relayed to that machine's server; any other is this
// machine's end of the copy: it receives an upload, or sends a download.
//
// A caller that came in through a shared namespace reads and writes this
// machine's files as its user does, wherever they are: that is no more than
// the shells of the namespace give it.
func (s *Server) serveCopy(c *proto.Conn, scope string) {
	mt, payload, err := c.Read()
	if err != nil {
		return
	}

	var req proto.CopyReq
	if mt != proto.MsgCopy || json.Unmarshal(payload, &req) != nil {
		_ = c.WriteString(proto.MsgError, "expected a copy request")

		return
	}

	if r := s.remoteFor(scope, req.NS); r != nil {
		s.relayRemote(c, r, proto.KindCopy, proto.MsgCopy, payload)

		return
	}

	if req.Upload {
		err = receiveCopy(c, req)
	} else {
		err = sendCopy(c, req)
	}

	if err != nil {
		log.Printf("copy of %s: %v", req.Path, err)
	}
}

// receiveCopy takes an upload into directory req.Path, as req.Name.
func receiveCopy(c *proto.Conn, req proto.CopyReq) error {
	dir, err := dirs.Expand(req.Path)
	if err != nil {
		return refuse(c, err)
	}

	rcv, err := transfer.Prepare(dir, req.Name, req.Overwrite)
	if err != nil {
		return refuse(c, err)
	}

	if err := c.Write(proto.MsgOK, nil); err != nil {
		return err
	}

	_, err = rcv.Run(c, nil)

	return err
}

// sendCopy sends the item at req.Path, first saying what it holds.
func sendCopy(c *proto.Conn, req proto.CopyReq) error {
	path, err := dirs.Expand(req.Path)
	if err != nil {
		return refuse(c, err)
	}

	stat, err := transfer.Scan(path)
	if err != nil {
		return refuse(c, err)
	}

	ok, err := json.Marshal(stat)
	if err != nil {
		return refuse(c, err)
	}

	if err := c.Write(proto.MsgOK, ok); err != nil {
		return err
	}

	_, err = transfer.Send(c, path, nil)

	return err
}

// refuse answers a copy request with why it can't be carried out.
func refuse(c *proto.Conn, err error) error {
	_ = c.WriteString(proto.MsgError, err.Error())

	return err
}

// relayRemote relays a stream of the given kind — a copy, a forwarded port's
// — to the server of remote namespace r, which is its other end, t and req
// being the frame that opens it: frames are copied both ways as they are,
// Pings included, so the two ends keep the stream alive between them.
func (s *Server) relayRemote(c *proto.Conn, r *remote, kind string, t proto.MsgType, req []byte) {
	rc, ok, err := s.openRemote(r, kind, t, req)
	if err != nil {
		_ = c.WriteString(proto.MsgError, relayError(r, kind, err))

		return
	}

	defer func() { _ = rc.Close() }()

	// The other end of a forwarded port holds something for the stream — a
	// port it listens on, a connection — until it knows the stream is over.
	held := kind == proto.KindForward

	// Like an attached terminal, the stream keeps the tunnel up while it runs.
	r.mu.Lock()
	r.attaches++

	if held {
		r.forwards++
	}
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.attaches--

		if held {
			r.forwards--
		}
		r.mu.Unlock()
		s.use(r)
	}()

	if c.Write(proto.MsgOK, ok) != nil {
		return
	}

	go func() {
		copyFrames(rc, c)

		if held {
			// It is told the stream is over, and closes its end, which ends the
			// copying below: so what it held is known to be let go by the time
			// this returns, and a tunnel closed right after — its namespace
			// dropped — leaves no port open there. One that doesn't answer is
			// waited for no longer than byeGrace.
			time.AfterFunc(byeGrace, func() { _ = rc.Close() })

			_ = rc.Write(proto.MsgBye, nil)

			return
		}

		// What the client said last — that a download is in place — still
		// reaches the other end: closing sends what was written first.
		_ = rc.Close()
	}()

	copyFrames(c, rc)
}
