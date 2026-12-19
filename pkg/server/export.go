package server

import (
	"errors"
	"slices"
	"sync"

	"github.com/ysmood/tm/pkg/client"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/transport"
)

// Exporting namespaces is importing them the other way around (see
// import.go): a machine has one it connected connect what it has connected
// itself. Say w connected x, and also y: w asks x about y's namespace (Offer),
// and x, which hasn't got it, makes a key to connect it with and answers its
// public half. w has y let that key in, over the connection y let w in on
// (LetIn), and tells x the address y answers (Adopt): x connects with it from
// then on, as if it had been shown the address itself, and w is in none of
// those connections.
//
// Only the namespaces w connected are exported, never its own. What x is
// told to connect it could have connected by itself, had it the address:
// that is all w gives it, and w is free to — it could as well have typed the
// address into a tm on x, where it has a shell.

// maxOffered bounds the keys kept for namespaces offered and not adopted
// yet: one more forgets them all, which fails the exports under way.
const maxOffered = 256

// Offer answers about namespaces ids, which another machine would have this
// one connect: whether each is this machine's own, or connected already, and
// otherwise the public half of a key made to connect it with, which is kept
// until Adopt says where.
func (s *Server) Offer(ids []string) ([]proto.Offer, error) {
	out := make([]proto.Offer, 0, len(ids))

	for _, id := range ids {
		o := proto.Offer{ID: id}

		if ns, err := s.core.st.GetNamespace(id); err == nil {
			o.Own, o.Already = !ns.IsRemote(), ns.IsRemote()
		} else {
			key := transport.NewIdentity()
			o.Key = key.Public()

			s.mu.Lock()
			if s.offered == nil || len(s.offered) >= maxOffered {
				s.offered = map[string]*transport.Identity{}
			}

			s.offered[id] = key
			s.mu.Unlock()
		}

		out = append(out, o)
	}

	return out, nil
}

// Adopt connects namespace ns at its address, with the key Offer made for
// it, which the namespace's machine has let in by now.
func (s *Server) Adopt(ns proto.Namespace) error {
	if ns.Remote == nil {
		return errors.New("the namespace has no address")
	}

	addr, err := transport.CleanAddr(ns.Remote.Addr)
	if err != nil {
		return err
	}

	if s.shareAddr(addr) {
		return errLocalNamespace
	}

	s.mu.Lock()
	key := s.offered[ns.ID]
	delete(s.offered, ns.ID)
	s.mu.Unlock()

	if key == nil {
		return errors.New("the namespace wasn't offered")
	}

	_, err = s.addRemote(proto.Namespace{ID: ns.ID, Name: ns.Name}, addr, ns.Remote.Host, key)

	return err
}

// exportable is Exportable, with the client it asked the machine through,
// and the keys that machine made for the namespaces it hasn't connected, by
// their ids.
func (s *Server) exportable(id string) (*client.Client, []proto.Imported, map[string]string, error) {
	r := s.remote(id)
	if r == nil {
		return nil, nil, nil, errors.New("namespaces are exported to the machine of a connected one")
	}

	c, err := r.await()
	if err != nil {
		return nil, nil, nil, err
	}

	list, err := s.Beyond()
	if err != nil {
		return nil, nil, nil, err
	}

	list = slices.DeleteFunc(list, func(ns proto.Namespace) bool { return ns.ID == id })

	ids := make([]string, 0, len(list))
	for _, ns := range list {
		ids = append(ids, ns.ID)
	}

	offers, err := timed(func() ([]proto.Offer, error) { return c.Offer(ids) })
	if err != nil {
		return nil, nil, nil, newer(err)
	}

	answer := map[string]proto.Offer{}
	for _, o := range offers {
		answer[o.ID] = o
	}

	out := make([]proto.Imported, 0, len(list))
	keys := map[string]string{}

	for _, ns := range list {
		o, ok := answer[ns.ID]
		if !ok || o.Own {
			continue
		}

		out = append(out, proto.Imported{Namespace: ns, Already: o.Already})
		keys[ns.ID] = o.Key
	}

	return c, out, keys, nil
}

// Exportable lists the namespaces this machine has connected that the
// machine of remote namespace id could connect too: how each is doing here,
// and whether that machine has it connected already. That machine's own
// namespaces are left out.
func (s *Server) Exportable(id string) ([]proto.Imported, error) {
	_, list, _, err := s.exportable(id)

	return list, err
}

// ExportNamespaces has the machine of remote namespace id connect the
// namespaces this one has connected — those named by ids, or every one
// without ids — each with a key of that machine's own, which the namespace's
// machine lets in, and says how it went for each: connected, connected
// before, or why not — the namespace's machine can't be reached from here,
// say.
func (s *Server) ExportNamespaces(id string, ids []string) ([]proto.Imported, error) {
	c, out, keys, err := s.exportable(id)
	if err != nil {
		return nil, err
	}

	if ids != nil {
		out = slices.DeleteFunc(out, func(im proto.Imported) bool { return !slices.Contains(ids, im.Namespace.ID) })
	}

	var wg sync.WaitGroup

	for i := range out {
		out[i].Namespace.State = ""

		if out[i].Already {
			continue
		}

		wg.Go(func() {
			if err := s.exportNamespace(c, out[i].Namespace, keys[out[i].Namespace.ID]); err != nil {
				out[i].Error = newer(err).Error()
			}
		})
	}

	wg.Wait()

	return out, nil
}

// exportNamespace has the machine c reaches connect namespace ns with the
// key it made, whose public half is key: the namespace's machine lets the key
// in, and that machine is told the address it answers.
func (s *Server) exportNamespace(c *client.Client, ns proto.Namespace, key string) error {
	addr, err := s.LetIn(ns.ID, key)
	if err != nil {
		return err
	}

	host := ""
	if ns.Remote != nil {
		host = ns.Remote.Host
	}

	ns.Remote = &proto.Remote{Addr: addr, Host: host}

	_, err = timed(func() (any, error) { return nil, c.Adopt(ns) })

	return err
}
