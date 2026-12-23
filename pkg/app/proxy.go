package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/forward"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// RunProxy is the entrypoint for the hidden `tm __proxy --id=<id>`
// subcommand: what session id, one that forwards a port (see
// proto.Session.Forward), runs in its terminal in place of a shell. It
// forwards the port until it is interrupted — Ctrl-C in the session, or the
// session being killed — and writes what the port does to the terminal, a
// line at a time: that is the session's screen, and its history.
func RunProxy(id string) error {
	st, err := store.Open()
	if err != nil {
		return err
	}

	sess, err := st.GetSession(id)
	if err != nil {
		return err
	}

	if sess.Forward == nil {
		return errors.New("session " + id + " forwards no port")
	}

	// The other machine is called what its namespace is here, and this one
	// what its default namespace is, which is named after it.
	peer := sess.Namespace
	if ns, err := st.GetNamespace(sess.Namespace); err == nil {
		peer = ns.Name
	}

	self := store.HostName()
	if ns, err := st.DefaultNamespace(); err == nil {
		self = ns.Name
	}

	var mu sync.Mutex

	logf := func(line string) {
		mu.Lock()
		defer mu.Unlock()

		_, _ = fmt.Fprintln(os.Stdout, time.Now().Format(time.TimeOnly)+" "+line)
	}

	_, _ = fmt.Fprintln(os.Stdout, "forwarding "+forward.Describe(*sess.Forward, self, peer)+", tcp and udp")
	_, _ = fmt.Fprintln(os.Stdout, "Ctrl-C stops it, and ends this session")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	near := &forward.Near{
		NS: sess.Namespace, Peer: peer, Forward: *sess.Forward,
		Open: forwardOpener(st.Paths()), Log: logf,
	}

	// A session started again carries on from what it had carried.
	if carried := st.Traffic(id); carried != nil {
		near.Carried = *carried
	}

	go keepTraffic(ctx, st, id, near)

	near.Run(ctx)

	return nil
}

// trafficEvery is how often a proxy saves what its port has carried.
const trafficEvery = time.Second

// keepTraffic saves what near has carried for session id, for the server to
// tell (see proto.Session.Traffic): at once, so it is known to be counted, then
// each time it changed, until ctx is done. What crossed since the last save is
// lost with the proxy.
func keepTraffic(ctx context.Context, st *store.Store, id string, near *forward.Near) {
	t := time.NewTicker(trafficEvery)
	defer t.Stop()

	var saved *proto.Traffic

	for {
		if now := near.Traffic(); saved == nil || now != *saved {
			if st.SaveTraffic(id, now) == nil {
				saved = &now
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// forwardOpener opens a port's streams through home p's server, which relays
// them to the other machine's. It doesn't start a server that isn't running:
// one stopped on purpose stays stopped, and the port forwards nothing until
// the next tm starts it.
func forwardOpener(p config.Paths) forward.Opener {
	return func(req proto.ForwardReq) (*proto.Conn, []byte, error) {
		data, err := json.Marshal(req)
		if err != nil {
			return nil, nil, err
		}

		nc, err := proto.Dial(proto.ServerAddr(p))
		if err != nil {
			return nil, nil, errors.New("tm's server isn't running")
		}

		c := proto.NewConn(nc)

		hello := proto.Hello{Proto: proto.Version, Kind: proto.KindForward}

		_, err = proto.OpenWith(c, hello, "server", proto.MsgForward, data)

		var ok []byte
		if err == nil {
			ok, err = proto.ReadReply(c)
		}

		if err != nil {
			_ = c.Close()

			return nil, nil, err
		}

		return c, ok, nil
	}
}
