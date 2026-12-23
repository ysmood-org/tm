package server

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

// statusTimeout bounds how long /status waits on a remote namespace's
// measurements.
const statusTimeout = 3 * time.Second

// status is what /status shows a caller: tm on this machine as a whole, the
// rows of namespace ns — from its own server, when it is remote — and how the
// shared and remote namespaces are doing. A caller from another machine sees
// only its namespace, and nothing of this machine's paths.
func (s *Server) status(ns, scope string) (proto.Status, error) {
	st, err := s.core.Status(ns)
	if err != nil {
		return st, err
	}

	st.ServerPID, st.ServerStarted = os.Getpid(), s.started

	if scope != "" {
		st.Home, st.Sockets = "", "" // this machine's business

		return st, nil
	}

	st.NoFullDiskAccess = s.access().NoFullDisk

	for _, sess := range s.homeForwards(ns) {
		st.Rows = append(st.Rows, proto.StatusRow{Session: sess, Disk: s.core.st.SessionDiskUsage(sess.ID)})
	}

	if r := s.remote(ns); r != nil {
		if c, err := r.client(); err == nil {
			if far, err := timed(func() (proto.Status, error) { return c.Status(ns) }); err == nil {
				// Before the ports this machine forwards to or from it.
				st.Rows = append(far.Rows, st.Rows...)
			}
		}
	}

	list, err := s.namespaces("")
	if err != nil {
		return st, err
	}

	var wg sync.WaitGroup

	remotes := make([]proto.StatusNamespace, 0, len(list))

	for _, n := range list {
		row := proto.StatusNamespace{ID: n.ID, Name: n.Name, State: n.State}

		switch {
		case n.IsRemote():
			row.Host = n.Remote.Host
			remotes = append(remotes, row)
		case n.Shared:
			s.describe(&row)
			st.Shared = append(st.Shared, row)
		}
	}

	for i := range remotes {
		wg.Go(func() { s.measure(&remotes[i]) })
	}

	wg.Wait()

	st.Remotes = remotes

	return st, nil
}

// measure fills in how a remote namespace whose tunnel is up is reached; one
// that isn't is left as it is rather than brought up for this.
func (s *Server) measure(row *proto.StatusNamespace) {
	s.mu.Lock()
	r := s.remotes[row.ID]
	s.mu.Unlock()

	if r == nil {
		return
	}

	r.mu.Lock()
	tun, up := r.tun, r.c != nil
	r.mu.Unlock()

	if tun == nil || !up {
		return
	}

	row.Relay = tun.Relay()

	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()

	// What it couldn't measure in time it leaves out.
	row.Link, _ = tun.Link(ctx)
}
