package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/store"
)

// importMenu is a menu with the namespaces named connected from other
// machines, whose /import-namespaces answers with list and err; asked records
// the namespace it imported from.
func importMenu(g got.G, t *testing.T, list []proto.Imported, err error, far ...string) (m Model, asked *string) {
	st := newStore(g, t)

	for _, name := range far {
		g.E(st.SaveNamespace(store.Namespace{ID: name, Name: name, Remote: &store.Remote{Host: name + "-host"}}))
	}

	asked = new(string)

	api := newAPI(st)
	api.imports = func(id string) ([]proto.Imported, error) {
		*asked = id

		return list, err
	}

	return New(api), asked
}

// imported is one namespace's outcome of an /import-namespaces.
func imported(name, host, err string, already bool) proto.Imported {
	return proto.Imported{
		Namespace: proto.Namespace{ID: name, Name: name, Remote: &proto.Remote{Host: host}},
		Already:   already, Error: err,
	}
}

// /import-namespaces takes from another machine: it is listed once a
// namespace of one is connected.
func TestImportNeedsAnotherMachine(t *testing.T) {
	g := got.T(t)

	alone := New(newAPI(newStore(g, t)))
	g.False(slices.Contains(rows(alone), "/import-namespaces"))

	m, _ := importMenu(g, t, nil, nil, nsFar)
	g.True(slices.Contains(rows(m), "/import-namespaces"))
}

// With one machine to import from, /import-namespaces does so at once, in
// the background: each namespace it added, and each it couldn't, is said
// on a line that stays in the scrollback, and the header counts them.
func TestImport(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{
		imported("yard", "y", "", false),
		imported("zoo", "z", "", false),
		imported("vault", "v", "namespace vault is offline", false),
		imported("old", "o", "", true),
	}, nil, nsFar)

	next, cmd := typeStr(m, "/import").Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "importing namespaces from far...")
	g.NotNil(cmd)

	m = send(m, cmd())

	g.Eq(*asked, nsFar)
	g.Eq(m.status, "imported 2 namespaces from far, 1 not imported, 1 already connected")

	notices := ansi.Strip(strings.Join(m.notices, "\n"))
	g.Eq(notices, "[tm imported yard @ y from far]\n"+
		"[tm imported zoo @ z from far]\n"+
		"[tm did not import vault @ v from far: namespace vault is offline]")
}

// With several machines to import from, /import-namespaces asks which.
func TestImportPicksMachine(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{imported("old", "o", "", true)}, nil, nsFar, "near")

	m = send(typeStr(m, "/import"), keyEnterMsg)
	g.Eq(m.pickFor, pickImport)
	g.Eq(m.pick.input.Prompt, "Import namespaces from: ")
	g.Len(m.pick.all, 2)

	next, cmd := typeStr(m, "near").Update(keyEnterMsg)
	m = send(next.(Model), cmd())

	g.Eq(*asked, "near")
	g.Eq(m.status, "imported nothing new from near, 1 already connected")
	g.Len(m.notices, 0)
}

// What an /import-namespaces that found nothing, or failed, says.
func TestImportNothing(t *testing.T) {
	g := got.T(t)

	run := func(list []proto.Imported, err error) string {
		m, _ := importMenu(g, t, list, err, nsFar)

		next, cmd := typeStr(m, "/import").Update(keyEnterMsg)

		return send(next.(Model), cmd()).status
	}

	g.Eq(run(nil, nil), "far's machine has connected no namespaces of other machines")
	g.Eq(run(nil, errors.New("namespace far is offline")), "far: namespace far is offline")
	g.Eq(run([]proto.Imported{imported("yard", "y", "", false)}, nil), "imported 1 namespace from far")
}
