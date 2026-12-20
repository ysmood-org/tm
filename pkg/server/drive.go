package server

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/ysmood/tm/pkg/proto"
)

// This file is the server's part in driving a session (see proto.Drive): it
// checks the request against the session's record, starts a session that is
// stopped, and passes the request to the session's worker.

// errOlderWorker is a drive of a session whose worker is from before the
// request: it speaks the worker protocol, so the session can be attached
// (see Session.Incompatible for one that can't), and that is all.
var errOlderWorker = errors.New("this session was started by an older tm: it can be attached, not driven")

// driveSlack is how much longer than its own timeout a drive is waited for:
// the time the answer takes to get back.
const driveSlack = 5 * time.Second

// driveWait is how long the answer to drive d is waited for.
func driveWait(d proto.Drive) time.Duration {
	return max(d.Timeout, 0) + driveSlack
}

// drive types d into session id of this machine.
func (s *Server) drive(id string, d *proto.Drive) (proto.Driven, error) {
	if d == nil || (!d.Types() && !d.Waits()) {
		return proto.Driven{}, errors.New("drive: nothing to type, and nothing to wait for")
	}

	if len(d.Text) > proto.MaxDriveText {
		return proto.Driven{}, errors.New("too much text to type at once: more than 128 KiB")
	}

	sess, err := s.core.st.GetSession(id)
	if err != nil {
		return proto.Driven{}, err
	}

	switch {
	case sess.Forward != nil:
		return proto.Driven{}, errors.New("session " + sess.Name + " forwards a port: it has no shell to type into")
	case s.isIncompatible(id):
		return proto.Driven{}, errors.New("session " + sess.Name + " was started by an older tm: it can only be killed")
	}

	if started, err := s.core.Start(id); err != nil {
		return proto.Driven{}, errors.New("can't start the stopped session: " + err.Error())
	} else if started {
		s.broadcast(proto.Event{Kind: proto.EventSessions})
	}

	return s.core.Drive(id, *d)
}

// Drive passes d to session id's worker and returns what came of it.
func (c *Core) Drive(id string, d proto.Drive) (proto.Driven, error) {
	var out proto.Driven

	payload, err := json.Marshal(d)
	if err != nil {
		return out, err
	}

	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), id))
	if err != nil {
		return out, errors.New("session " + id + " is unreachable: " + err.Error())
	}

	defer func() { _ = nc.Close() }()

	conn := proto.NewConn(nc)
	if err := conn.Write(proto.MsgDrive, payload); err != nil {
		return out, err
	}

	// The worker says at once whether it takes the request. One from before
	// the request ignores it, and closes.
	_ = nc.SetReadDeadline(time.Now().Add(KillTimeout))

	switch mt, reason, err := conn.Read(); {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return out, errors.New("the session doesn't answer")
	case err != nil:
		return out, errOlderWorker
	case mt == proto.MsgError:
		return out, errors.New(string(reason))
	case mt != proto.MsgOK:
		return out, errOlderWorker
	}

	_ = nc.SetReadDeadline(time.Now().Add(driveWait(d)))

	for {
		mt, payload, err := conn.Read()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return out, errors.New("the session doesn't answer")
			}

			// It ended before it could say so.
			return proto.Driven{Outcome: proto.DriveExited}, nil
		}

		if mt == proto.MsgReply {
			err := json.Unmarshal(payload, &out)

			return out, err
		}
	}
}
