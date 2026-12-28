package server

import (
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
// shared and remote namespaces are doing, the links asked for measured. A caller
// from another machine sees only its namespace, and nothing of this machine's
// paths.
//
// The one other machine that is asked anything is that of ns, when it is
// connected: for its rows, and for its link when that is to be measured. The
// links of all of them are what was last measured (see remote.measure).
func (s *Server) status(ns string, links proto.Links, scope string) (proto.Status, error) {
	st, err := s.core.Status(ns, links)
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

	list, err := s.namespaces(nil, "")
	if err != nil {
		return st, err
	}

	var (
		wg  sync.WaitGroup
		far []proto.StatusRow
	)

	wg.Go(func() { far = s.remoteRows(ns) })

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
		if links == proto.LinksAll || links == proto.LinksOwn && remotes[i].ID == ns {
			wg.Go(func() { s.tellLink(&remotes[i], links) })
		}
	}

	wg.Wait()

	// Before the ports this machine forwards to or from it.
	st.Rows = append(far, st.Rows...)
	st.Remotes = remotes

	return st, nil
}

// tellLink fills in how a remote namespace's machine is reached: measured now,
// when it is the one asked about, and as last measured among all of them.
func (s *Server) tellLink(row *proto.StatusNamespace, links proto.Links) {
	if links == proto.LinksAll {
		s.recall(row)

		return
	}

	if r := s.following(row.ID); r != nil {
		// What it couldn't measure in time it leaves out.
		row.Link, row.Relay, _ = r.measure()
	}
}

// remoteRows is the rows of namespace ns, when it is one of another machine,
// from its server. One that can't say has none, and one that isn't connected,
// which it isn't brought up for.
func (s *Server) remoteRows(ns string) []proto.StatusRow {
	r := s.following(ns)
	if r == nil {
		return nil
	}

	defer s.asking(r)()

	c, err := r.client()
	if err != nil {
		return nil
	}

	st, _ := timed(func() (proto.Status, error) { return c.Status(ns, proto.LinksNone) })

	return st.Rows
}
