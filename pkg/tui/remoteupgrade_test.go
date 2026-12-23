package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// older is the release the machines the tests upgrade start on.
const older = "v1.0.0"

// park is the machines of the namespaces a /remote-upgrade finds
// connected, by namespace, with what each answers when asked to upgrade, by
// its id, and what was asked.
type park struct {
	machines map[string]proto.Machine
	answers  map[string]proto.Upgraded
	fail     map[string]string
	// asked is the namespaces whose machine was asked which it is, and
	// upgraded the paths of the machines asked to upgrade.
	asked    []string
	upgraded []string
}

// upgradeMenu is a menu of a machine with the namespaces of p connected, and
// one more whose machine is off when vault is set.
func upgradeMenu(g got.G, t *testing.T, p *park) Model {
	st := newStore(g, t)

	for id, mc := range p.machines {
		g.E(st.SaveNamespace(store.Namespace{ID: id, Name: id, Remote: &store.Remote{Host: mc.Host}}))
	}

	api := newAPI(st)
	api.machine = func(via []string) (proto.Machine, error) {
		ns := strings.Join(via, "/")
		p.asked = append(p.asked, ns)

		mc := p.machines[ns]
		if mc.ID == "" {
			return mc, errors.New("namespace " + ns + " is offline")
		}

		return mc, nil
	}
	api.upgrade = func(via []string) (proto.Upgraded, error) {
		ns := strings.Join(via, "/")
		p.upgraded = append(p.upgraded, ns)

		id := p.machines[ns].ID
		if why := p.fail[id]; why != "" {
			return proto.Upgraded{}, errors.New(why)
		}

		return p.answers[id], nil
	}

	return send(New(api), tea.WindowSizeMsg{Width: 100, Height: 40})
}

// yards is this machine with far and yard connected, both on devbox, quay on
// qbox, and vault, whose machine is off. devbox is a release behind, and qbox
// on the latest.
func yards() *park {
	return &park{
		machines: map[string]proto.Machine{
			nsFar:   {ID: "mx", Host: devbox},
			nsYard:  {ID: "mx", Host: devbox},
			nsQuay:  {ID: "mq", Host: hostQ},
			nsVault: {Host: hostV},
		},
		answers: map[string]proto.Upgraded{
			"mx": {From: older, To: newer},
			"mq": {From: newer, To: newer},
		},
		fail: map[string]string{},
	}
}

// /remote-upgrade upgrades the other machines: it is listed once a
// namespace of another is connected.
func TestRemoteUpgradeNeedsAnotherMachine(t *testing.T) {
	g := got.T(t)

	alone := New(newAPI(newStore(g, t)))
	g.False(slices.Contains(rows(alone), "/remote-upgrade"))
	g.True(slices.Contains(rows(upgradeMenu(g, t, yards())), "/remote-upgrade"))
}

// /remote-upgrade asks the machine of each connected namespace which it
// is, then each machine to upgrade — once, whichever of its namespaces leads
// to it — behind a line that says how far it is. A machine upgraded is said on
// a line that stays in the scrollback, and so is one that wasn't, with why;
// the header counts them, and those on the latest release already.
func TestRemoteUpgrade(t *testing.T) {
	g := got.T(t)
	p := yards()

	next, cmd := typeStr(upgradeMenu(g, t, p), "/remote").Update(keyEnterMsg)
	m := next.(Model)
	g.Eq(m.mode, modeProgress)

	view := ansi.Strip(m.View().Content)
	g.Has(view, "tm - remote upgrade")
	g.Has(view, "Asking the connected namespaces which machines they are on...")
	g.Has(view, "0 of 4")
	g.Has(view, "esc gives up")

	// Every namespace is asked before a machine is upgraded.
	asks, ok := cmd().(tea.BatchMsg)
	g.True(ok)
	g.Len(asks, 4)

	var upgrades tea.Cmd

	for i, ask := range asks {
		g.Nil(upgrades)
		g.Len(p.upgraded, 0)

		next, upgrades = m.Update(ask())
		m = next.(Model)

		if i == 0 {
			g.Has(ansi.Strip(m.View().Content), "1 of 4")
		}
	}

	g.Eq(m.mode, modeProgress)

	view = ansi.Strip(m.View().Content)
	g.Has(view, "Upgrading tm on 2 machines...")
	g.Has(view, "0 of 2")
	g.Has(view, "its sessions keep running")

	m = send(m, keyEscMsg) // an upgrade is waited out
	g.Eq(m.mode, modeProgress)

	m = settle(m, upgrades)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickMenu)

	// The namespaces are asked, and the machines upgraded, as the menu lists
	// them: devbox by far, the first of its two.
	slices.Sort(p.asked)
	g.Eq(p.asked, []string{nsFar, nsQuay, nsVault, nsYard})
	g.Eq(p.upgraded, []string{nsFar, nsQuay})

	g.Eq(m.status, "upgraded tm on 1 machine, 1 not upgraded, 1 on the latest release already")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm did not upgrade vault @ vbox: namespace vault is offline]\n"+
			"[tm upgraded far @ devbox to "+newer+"]")
}

// A machine that couldn't upgrade its tm is said so, with why.
func TestRemoteUpgradeFailed(t *testing.T) {
	g := got.T(t)

	p := yards()
	delete(p.machines, nsVault)
	p.fail["mx"] = "tm there isn't a release build"

	next, cmd := typeStr(upgradeMenu(g, t, p), "/remote").Update(keyEnterMsg)
	m := settle(next.(Model), cmd)

	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "upgraded tm on no machine, 1 not upgraded, 1 on the latest release already")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm did not upgrade far @ devbox: tm there isn't a release build]")
}

// With no machine that says which it is, none is asked to upgrade.
func TestRemoteUpgradeNoMachine(t *testing.T) {
	g := got.T(t)

	p := &park{machines: map[string]proto.Machine{nsVault: {Host: hostV}}}

	next, cmd := typeStr(upgradeMenu(g, t, p), "/remote").Update(keyEnterMsg)
	m := settle(next.(Model), cmd)

	g.Eq(m.pickFor, pickMenu)
	g.Len(p.upgraded, 0)
	g.Eq(m.status, "upgraded tm on no machine, 1 not upgraded")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")), "[tm did not upgrade vault @ vbox: namespace vault is offline]")
}

// Esc gives up asking which machines there are, and what a machine answers
// after that changes nothing: none is upgraded.
func TestRemoteUpgradeGivenUp(t *testing.T) {
	g := got.T(t)
	p := yards()

	next, cmd := typeStr(upgradeMenu(g, t, p), "/remote").Update(keyEnterMsg)
	m := send(next.(Model), keyEscMsg)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickMenu)

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickMenu)
	g.Len(p.upgraded, 0)
	g.Len(m.notices, 0)
}

// The line that says how far it is fits a short, narrow terminal: it wraps,
// and stays a few rows.
func TestRemoteUpgradeNarrow(t *testing.T) {
	g := got.T(t)

	next, _ := typeStr(upgradeMenu(g, t, yards()), "/remote").Update(keyEnterMsg)
	m := send(next.(Model), tea.WindowSizeMsg{Width: 30, Height: 10})

	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	g.Lte(len(lines), 10)

	for _, l := range lines {
		g.Lte(ansi.StringWidth(l), 30)
	}
}
