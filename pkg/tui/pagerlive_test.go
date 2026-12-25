package tui

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood/got"
)

// newLivePager is a pager of a text that changes, text to begin with, on a terminal
// of 120 by height, and of more beside it. The test says what it becomes (see
// becomes): its source does nothing.
func newLivePager(t *testing.T, height int, text string, more ...PageText) *testPager {
	live := PageText{Label: "live", Live: func(ctx context.Context, _ func(string)) { <-ctx.Done() }}

	tp := &testPager{G: got.T(t), p: newPager(append([]PageText{live}, more...)...)}
	tp.Cleanup(tp.p.close)

	_, _ = tp.p.Update(tea.WindowSizeMsg{Width: 120, Height: height})
	tp.becomes(text)

	return tp
}

// becomes has the text that changes become text.
func (tp *testPager) becomes(text string) {
	_, _ = tp.p.Update(pagerLiveMsg{at: 0, text: text, more: true})
}

// key presses key without waiting for the text to change.
func (tp *testPager) key(key rune) {
	_, _ = tp.p.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
}

// A text that changes is shown as it is now where the user is in it: at the same
// line, or, when that is gone, at the last there is, and at its end when that was
// wanted.
func TestPagerLiveKeepsPlace(t *testing.T) {
	tp := newLivePager(t, 11, numbered(100))
	tp.shows("line 1", "line 10", "10%")

	tp.key(' ')
	tp.shows("line 11", "line 20", "20%")

	changed := strings.ReplaceAll(numbered(100), "line", "row")
	tp.becomes(changed)
	tp.shows("row 11", "row 20", "20%")

	tp.becomes(numbered(200))
	tp.shows("line 11", "line 20", "10%")

	tp.key('G')
	tp.shows("line 191", "line 200", "end")
	tp.becomes(numbered(300)) // more of it: the end is followed
	tp.shows("line 291", "line 300", "end")

	tp.key('k')
	tp.becomes(numbered(400))
	tp.shows("line 290", "line 299", "74%")

	tp.becomes("only\n")
	tp.shows("only", "", "end")
	tp.becomes("")
	tp.shows("", "", "end")
	tp.becomes(numbered(3))
	tp.shows("line 1", "", "end")
}

// What was searched for is marked in what the text becomes, and searched on from
// where it was found.
func TestPagerLiveSearch(t *testing.T) {
	tp := newLivePager(t, 5, numbered(30))

	goOn := func() {
		for look := tp.p.look(); look != nil; look = tp.p.look() {
			tp.p.onSeek(look().(pagerSeekMsg))
		}
	}
	search := func() {
		tp.p.seek(false)
		goOn()
	}

	tp.p.query = newPagerQuery("line 2", false)

	search()
	tp.shows("line 2", "line 5", "16%")

	tp.becomes(strings.Replace(numbered(30), "line 4\n", "line 2 again\n", 1))
	tp.Has(tp.p.View().Content, matchOn+"line 2")

	search()
	tp.shows("line 2 again", "line 7", "23%")

	// The text changes under a search: what it finds in what is gone is nothing, and
	// it goes on in what there is now, from where it began.
	tp.p.seek(false)
	stale := tp.p.look()
	tp.p.onLive(pagerLiveMsg{text: numbered(6) + "line 20\nline 21\n", more: true})
	tp.p.onSeek(stale().(pagerSeekMsg))
	tp.True(tp.p.seeking != nil)
	goOn()
	tp.shows("line 20", "", "end")

	// What was found is past the end of what there is: it looks on from the top of
	// the screen.
	tp.p.onLive(pagerLiveMsg{text: numbered(5), more: true})
	tp.Eq(tp.p.texts[0].hit, noHit)
	tp.shows("line 5", "", "end")
}

// Before there is any of the text the pager says that it is loading, and nothing
// moves on the screen while a text that is there stays as it is. Leaving the pager
// ends the source.
func TestPagerLiveWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := got.T(t)

		source := make(chan string)
		left := false

		p := newPager(PageText{Live: func(ctx context.Context, show func(string)) {
			for {
				select {
				case text := <-source:
					show(text)
				case <-ctx.Done():
					left = true

					return
				}
			}
		}})

		wait := p.Init()

		_, _ = p.Update(tea.WindowSizeMsg{Width: 80, Height: 4})

		tick, ok := wait().(tickMsg)
		g.True(ok)

		_, wait = p.Update(tick)
		g.Has(p.View().Content, "loading ..")

		go func() { source <- "there" }()

		msg := wait()
		for {
			tick, ok := msg.(tickMsg)
			if !ok {
				break
			}

			_, wait = p.Update(tick)
			msg = wait()
		}

		_, cmd := p.Update(msg)
		g.Has(p.View().Content, "there")

		// The next is waited for with no ticks, each of which draws the screen anew.
		next := make(chan tea.Msg, 1)

		go func() {
			batch, ok := cmd().(tea.BatchMsg)
			if !ok {
				next <- cmd()

				return
			}

			next <- batch[len(batch)-1]()
		}()

		time.Sleep(10 * tickEvery)
		synctest.Wait()
		g.Len(next, 0)

		p.close()
		synctest.Wait()
		g.True(left)
		g.Eq(<-next, pagerLiveMsg{})
	})
}

// A source that is done leaves its text as it is, and one whose text changes faster
// than it is taken has what was between skipped. Once the pager is left there is
// nothing more of it.
func TestPagerLiveSource(t *testing.T) {
	g := got.T(t)

	gone := make(chan struct{})
	l := newPagerLive(func(_ context.Context, show func(string)) {
		for i := range 100 {
			show(strconv.Itoa(i))
		}

		close(gone)
	})

	text, more := l.next() // which starts it
	g.True(more)

	last, _ := strconv.Atoi(text)

	<-gone

	for more {
		if text, more = l.next(); more {
			n, err := strconv.Atoi(text)
			g.E(err)
			g.Gt(n, last) // none twice

			last = n
		}
	}

	g.Eq(last, 99)

	l = newPagerLive(func(ctx context.Context, show func(string)) { show("here"); <-ctx.Done() })
	text, more = l.next()
	g.Eq(text, "here")
	g.True(more)

	l.cancel()

	_, more = l.next()
	g.False(more)
}

// A text beside one that changes is read as any other, and coming back to the one
// that changes finds it as it is by then.
func TestPagerLiveBesideAnother(t *testing.T) {
	tp := newLivePager(t, 4, "now\n", PageText{Label: "fixed", Open: textOf(numbered(9))})

	tp.press(tea.KeyTab)

	tp.shows("line 1", "line 3", "33%")
	tp.becomes("later\n")
	tp.shows("line 1", "line 3", "33%")

	_, _ = tp.p.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	tp.shows("later", "", "end")
}
