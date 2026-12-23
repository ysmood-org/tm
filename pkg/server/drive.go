package server

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// This file is the server's part in driving a session (see proto.Drive): it
// checks the request against the session's record, starts a session that is
// stopped, and passes the request to the session's worker.

// errOlderWorker is a request of a session whose worker is from before it: it
// speaks the worker protocol, so the session can be attached (see
// Session.Incompatible for one that can't), and that is all.
var errOlderWorker = errors.New(
	"this session was started by an older tm: it can be attached, but not typed into or looked at from a command")

// driveSlack is how much longer than its own timeout a drive is waited for:
// the time the answer takes to get back.
const driveSlack = 5 * time.Second

// driveWait is how long the answer to drive d is waited for.
func driveWait(d proto.Drive) time.Duration {
	return max(d.Timeout, 0) + driveSlack
}

// driveOrView carries out the two requests a command makes of a session's
// worker without attaching to it: to type into it, and to say what its screen
// shows.
func (s *Server) driveOrView(op string, a proto.Args) (any, error) {
	if op == proto.OpSessionsView {
		return s.core.View(a.ID)
	}

	return s.drive(a.ID, a.Drive)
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

// View is what session id's screen shows now, as its worker renders it (see
// proto.MsgView).
func (c *Core) View(id string) (string, error) {
	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), id))
	if err != nil {
		return "", errors.New("session " + id + " is unreachable: " + err.Error())
	}

	defer func() { _ = nc.Close() }()

	conn := proto.NewConn(nc)
	if err := conn.Write(proto.MsgView, nil); err != nil {
		return "", err
	}

	_ = nc.SetReadDeadline(time.Now().Add(KillTimeout))

	if mt, _, err := conn.Read(); err != nil || mt != proto.MsgOK {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return "", errors.New("the session doesn't answer")
		}

		return "", errOlderWorker
	}

	var view []byte

	for {
		mt, payload, err := conn.Read()
		if err != nil {
			return string(view), nil // the worker closes once it has sent it all
		}

		if mt == proto.MsgOutput {
			view = append(view, payload...)
		}
	}
}
