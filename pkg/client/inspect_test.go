package client_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// inspected is an API with one session, in namespace ns, for InspectSession.
type inspected struct {
	client.API

	ns string
	// both, when set, is met by the requests for the session and for the status
	// before either is answered.
	both chan struct{}
	// asked is the namespaces a status was asked for, and missing has the session
	// be gone.
	asked   chan string
	links   chan proto.Links
	missing bool
}

func (a inspected) meet() error {
	if a.both == nil {
		return nil
	}

	select {
	case a.both <- struct{}{}:
	case <-a.both:
	case <-time.After(10 * time.Second):
		return errors.New("asked one after the other")
	}

	return nil
}

func (a inspected) Namespaces() ([]proto.Namespace, error) {
	return []proto.Namespace{
		{ID: "far", Name: "far", Remote: &proto.Remote{Host: "devbox"}}, {ID: "home", Name: "home"},
	}, nil
}

func (a inspected) Session(_, id string) (proto.Session, error) {
	if a.missing {
		return proto.Session{}, errors.New("no such session")
	}

	return proto.Session{ID: id, Name: "web", Namespace: a.ns}, a.meet()
}

func (a inspected) Sessions(string) ([]proto.Session, error) {
	return []proto.Session{{ID: "s", Name: "web", Namespace: a.ns}}, nil
}

func (a inspected) Status(ns string, links proto.Links) (proto.Status, error) {
	a.asked <- ns

	a.links <- links

	if ns != a.ns {
		return proto.Status{}, nil
	}

	return proto.Status{Rows: []proto.StatusRow{{ID: "s", Disk: 7}}}, a.meet()
}

func newInspected(ns string) inspected {
	return inspected{ns: ns, asked: make(chan string, 2), links: make(chan proto.Links, 2)}
}

// What inspecting a session asks of its machine is asked at once, one round trip
// rather than two, and no machine's link is measured for it.
func TestInspectSessionAsksAtOnce(t *testing.T) {
	g := got.T(t)

	api := newInspected("far")
	api.both = make(chan struct{})

	s, err := client.InspectSession(api, "far", "s")
	g.E(err)
	g.Eq(s.Host, "devbox")
	g.Eq(s.Label, "web")
	g.Eq(s.Disk, int64(7))
	g.Eq(<-api.links, proto.LinksNone)
	g.Len(api.asked, 1)
}

// A session that moved, its namespace being dropped, is looked up where it is
// now, and one that is gone is an error.
func TestInspectSessionMovedOrGone(t *testing.T) {
	g := got.T(t)

	api := newInspected("home")

	s, err := client.InspectSession(api, "dropped", "s")
	g.E(err)
	g.Eq(s.NamespaceName, "home")
	g.Eq(s.Host, "")
	g.Eq(s.Disk, int64(7))

	api.missing = true
	_, err = client.InspectSession(api, "home", "s")
	g.Has(err.Error(), "no such session")

	_, err = client.InspectSession(newInspected("nowhere"), "nowhere", "s")
	g.Has(err.Error(), "the namespace is gone")
}
