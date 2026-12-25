package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood/got"
)

// copyMenu is the menu of passMenu, whose machines are set as set says, by the
// path to each, idle-timeout and relay in turn, and note in asked what they are
// asked to set. Those refuse names, by path, refuse it.
func copyMenu(g got.G, t *testing.T, set map[string][2]string, refuse map[string]string, asked *[]configured) Model {
	api := passMenu(g, t, fleet()).api.(fakeAPI)

	api.config = func(via []string) ([]proto.Setting, error) {
		v, ok := set[strings.Join(via, "/")]
		if !ok {
			return nil, errors.New("tm there is too old for this")
		}

		return []proto.Setting{
			{Name: settings.IdleTimeout, Value: v[0], Default: "5m"}, {Name: settings.Relay, Value: v[1], Default: "none"},
		}, nil
	}
	api.configure = func(via []string, name, value string) (proto.Configured, error) {
		path := strings.Join(via, "/")
		*asked = append(*asked, configured{path, name, value})

		if why := refuse[path]; why != "" {
			return proto.Configured{}, errors.New(why)
		}

		return proto.Configured{To: value}, nil
	}

	return send(New(api), tea.WindowSizeMsg{Width: 100, Height: 40})
}

// boxes is the rows of a list that selects several, with their boxes.
func boxes(m Model) []string {
	out := make([]string, 0, len(m.pick.all))

	for _, it := range m.pick.all {
		box := boxUnchecked
		if it.checked {
			box = boxChecked
		}

		out = append(out, box+it.label)
	}

	return out
}

// /copy-settings is between machines: it is listed once a namespace of another
// is connected, and takes no command's place among those typed.
func TestCopySettingsNeedsAnotherMachine(t *testing.T) {
	g := got.T(t)

	var asked []configured

	g.False(slices.Contains(rows(New(newAPI(newStore(g, t)))), "/copy-settings"))

	m := copyMenu(g, t, nil, nil, &asked)
	g.True(slices.Contains(rows(m), "/copy-settings"))
	g.Eq(rows(typeStr(m, "/copy"))[0], "/copy")
}

// /copy-settings copies the settings of a machine that are changed from their
// defaults to every other one in reach, however far, unless told otherwise.
func TestCopySettings(t *testing.T) {
	g := got.T(t)

	var asked []configured

	far2, far3 := nsFar+"/"+nsYard, nsFar+"/"+nsYard+"/"+nsQuay
	m := copyMenu(g, t, map[string][2]string{"": {"2h", ""}}, map[string]string{far2: "no room"}, &asked)

	next, cmd := typeStr(m, "/copy-settings").Update(keyEnterMsg)
	m = next.(Model)
	g.Has(ansi.Strip(m.View().Content), "tm - copy settings")
	g.Has(ansi.Strip(m.View().Content), "Asking the machines in reach")

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickCopyFrom)
	g.Eq(rows(m), []string{nsDefault, nsFar, nsYard, nsQuay})
	g.Has(ansi.Strip(m.View().Content), "through far > yard")

	m = enter(m)
	g.Eq(m.pickFor, pickCopyWhich)
	g.Eq(boxes(m), []string{"[x] idle-timeout", "[ ] relay"})
	g.Has(ansi.Strip(m.View().Content), "none (default)")

	m = enter(m)
	g.Eq(m.pickFor, pickCopyTo)
	g.Has(ansi.Strip(m.View().Content), "Copy 1 setting of default to:")
	g.Eq(boxes(m), []string{"[x] far", "[x] yard", "[x] quay", boxUnchecked + nsVault}) // vault is out of reach

	m = enter(m)
	g.Eq(m.pickFor, pickMenu)
	g.Nil(m.pass)
	g.Eq(asked, []configured{
		{nsFar, settings.IdleTimeout, "2h"}, {far2, settings.IdleTimeout, "2h"}, {far3, settings.IdleTimeout, "2h"},
	})
	g.Eq(m.status, "copied settings to 2 machines, 1 not all copied")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm copied settings to far @ devbox: idle-timeout 2h]\n"+
			"[tm did not copy every setting to yard @ ybox: no room]\n"+
			"[tm copied settings to quay @ qbox: idle-timeout 2h]")
}

// The settings can be another machine's, a default among them, and go to this
// one alone.
func TestCopySettingsFromAnother(t *testing.T) {
	g := got.T(t)

	var asked []configured

	set := map[string][2]string{nsFar: {"", "https://relay.example"}}

	// One that can't say how it is set leaves the list as it is.
	m := enter(typeStr(enter(typeStr(copyMenu(g, t, set, nil, &asked), "/copy-settings")), nsYard))
	g.Eq(m.pickFor, pickCopyFrom)
	g.Eq(m.status, "tm there is too old for this")

	m = enter(typeStr(enter(typeStr(copyMenu(g, t, set, nil, &asked), "/copy-settings")), nsFar))
	g.Eq(boxes(m), []string{"[ ] idle-timeout", "[x] relay"})

	m = send(m, keySpaceMsg) // the default of the first, too
	m = enter(m)
	g.Eq(boxes(m), []string{"[x] default", "[x] yard", "[x] quay", boxUnchecked + nsVault})
	g.Has(ansi.Strip(m.View().Content), "this machine")

	// Nothing selected copies nothing.
	for _, key := range []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyTab}, keyDownMsg, keyDownMsg, keySpaceMsg, tea.KeyPressMsg{Code: tea.KeyTab},
	} {
		m = send(m, key)
	}

	g.Eq(boxes(m), []string{"[ ] default", "[ ] yard", "[ ] quay", boxUnchecked + nsVault})
	m = enter(m)
	g.Eq(m.pickFor, pickCopyTo)
	g.Has(m.status, "nothing is selected")
	g.Len(asked, 0)

	m = enter(send(m, keySpaceMsg)) // the row the cursor is on: quay

	g.Eq(asked, []configured{
		{nsFar + "/" + nsYard + "/" + nsQuay, settings.IdleTimeout, settings.Unset},
		{nsFar + "/" + nsYard + "/" + nsQuay, settings.Relay, "https://relay.example"},
	})
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm copied settings to quay @ qbox: idle-timeout default, relay https://relay.example]")
}

// Esc goes back a step at a time, and gives up while the machines are looked for.
func TestCopySettingsBack(t *testing.T) {
	g := got.T(t)

	var asked []configured

	set := map[string][2]string{"": {"2h", ""}}

	next, cmd := typeStr(copyMenu(g, t, set, nil, &asked), "/copy-settings").Update(keyEnterMsg)
	g.Eq(settle(send(next.(Model), keyEscMsg), cmd).pickFor, pickMenu)

	m := enter(enter(enter(typeStr(copyMenu(g, t, set, nil, &asked), "/copy-settings"))))
	g.Eq(m.pickFor, pickCopyTo)

	for _, want := range []pickPurpose{pickCopyWhich, pickCopyFrom, pickMenu} {
		m = send(m, keyEscMsg)
		g.Eq(m.pickFor, want)
	}

	g.Len(asked, 0)
}
