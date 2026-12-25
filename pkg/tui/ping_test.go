package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// pings is the machines of upgradeMenu as they answer a ping: all but those of
// off, after how long, and how often each was asked.
type pings struct {
	mu    sync.Mutex
	off   map[string]bool
	takes map[string]time.Duration
	asked map[string]int
}

func newPings() *pings {
	return &pings{off: map[string]bool{nsVault: true}, takes: map[string]time.Duration{}, asked: map[string]int{}}
}

func (p *pings) ping(id string) (proto.Link, error) {
	p.mu.Lock()
	p.asked[id]++
	takes := p.takes[id]
	p.mu.Unlock()

	time.Sleep(takes)

	p.mu.Lock()
	defer p.mu.Unlock()

	switch {
	case p.off[id]:
		return proto.Link{}, errors.New("namespace " + id + " is offline")
	case id == nsFar:
		return proto.Link{Path: pathDirect, Via: farAddr, RTT: 12 * time.Millisecond}, nil
	}

	return proto.Link{Path: pathRelayed, Via: regionTok, RTT: 140 * time.Millisecond}, nil
}

func (p *pings) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()

	change()
}

func pingMenu(g got.G, t *testing.T, p *pings) Model {
	api := upgradeMenu(g, t, yards()).api.(fakeAPI)
	api.ping = p.ping

	return send(New(api), tea.WindowSizeMsg{Width: 100, Height: 40})
}

// livePage is what the page the menu left to page says by now, while it is looked
// at. It is for a synctest bubble, whose time passes while the page waits.
type livePage struct {
	mu   sync.Mutex
	text string
}

func (l *livePage) show(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.text = ansi.Strip(text)
}

func (l *livePage) now() string {
	synctest.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text
}

// /ping pings every namespace of another machine for "*", which is on top, on a
// page that is there at once and fills in as they answer, each by itself. It pings
// them again and again while it is looked at, and says what became of them.
func TestPingEvery(t *testing.T) {
	g := got.T(t)

	g.False(slices.Contains(rows(New(newAPI(newStore(g, t)))), "/ping"))

	p := newPings()
	m := enter(typeStr(pingMenu(g, t, p), "/ping"))
	g.Eq(m.pickFor, pickPing)
	g.Eq(rows(m), []string{"*", nsFar, nsQuay, nsVault, nsYard}) // none of this machine's
	g.Has(ansi.Strip(m.View().Content), "every one: 4 namespaces")

	m = enter(m)
	g.Eq(m.Result().Action, ActionPage)
	g.Len(p.asked, 0) // the page does it

	// Leaving the page goes back to the list.
	g.Eq(pingMenu(g, t, p).WithList(m.Result().Back).pickFor, pickPing)

	synctest.Test(t, func(t *testing.T) {
		g := got.T(t)
		ctx, leave := context.WithCancel(t.Context())
		page := &livePage{}

		p.takes[nsQuay], p.takes[nsVault] = time.Second, 15*time.Second

		go m.Result().Live(ctx, page.show)

		time.Sleep(100 * time.Millisecond)
		g.Has(page.now(), strings.Join([]string{
			"2 of 4 answer, pinged every 2s",
			"  name   host    round trip  reached",
			"  far    devbox        12ms  direct via " + farAddr,
			"  quay   qbox             -  ...",
			"  vault  vbox             -  ...",
			"  yard   devbox       140ms  relayed via " + regionTok,
		}, "\n"))

		time.Sleep(time.Second)
		g.Has(page.now(), "quay   qbox         140ms")
		g.Has(page.now(), "3 of 4 answer")

		// One that is waited for holds up no other: they are pinged again.
		p.set(func() { p.off[nsFar] = true })
		time.Sleep(pingEvery)
		g.Has(page.now(), "far    devbox           -  no: namespace far is offline")
		g.Has(page.now(), "vault  vbox             -  ...")

		p.set(func() { p.off[nsFar], p.off[nsVault] = false, false })
		time.Sleep(15 * time.Second)
		g.Has(page.now(), "4 of 4 answer")

		// Left, nobody is pinged any more.
		leave()
		synctest.Wait()

		asked := p.asked[nsFar]
		g.Gt(asked, 5)
		time.Sleep(time.Minute)
		g.Eq(p.asked[nsFar], asked)
	})
}

// One picked is pinged alone.
func TestPingOne(t *testing.T) {
	g := got.T(t)

	p := newPings()
	m := enter(typeStr(enter(typeStr(pingMenu(g, t, p), "/ping")), nsQuay))

	synctest.Test(t, func(t *testing.T) {
		g := got.T(t)

		ctx, leave := context.WithCancel(t.Context())
		defer leave()

		page := &livePage{}

		go m.Result().Live(ctx, page.show)

		g.Has(page.now(), "1 of 1 answer")
		g.Has(page.now(), "quay  qbox       140ms")
		g.False(strings.Contains(page.now(), nsFar))
	})
}
