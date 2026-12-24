package tui

import (
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// with is m as if New had been given opt too.
func (m Model) with(opt Option) Model {
	opt(&m)
	m.showMenu()

	return m
}

// WithRecent, WithNamespace and WithCurrentSession are the options of the same
// kind, for a test that goes on from a menu.
func (m Model) WithRecent(list []string, use func(key string)) Model {
	return m.with(Recent(list, use))
}

func (m Model) WithNamespace(ns string) Model { return m.with(InNamespace(ns)) }

func (m Model) WithCurrentSession(ns, id, name string) Model {
	return m.with(OverSession(ns, id, name))
}

// A menu asks for the sessions once as it opens, and over a session once more,
// for what that is called, however much it is told of how to open; and it opens
// as it is told, in whichever order that is.
func TestMenuOpensWithOneList(t *testing.T) {
	g := got.T(t)

	st := newStore(g, t)
	seedNamespace(g, st, nsWork)

	for _, id := range []string{"a", "b", "c"} {
		g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsWork}))
	}

	recent, in, over := Recent([]string{sessionKey("c")}, nil), InNamespace(nsWork), OverSession(nsWork, "a", "a")

	for _, c := range []struct {
		opts  []Option
		lists int
		rows  []string
	}{
		{[]Option{recent, in}, 1, []string{"c", "a", "b"}},
		{[]Option{recent, in, over}, 2, []string{"c", "b"}},
		{[]Option{over, in, recent}, 2, []string{"c", "b"}},
	} {
		lists := 0
		m := New(countedAPI{API: newAPI(st), lists: &lists}, c.opts...)

		g.Eq(lists, c.lists)
		g.Eq(rows(m)[:len(c.rows)], c.rows)
		g.Eq(m.Namespace(), nsWork)
	}

	// One that is gone leaves the menu in the default namespace.
	g.Eq(New(newAPI(st), InNamespace("dropped")).Namespace(), nsDefault)
	g.Eq(New(newAPI(st), InNamespace(proto.AllNamespaces)).Namespace(), proto.AllNamespaces)
}
