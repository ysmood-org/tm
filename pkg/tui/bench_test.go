package tui

import (
	"fmt"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// manyAPI is a server with n sessions.
func manyAPI(b *testing.B, n int) client.API {
	st := newStore(got.T(b), b)
	api := newAPI(st)

	for i := range n {
		api.extra = append(api.extra, proto.Session{
			ID: fmt.Sprintf("id-%d", i), Name: fmt.Sprintf("project-%d", i), Namespace: nsDefault,
			Cwd: fmt.Sprintf("/home/me/repos/project-%d/src", i),
		})
	}

	return api
}

// countedAPI counts the requests that list sessions, which take the server the
// longest of those a menu makes to be drawn, more so the more there are.
type countedAPI struct {
	client.API

	lists *int
}

func (a countedAPI) Sessions(ns string) ([]proto.Session, error) {
	*a.lists++

	return a.API.Sessions(ns)
}

// eachSize runs bench for a menu of a few sessions and of very many: what takes
// far longer than so many times as long doesn't scale.
func eachSize(b *testing.B, bench func(b *testing.B, api client.API)) {
	b.Helper()

	for _, n := range []int{10, 1000} {
		b.Run(fmt.Sprintf("%dsessions", n), func(b *testing.B) { bench(b, manyAPI(b, n)) })
	}
}

// How long the menu takes to be ready, as app sets it up, with its server's
// answers at hand, and how often it asks for the sessions.
func BenchmarkMenuOpen(b *testing.B) {
	eachSize(b, func(b *testing.B, api client.API) {
		b.Helper()

		lists := 0
		api = countedAPI{API: api, lists: &lists}

		for b.Loop() {
			m := New(api).WithRecent([]string{sessionKey("id-3")}, nil).WithNamespace(nsDefault).
				WithCurrentSession(nsDefault, "id-1", "project-1").WithList(List{}).WithSize(120, 40)
			_ = m.View()
		}

		b.ReportMetric(float64(lists)/float64(b.N), "session-lists/op")
	})
}

// How long a letter typed in the menu takes to be drawn: the rows are matched
// with it.
func BenchmarkMenuType(b *testing.B) {
	eachSize(b, func(b *testing.B, api client.API) {
		b.Helper()

		m := New(api).WithSize(120, 40)

		for i := 0; b.Loop(); i++ {
			if i%8 == 7 {
				m.pick.setQuery("")
			}

			m = send(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
			_ = m.View()
		}
	})
}

// How long the arrows take to move the cursor.
func BenchmarkMenuMove(b *testing.B) {
	eachSize(b, func(b *testing.B, api client.API) {
		b.Helper()

		m := New(api).WithSize(120, 40)

		for b.Loop() {
			m = send(m, keyDownMsg)
			_ = m.View()
		}
	})
}

// How long the menu takes to follow a change of the sessions, one event each.
func BenchmarkMenuEvent(b *testing.B) {
	eachSize(b, func(b *testing.B, api client.API) {
		b.Helper()

		m := New(api).WithSize(120, 40)

		for b.Loop() {
			m = send(m, eventMsg{Kind: proto.EventSessions})
			_ = m.View()
		}
	})
}

// pagerOf is a pager of a history of n lines, with colors, and how long that is.
func pagerOf(n int) (open func() *pager, size int64) {
	var text strings.Builder
	for i := range n {
		_, _ = fmt.Fprintf(&text, "\x1b[32mline %d\x1b[0m of what a program printed, which is of some length\n", i)
	}

	return func() *pager {
		return newPager(PageText{AtEnd: true, Open: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(text.String())), nil
		}})
	}, int64(text.Len())
}

// drain runs cmd and all that comes of it.
func drain(p *pager, cmd tea.Cmd) {
	for todo := []tea.Cmd{cmd}; len(todo) > 0; todo = todo[1:] {
		if todo[0] == nil {
			continue
		}

		switch msg := todo[0]().(type) {
		case tea.BatchMsg:
			todo = append(todo, msg...)
		default:
			_, next := p.Update(msg)
			todo = append(todo, next)
		}
	}
}

// How fast a long history is read to its end, where /history opens.
func BenchmarkPagerToEnd(b *testing.B) {
	open, size := pagerOf(100_000)
	b.SetBytes(size)

	for b.Loop() {
		p := open()
		_, cmd := p.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		drain(p, cmd)
		_ = p.View()
	}
}

// How fast a long history is searched through, for what isn't in it.
func BenchmarkPagerSearch(b *testing.B) {
	open, size := pagerOf(100_000)
	p := open()
	_, cmd := p.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(p, cmd)
	b.SetBytes(size)

	for b.Loop() {
		for _, k := range []tea.KeyPressMsg{
			{Code: 'g', Text: "g"}, {Code: '/', Text: "/"}, {Code: 'Z', Text: "Z"}, keyEnterMsg,
		} {
			_, cmd := p.Update(k)
			drain(p, cmd)
		}
	}
}
