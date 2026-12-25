package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// pingMenu is the menu of upgradeMenu, whose machines answer a ping but vault's,
// and note it in pinged.
func pingMenu(g got.G, t *testing.T, pinged *[]string) Model {
	api := upgradeMenu(g, t, yards()).api.(fakeAPI)

	api.ping = func(id string) (proto.Link, error) {
		*pinged = append(*pinged, id)

		switch id {
		case nsVault:
			return proto.Link{}, errors.New("namespace vault is offline")
		case nsFar:
			return proto.Link{Path: pathDirect, Via: farAddr, RTT: 12 * time.Millisecond}, nil
		}

		return proto.Link{Path: pathRelayed, Via: regionTok, RTT: 140 * time.Millisecond}, nil
	}

	return send(New(api), tea.WindowSizeMsg{Width: 100, Height: 40})
}

// /ping pings every namespace of another machine for "*", which is on top, and
// pages how each is reached, or why it isn't.
func TestPingEvery(t *testing.T) {
	g := got.T(t)

	var pinged []string

	g.False(slices.Contains(rows(New(newAPI(newStore(g, t)))), "/ping"))

	m := enter(typeStr(pingMenu(g, t, &pinged), "/ping"))
	g.Eq(m.pickFor, pickPing)
	g.Eq(rows(m), []string{"*", nsFar, nsQuay, nsVault, nsYard}) // none of this machine's
	g.Has(ansi.Strip(m.View().Content), "every one: 4 namespaces")

	next, cmd := m.Update(keyEnterMsg)
	m = next.(Model)
	g.Has(ansi.Strip(m.View().Content), "Pinging 4 namespaces...")
	g.Has(ansi.Strip(m.View().Content), "esc gives up")

	m = settle(m, cmd)

	slices.Sort(pinged)
	g.Eq(pinged, []string{nsFar, nsQuay, nsVault, nsYard})
	g.Eq(m.Result().Action, ActionPage)

	page := ansi.Strip(m.Result().Page)
	g.Has(page, strings.Join([]string{
		"Pinged namespaces",
		"  name   host    round trip  reached",
		"  far    devbox        12ms  direct via " + farAddr,
		"  quay   qbox         140ms  relayed via " + regionTok,
		"  vault  vbox             -  no: namespace vault is offline",
		"  yard   devbox       140ms  relayed via " + regionTok,
	}, "\n"))

	// Leaving the page goes back to the list.
	g.Eq(pingMenu(g, t, &pinged).WithList(m.Result().Back).pickFor, pickPing)
}

// One picked is pinged alone, and esc gives up, back to the list.
func TestPingOne(t *testing.T) {
	g := got.T(t)

	var pinged []string

	m := enter(typeStr(enter(typeStr(pingMenu(g, t, &pinged), "/ping")), nsQuay))
	g.Eq(pinged, []string{nsQuay})
	g.Has(ansi.Strip(m.Result().Page), "quay  qbox       140ms")
	g.False(strings.Contains(m.Result().Page, nsFar))

	next, cmd := enter(typeStr(pingMenu(g, t, &pinged), "/ping")).Update(keyEnterMsg)
	m = settle(send(next.(Model), keyEscMsg), cmd)
	g.Eq(m.pickFor, pickPing)
	g.False(m.quit)
}
