package tui

import (
	"context"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
)

// A pager's text may change while it is on screen: its source hands over the
// whole of it, each time it is another (see PageText.Live). The pager shows it in
// place of the one before, as it was being looked at: at the same line, or at its
// end when that was wanted, with what was searched for marked.

// pagerLive runs the source of a text that changes, and keeps the last text it
// handed over until that is taken: one that changes faster than it is shown skips
// what was between.
type pagerLive struct {
	run func(ctx context.Context, show func(text string))

	start  sync.Once
	ctx    context.Context //nolint:containedctx // it is the source's, which ends with the pager
	cancel context.CancelFunc

	mu   sync.Mutex
	text string
	// fresh is set while text wasn't taken, and changed told each time it is.
	fresh   bool
	changed chan struct{}
	ended   chan struct{}
}

func newPagerLive(run func(ctx context.Context, show func(text string))) *pagerLive {
	ctx, cancel := context.WithCancel(context.Background())

	return &pagerLive{
		run: run, ctx: ctx, cancel: cancel, changed: make(chan struct{}, 1), ended: make(chan struct{}),
	}
}

func (l *pagerLive) show(text string) {
	l.mu.Lock()
	l.text, l.fresh = text, true
	l.mu.Unlock()

	select {
	case l.changed <- struct{}{}:
	default: // it was told of the one before, and not yet of that being taken
	}
}

// take is the text, when it wasn't taken yet.
func (l *pagerLive) take() (text string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	text, ok, l.fresh = l.text, l.fresh, false

	return text, ok
}

// next waits for the text to change, and returns it. more is false once it won't
// any more: its source is done, or the pager was left.
func (l *pagerLive) next() (text string, more bool) {
	l.start.Do(func() {
		go func() {
			defer close(l.ended)

			l.run(l.ctx, l.show)
		}()
	})

	for l.ctx.Err() == nil {
		if text, ok := l.take(); ok {
			return text, true
		}

		select {
		case <-l.changed:
		case <-l.ctx.Done():
		case <-l.ended:
			return l.take() // what it handed over last
		}
	}

	return "", false
}

// pagerLiveMsg is what text number at has become; more is false when it stays as
// it is.
type pagerLiveMsg struct {
	at   int
	text string
	more bool
}

// watch waits for the text on screen to change, when it is one that does and that
// isn't being done.
func (p *pager) watch() tea.Cmd {
	t, at := p.texts[p.at], p.at
	if t.reading || t.settled {
		return nil
	}

	t.reading = true

	next := func() tea.Msg {
		text, more := t.live.next()

		return pagerLiveMsg{at: at, text: text, more: more}
	}

	if t.done {
		return next // there is a text to look at meanwhile
	}

	return patient(next)
}

// onLive puts what a text has become in its place, leaving the user where they
// were in it.
func (p *pager) onLive(msg pagerLiveMsg) {
	t := p.texts[msg.at]
	t.reading, t.done = false, true

	if msg.at == p.at {
		p.slow = false
	}

	if !msg.more {
		t.settled = true

		return
	}

	t.lines = strings.Split(strings.TrimSuffix(msg.text, "\n"), "\n")

	last := len(t.lines) - 1
	if t.top.line > last {
		t.top = pagerPos{line: last}
	}

	if t.hit > last {
		t.hit = noHit
	}

	if msg.at != p.at {
		return
	}

	clear(p.wrapped)

	// The lines being searched are gone: it looks at those there are now.
	if s := p.seeking; s != nil {
		p.seeking = &pagerSeek{back: s.back, next: min(s.from, last), from: min(s.from, last)}
	}
}
