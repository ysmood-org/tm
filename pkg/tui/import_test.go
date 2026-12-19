package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
	"github.com/ysmood/tm/pkg/proto"
	"github.com/ysmood/tm/pkg/store"
)

// keySpaceMsg is the space bar, and keyBackspaceMsg the key that deletes a
// character of the filter.
var (
	keySpaceMsg     = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	keyBackspaceMsg = tea.KeyPressMsg{Code: tea.KeyBackspace}
)

// nsYard is a namespace the tests import and export.
const nsYard = "yard"

// importAsked is what an /import-namespaces asked for: the namespace whose
// machine it imported from, and the namespaces it imported.
type importAsked struct {
	from string
	ids  []string
}

// importMenu is a menu with the namespaces named connected from other
// machines. Their machines have list connected, or fail to say with err, and
// importing a namespace of list goes as its entry says; asked records what
// was asked for. Exporting to them is answered the same way.
func importMenu(g got.G, t *testing.T, list []proto.Imported, err error, far ...string) (Model, *importAsked) {
	st := newStore(g, t)

	for _, name := range far {
		g.E(st.SaveNamespace(store.Namespace{ID: name, Name: name, Remote: &store.Remote{Host: name + "-host"}}))
	}

	asked := &importAsked{}

	api := newAPI(st)
	api.importable = func(id string) ([]proto.Imported, error) {
		asked.from = id

		out := slices.Clone(list)
		for i := range out {
			out[i].Error = ""
		}

		return out, err
	}
	api.imports = func(_ string, ids []string) ([]proto.Imported, error) {
		asked.ids = ids

		return slices.DeleteFunc(slices.Clone(list), func(im proto.Imported) bool {
			return !slices.Contains(ids, im.Namespace.ID)
		}), nil
	}

	// Exporting asks the same of the machine exported to.
	api.exportable, api.exports = api.importable, api.imports

	return New(api), asked
}

// imported is a namespace called name on host that the machine imported from
// has connected, in state there: importing it fails with err, if any, and
// already says it is connected here.
func imported(name, host, state, err string, already bool) proto.Imported {
	return proto.Imported{
		Namespace: proto.Namespace{ID: name, Name: name, State: state, Remote: &proto.Remote{Host: host}},
		Already:   already, Error: err,
	}
}

// importList opens /import-namespaces and delivers what the machine asked
// answers: the list of its namespaces, or what the header says instead.
func importList(g got.G, m Model) Model {
	next, cmd := typeStr(m, "/import").Update(keyEnterMsg)
	g.NotNil(cmd)

	return send(next.(Model), cmd())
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

// With one machine to import from, /import-namespaces asks it at once, in
// the background, and lists what it has connected and this machine hasn't:
// all selected but what that machine can't reach. Enter imports what is
// selected: each namespace added is said on a line that stays in the
// scrollback, and the header counts them.
func TestImport(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{
		imported(nsYard, "y", "", "", false),
		imported("zoo", "z", proto.StateConnecting, "", false),
		imported("vault", "v", "offline: unshared", "", false),
		imported("old", "o", "", "", true),
	}, nil, nsFar)

	next, cmd := typeStr(m, "/import").Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "asking far...")
	g.NotNil(cmd)

	m = send(m, cmd())

	g.Eq(asked.from, nsFar)
	g.Eq(m.pickFor, pickImportNamespaces)
	g.Eq(m.pick.input.Prompt, "Import from far: ")
	g.Has(m.status, "space selects or deselects, tab starts a range")
	g.Eq(rows(m), []string{on(nsYard), on("zoo"), off("vault")})

	view := ansi.Strip(m.View().Content)
	g.Has(view, "@ y")
	g.Has(view, "x v, offline: unshared")
	g.False(strings.Contains(view, proto.StateConnecting))

	next, cmd = m.Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "importing 2 namespaces from far...")

	m = send(m, cmd())

	g.Eq(asked.ids, []string{nsYard, "zoo"})
	g.Eq(m.status, "imported 2 namespaces from far, 1 already connected")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")), "[tm imported yard @ y from far]\n[tm imported zoo @ z from far]")
}

// Space selects and deselects the row the cursor is on, and never goes into
// the filter; typing filters the rows, and what the filter hides stays as it
// was selected. Enter with nothing selected imports nothing.
func TestImportSelect(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{
		imported(nsYard, "y", "", "", false),
		imported("zoo", "z", "", "", false),
		imported("vault", "v", "offline", "namespace vault is offline", false),
	}, nil, nsFar)

	m = importList(g, m)

	// The filter matches a namespace's name, and its machine's.
	m = typeStr(m, "zo")
	g.Eq(rows(m), []string{on("zoo")})

	m = send(m, keySpaceMsg)
	g.Eq(rows(m), []string{off("zoo")})
	g.Eq(m.pick.input.Value(), "zo")

	m = send(send(m, keyBackspaceMsg), keyBackspaceMsg)
	g.Eq(rows(m), []string{on(nsYard), off("zoo"), off("vault")})

	// Tab turns selecting by range on, which the header says, and space
	// then selects the range, or deselects it; Tab turns it off again.
	m = send(send(m, keyTabMsg), keyDownMsg)
	g.Eq(ranged(m.pick), []string{"yard y", "zoo z"})
	g.Has(m.status, "space selects or deselects the range, tab ends it")
	g.Eq(rows(m), []string{on(nsYard), off("zoo"), off("vault")})

	m = send(m, keySpaceMsg)
	g.Eq(rows(m), []string{on(nsYard), on("zoo"), off("vault")})

	m = send(m, keyTabMsg)
	g.Len(ranged(m.pick), 0)
	g.Has(m.status, "tab starts a range")

	// The cursor stays on the row it selected.
	m = send(send(m, keySpaceMsg), keySpaceMsg)
	g.Eq(m.pick.list.Index(), 1)
	g.Eq(rows(m), []string{on(nsYard), on("zoo"), off("vault")})

	m = send(m, keySpaceMsg)

	// One that machine can't reach may be selected all the same.
	m = send(typeStr(m, "v"), keySpaceMsg)
	g.Eq(rows(m), []string{on("vault")})

	next, cmd := m.Update(keyEnterMsg)
	m = send(next.(Model), cmd())

	g.Eq(asked.ids, []string{nsYard, "vault"})
	g.Eq(m.status, "imported 1 namespace from far, 1 not imported")
	g.Has(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm did not import vault @ v from far: namespace vault is offline]")

	// Nothing selected: the list stays.
	m, asked = importMenu(g, t, []proto.Imported{imported(nsYard, "y", "", "", false)}, nil, nsFar)
	m = send(importList(g, m), keySpaceMsg)

	next, cmd = m.Update(keyEnterMsg)
	m = next.(Model)

	g.Nil(cmd)
	g.Eq(m.pickFor, pickImportNamespaces)
	g.Has(m.status, "nothing is selected")
	g.Len(asked.ids, 0)
}

