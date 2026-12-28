package tui

import (
	"errors"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

const (
	laptop = "laptop"
	phone  = "phone"
	build  = "build"

	// The ids of laptop, of build, and of the one with no name, which goes by the
	// start of it.
	laptopID  = "1111a"
	buildID   = "2222b"
	unnamedID = "3333c"
	unnamed   = "unnamed (3333)"
)

// machinesMenu is a menu at the list of the machines let into its namespace:
// laptop, which passed it on to build, which did to a machine that never said its
// name; phone; and one that a machine removed since had let in. What is removed
// goes to removed.
func machinesMenu(g got.G, t *testing.T, removed *[]string, err error) Model {
	g.Helper()

	st := newStore(g, t)
	g.E(st.SaveNamespace(store.Namespace{ID: nsDefault, Name: nsDefault, Default: true, Shared: true}))

	hourAgo := time.Now().Add(-time.Hour)

	api := newAPI(st)
	api.letIn = []proto.LetInMachine{
		{ID: laptopID, Name: laptop, At: hourAgo, Connected: true},
		{ID: buildID, Name: build, At: hourAgo, By: laptopID},
		{ID: unnamedID, At: hourAgo, By: buildID},
		{ID: "4444d", Name: phone},
		{ID: "5555e", Name: phone, At: hourAgo, By: "6666f"},
	}
	api.remove = func(ids []string) error {
		*removed = ids

		return err
	}

	m := send(typeStr(send(New(api), wide), "/share"), keyEnterMsg)
	m = send(down(g, m, "remove machines"), keyEnterMsg)
	g.Eq(m.pickFor, pickMachines)

	return m
}

// check selects the row of the machine called label.
func check(g got.G, m Model, label string) Model {
	g.Helper()

	return typeStr(down(g, m, boxUnchecked+label), " ")
}

// The machines let into a namespace are listed by what they are called, none of
// them selected, and those selected are removed.
func TestRemoveMachines(t *testing.T) {
	g := got.T(t)

	var removed []string

	m := machinesMenu(g, t, &removed, nil)
	g.Eq(rows(m), []string{
		boxUnchecked + laptop, boxUnchecked + build, boxUnchecked + unnamed,
		boxUnchecked + "phone (4444)", boxUnchecked + "phone (5555)",
	})

	descs := make([]string, 0, len(m.pick.all))
	for _, it := range m.pick.all {
		descs = append(descs, it.desc)
	}

	g.Eq(descs, []string{
		"connected, let in 1h 0m ago", "not connected, let in 1h 0m ago, by laptop",
		"not connected, let in 1h 0m ago, by build", "not connected",
		"not connected, let in 1h 0m ago, by one removed since",
	})

	none := send(m, keyEnterMsg)
	g.Eq(none.pickFor, pickMachines)
	g.Has(none.status, "nothing is selected")
	g.Nil(removed)

	m = send(check(g, check(g, m, "phone (4444)"), "phone (5555)"), keyEnterMsg)
	g.Eq(removed, []string{"4444d", "5555e"})
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "removed phone (4444), phone (5555)")

	m = machinesMenu(g, t, &removed, errors.New("the disk is full"))
	m = send(check(g, m, "phone (4444)"), keyEnterMsg)
	g.Eq(m.status, "the disk is full")

	m = machinesMenu(g, t, &removed, nil)
	g.Eq(cursorRow(send(m, keyEscMsg)), "remove machines")
}

// When a machine selected had let in others that aren't, the menu asks whether
// they go with it: all of them, however far on.
func TestRemoveMachinesTheyLetIn(t *testing.T) {
	g := got.T(t)

	var removed []string

	m := send(check(g, machinesMenu(g, t, &removed, nil), laptop), keyEnterMsg)
	g.Eq(m.pickFor, pickMachinesToo)
	g.Has(m.View().Content, "They let in 2 others:")
	g.Eq(rows(m), []string{"remove them too", "leave them"})
	g.Eq(m.pick.all[0].desc, "build, unnamed (3333)")
	g.Nil(removed)

	// Esc goes back to the list, with what was selected.
	back := send(m, keyEscMsg)
	g.Eq(back.pickFor, pickMachines)
	g.Eq(rows(back)[0], boxChecked+laptop)

	all := send(m, keyEnterMsg)

	g.Eq(removed, []string{laptopID, buildID, unnamedID})
	g.Eq(all.status, "removed laptop, build, unnamed (3333)")

	m = send(send(m, keyDownMsg), keyEnterMsg)

	g.Eq(removed, []string{laptopID})
	g.Eq(m.status, "removed laptop")

	// Selected themselves, there is nothing to ask.
	m = machinesMenu(g, t, &removed, nil)
	for _, name := range []string{laptop, build, unnamed} {
		m = check(g, m, name)
	}

	g.Eq(send(m, keyEnterMsg).pickFor, pickMenu)
	g.Len(removed, 3)
}
