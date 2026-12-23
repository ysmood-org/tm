package tui

import (
	"slices"
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

func paletteItems() []pickerItem {
	items := make([]pickerItem, len(palette))
	for i, c := range palette {
		items[i] = pickerItem{label: c.label, payload: menuPayload{isCmd: true, cmdID: c.id}}
	}

	return items
}

// Commands are found by fuzzy-matching their /labels: typing a command's
// letters in order surfaces it first. The queries are the ones the README
// documents for each command, with and without the leading "/".
func TestPaletteFuzzyRanksCorrectly(t *testing.T) {
	g := got.T(t)
	items := paletteItems()

	check := func(query string, want cmdID) {
		g.Helper()

		order := rankItems(items, query)
		g.Desc("query %q produced no matches", query).Gt(len(order), 0)
		g.Desc("query %q ranked the wrong command first", query).Eq(items[order[0]].payload.(menuPayload).cmdID, want)
	}

	for want, queries := range map[cmdID][]string{
		cmdNewSession:      {"new", "n", "ns", "/n", "/ns"},
		cmdRenameSession:   {"rename", "rs", "/r"},
		cmdKillSession:     {"kill", "ks", "/k"},
		cmdClearHistory:    {"clear", "ch", "/cl"},
		cmdHistory:         {"history", "hi", "/hi"},
		cmdDetachSession:   {"detach", "ds", "/d", "/ds"},
		cmdUseNamespace:    {"namespace", "un", "/u"},
		cmdDropNamespace:   {"drop", "dn", "/dn"},
		cmdRenameNamespace: {"rn", "/rn", "rename-n"},
		cmdShareNamespace:  {"share", "/sh"},
		cmdConnect:         {"connect", "/con"},
		cmdCopy:            {"copy", "cp", "/cop"},
		cmdStatus:          {"status", "st", "/st", "/s"},
		cmdStopServer:      {"stop", "/stop"},
		cmdUpgrade:         {"upgrade", "upg", "self", "/self"},
		cmdHelp:            {"help", "h", "/h"},
	} {
		for _, q := range queries {
			check(q, want)
		}
	}
}

// Random in-order characters filter the palette like any other fuzzy field, with
// no per-command aliases: "session" matches both /new-session and /detach-session.
func TestPaletteFuzzyMatchesMultiple(t *testing.T) {
	g := got.T(t)
	items := paletteItems()

	order := rankItems(items, "session")
	matched := make([]cmdID, 0, len(order))

	for _, idx := range order {
		matched = append(matched, items[idx].payload.(menuPayload).cmdID)
	}

	g.True(slices.Contains(matched, cmdNewSession))
	g.True(slices.Contains(matched, cmdDetachSession))
}

func TestFilterEmptyQueryKeepsOrder(t *testing.T) {
	g := got.T(t)
	items := paletteItems()

	want := make([]int, len(items))
	for i := range want {
		want[i] = i
	}

	g.Eq(rankItems(items, ""), want)
}

// Sessions are found by the same fuzzy name match as everything else.
func TestFilterMatchesSessions(t *testing.T) {
	g := got.T(t)

	items := append(paletteItems(),
		pickerItem{label: sessWeb, text: sessWeb, payload: menuPayload{sess: store.Session{Name: sessWeb}}},
		pickerItem{label: sessAPI, text: sessAPI, payload: menuPayload{sess: store.Session{Name: sessAPI}}},
	)

	order := rankItems(items, "web")
	g.Gt(len(order), 0)
	g.Eq(items[order[0]].label, sessWeb)
}

// A query finds a row by its other texts too, after every row it matches by
// name, however loosely, and each row once.
func TestFilterMatchesAlso(t *testing.T) {
	g := got.T(t)

	items := []pickerItem{
		{label: "one", also: []string{"~/repos/shop", "shop-host"}},
		{label: "s-h-o-p"},
		{label: "two", also: []string{"~/other"}},
		{label: "shop", also: []string{"~/shop"}},
	}

	g.Eq(labels(items, rankItems(items, "shop")), []string{"shop", "s-h-o-p", "one"})
	g.Len(rankItems(items, "zzz"), 0)
}

// The menu finds a session by its directory, and a namespace by the hostname
// of its machine, as it does the sessions there in the "*" view.
func TestMenuMatchesDirAndHost(t *testing.T) {
	g := got.T(t)

	const id, farID, host = "a1", "a2", "quux.local"

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsFar, Name: nsFar, Remote: &store.Remote{Host: host}}))
	g.E(st.SaveSession(store.Session{ID: id, Name: id, Namespace: nsDefault, Cwd: "/srv/zebra"}))
	g.E(st.SaveSession(store.Session{ID: farID, Name: farID, Namespace: nsFar, Cwd: "/opt"}))

	// Copies of a menu share what was typed: each query gets a menu of its own.
	menu := func() Model { return New(newAPI(st)) }
	found := func(m Model, query string) []string {
		items := typeStr(m, query).pick.list.Items()
		out := make([]string, 0, len(items))

		for _, it := range items {
			out = append(out, it.(listAdapter).matchText())
		}

		return out
	}

	g.Eq(found(menu(), "zebra"), []string{id})
	g.Eq(send(typeStr(menu(), "zebra"), keyEnterMsg).Result().ID, id)

	g.Eq(found(menu().WithNamespace(proto.AllNamespaces), "quux"), []string{farID})
	g.True(slices.Contains(found(menu().WithNamespace(proto.AllNamespaces), nsFar), farID))

	m := menu()
	m.showNamespaces(pickRenameNamespace)
	g.Eq(found(m, "quux"), []string{nsFar})
}