// With several machines to import from, /import-namespaces asks which.
func TestImportPicksMachine(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{imported(nsYard, "y", "", "", false)}, nil, nsFar, "near")

	m = send(typeStr(m, "/import"), keyEnterMsg)
	g.Eq(m.pickFor, pickImport)
	g.Eq(m.pick.input.Prompt, "Import namespaces from: ")
	g.Len(m.pick.all, 2)

	next, cmd := typeStr(m, "near").Update(keyEnterMsg)
	m = send(next.(Model), cmd())

	g.Eq(asked.from, "near")
	g.Eq(m.pick.input.Prompt, "Import from near: ")
	g.Eq(rows(m), []string{on(nsYard)})
}

// What an /import-namespaces with nothing to list says instead, and one that
// failed.
func TestImportNothing(t *testing.T) {
	g := got.T(t)

	run := func(list []proto.Imported, err error) Model {
		m, _ := importMenu(g, t, list, err, nsFar)
		m = importList(g, m)
		g.Eq(m.pickFor, pickMenu)

		return m
	}

	g.Eq(run(nil, nil).status, "far's machine has connected no namespaces of other machines")
	g.Eq(run(nil, errors.New("namespace far is offline")).status, "far: namespace far is offline")
	g.Eq(run([]proto.Imported{imported("old", "o", "", "", true)}, nil).status,
		"imported nothing new from far, 1 already connected")
}

// /export-namespaces gives one machine what is connected of another: it is
// listed once namespaces of two are connected.
func TestExportNeedsTwoMachines(t *testing.T) {
	g := got.T(t)

	one, _ := importMenu(g, t, nil, nil, nsFar)
	g.False(slices.Contains(rows(one), "/export-namespaces"))

	m, _ := importMenu(g, t, nil, nil, nsFar, "near")
	g.True(slices.Contains(rows(m), "/export-namespaces"))
}

// /export-namespaces asks which machine to export to, then lists what is
// connected here that it hasn't, to select from as /import-namespaces does:
// enter has that machine connect what is selected, each namespace it did, and
// each it couldn't, said on a line that stays in the scrollback.
func TestExport(t *testing.T) {
	g := got.T(t)

	m, asked := importMenu(g, t, []proto.Imported{
		imported(nsYard, "y", "", "", false),
		imported("vault", "v", "", "namespace vault is offline", false),
		imported("old", "o", "", "", true),
	}, nil, nsFar, "near")

	m = send(typeStr(m, "/export"), keyEnterMsg)
	g.Eq(m.pickFor, pickImport)
	g.Eq(m.pick.input.Prompt, "Export namespaces to: ")
	g.Len(m.pick.all, 2)

	next, cmd := typeStr(m, "near").Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.status, "asking near...")

	m = send(m, cmd())

	g.Eq(asked.from, "near")
	g.Eq(m.pickFor, pickImportNamespaces)
	g.Eq(m.pick.input.Prompt, "Export to near: ")
	g.Eq(rows(m), []string{on(nsYard), on("vault")})

	next, cmd = m.Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.status, "exporting 2 namespaces to near...")

	m = send(m, cmd())

	g.Eq(asked.ids, []string{nsYard, "vault"})
	g.Eq(m.status, "exported 1 namespace to near, 1 not exported, 1 already connected there")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")), "[tm exported yard @ y to near]\n"+
		"[tm did not export vault @ v to near: namespace vault is offline]")
}

// What an /export-namespaces with nothing to list says instead.
func TestExportNothing(t *testing.T) {
	g := got.T(t)

	run := func(list []proto.Imported) string {
		m, _ := importMenu(g, t, list, nil, nsFar, "near")
		m = send(typeStr(m, "/export"), keyEnterMsg)

		next, cmd := typeStr(m, "near").Update(keyEnterMsg)
		m = send(next.(Model), cmd())
		g.Eq(m.pickFor, pickMenu)

		return m.status
	}

	g.Eq(run(nil), "no namespaces of other machines are connected here to export to near")
	g.Eq(run([]proto.Imported{imported("old", "o", "", "", true)}),
		"exported nothing new to near, 1 already connected there")
}
