package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
)

// testPager is a pager of texts on a terminal of width by height, with what it
// reads in the background read by the time press returns.
type testPager struct {
	got.G

	p     *pager
	reads int
	left  bool
}

func newTestPager(t *testing.T, width, height int, texts ...PageText) *testPager {
	tp := &testPager{G: got.T(t), p: newPager(texts...)}
	tp.Cleanup(tp.p.close)

	tp.run(tp.p.Init())
	tp.update(tea.WindowSizeMsg{Width: width, Height: height})

	return tp
}

func (tp *testPager) run(cmd tea.Cmd) {
	for todo := []tea.Cmd{cmd}; len(todo) > 0; todo = todo[1:] {
		if todo[0] == nil {
			continue
		}

		switch msg := todo[0]().(type) {
		case tea.QuitMsg:
			tp.left = true

			return
		case tea.BatchMsg:
			todo = append(todo, msg...)
		default:
			if _, ok := msg.(pagerReadMsg); ok {
				tp.reads++
			}

			_, next := tp.p.Update(msg)
			todo = append(todo, next)
		}
	}
}

func (tp *testPager) update(msg tea.Msg) {
	_, cmd := tp.p.Update(msg)
	tp.run(cmd)
}

func (tp *testPager) press(keys ...rune) {
	for _, k := range keys {
		msg := tea.KeyPressMsg{Code: k}
		if unicode.IsPrint(k) { // tea's own keys are past the last character
			msg.Text = string(k)
		}

		tp.update(msg)
	}
}

// rows is the rows on screen, without colors: the text's, and the last line.
func (tp *testPager) rows() (text []string, foot string) {
	tp.Helper()

	all := strings.Split(ansi.Strip(tp.p.View().Content), "\n")
	tp.Len(all, tp.p.height)

	return all[:len(all)-1], all[len(all)-1]
}

// shows checks the first and the last row of text on screen, and what the last
// line starts with, after its sign.
func (tp *testPager) shows(first, last, foot string) {
	tp.Helper()

	rows, f := tp.rows()
	tp.Eq(rows[0], first)
	tp.Eq(rows[len(rows)-1], last)
	tp.Desc("%q", f).True(strings.HasPrefix(strings.TrimPrefix(f, ": "), foot))
}

func textOf(s string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(s)), nil }
}

// numbered is n lines, "line 1" the first.
func numbered(n int) string {
	var b strings.Builder
	for i := range n {
		_, _ = fmt.Fprintf(&b, "line %d\n", i+1)
	}

	return b.String()
}

// The pager moves through a text by a row, half a screen, a screen, and to its
// ends: up no further than its start, down until its last line is at the top.
func TestPagerMoves(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100))})

	tp.shows("line 1", "line 10", "10%")
	tp.press('k', 'b', 'u')
	tp.shows("line 1", "line 10", "10%")

	tp.press('j', tea.KeyDown, tea.KeyEnter)
	tp.shows("line 4", "line 13", "13%")
	tp.press(tea.KeyUp)
	tp.shows("line 3", "line 12", "12%")

	tp.press(' ')
	tp.shows("line 13", "line 22", "22%")
	tp.press('d')
	tp.shows("line 18", "line 27", "27%")
	tp.press('u', 'b')
	tp.shows("line 3", "line 12", "12%")

	tp.press('G')
	tp.shows("line 91", "line 100", "end")
	tp.press('k')
	tp.shows("line 90", "line 99", "99%")

	tp.press('j', 'j')
	tp.shows("line 92", "", "end")
	tp.press(' ')
	tp.shows("line 100", "", "end")
	tp.press('j', 'd', ' ')
	tp.shows("line 100", "", "end")
	tp.press('k')
	tp.shows("line 99", "", "end")
	tp.press('b')
	tp.shows("line 89", "line 98", "98%")
	tp.press(' ', 'G')
	tp.shows("line 91", "line 100", "end")
	tp.press('g')
	tp.shows("line 1", "line 10", "10%")
}

// A text shorter than the screen is shown from its top.
func TestPagerShortText(t *testing.T) {
	tp := newTestPager(t, 80, 6, PageText{Open: textOf("begin\n\nthree"), AtEnd: true})

	rows, foot := tp.rows()
	tp.Eq(strings.Join(rows, "\n"), "begin\n\nthree\n\n")
	tp.Eq(foot, ": end  | up/down, space/b, g/G: move | /: search | q: go back")
	tp.Has(tp.p.View().Content, styles().sel.Render(":")+styles().dim.Render(foot[1:]))

	empty := newTestPager(t, 80, 6, PageText{Open: textOf("")})
	empty.press('j', 'k', ' ', 'b', 'G', 'g')
	empty.shows("", "", "end")
}

// A line too long for the terminal wraps, in its colors on each row, and is
// moved through row by row; a terminal resized wraps it anew.
func TestPagerWraps(t *testing.T) {
	long := "\x1b[31m" + strings.Repeat("a", 70) + strings.Repeat("b", 70) + "\x1b[0m"
	tp := newTestPager(t, 70, 5, PageText{Open: textOf(long + "\nx\ny\nz\n")})

	tp.shows(strings.Repeat("a", 70), "y", "75%")
	tp.press('j')
	tp.shows(strings.Repeat("b", 70), "z", "end")
	tp.True(strings.HasPrefix(tp.p.View().Content, "\x1b[31mb"))

	tp.update(tea.WindowSizeMsg{Width: 140, Height: 5})
	tp.shows(strings.Repeat("a", 70)+strings.Repeat("b", 70), "z", "end")
}

// On a terminal too narrow for the last line, that wraps too, and leaves the
// text the rows above it.
func TestPagerNarrow(t *testing.T) {
	tp := newTestPager(t, 24, 8, PageText{Open: textOf(numbered(50))})

	content := ansi.Strip(tp.p.View().Content)
	tp.Len(strings.Split(content, "\n"), 8)
	tp.Has(content, "line 1\n")
	tp.Has(content, "q: go back")

	for row := range strings.SplitSeq(content, "\n") {
		tp.Lte(ansi.StringWidth(row), 24)
	}

	tp.press('G')
	tp.Has(ansi.Strip(tp.p.View().Content), "line 50\n")
}

// A long text is read no further than what comes next, until its end is asked
// for.
func TestPagerReadsAsItGoes(t *testing.T) {
	text := numbered(100_000)
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(text)})

	tp.Eq(tp.reads, 1)
	tp.shows("line 1", "line 10", "more")

	tp.press('G')
	tp.shows("line 99991", "line 100000", "end")
	tp.Gt(tp.reads, len(text)/pagerChunk)

	// A line's end may come in a later read than its start.
	small := newTestPager(t, 80, 11, PageText{Open: func() (io.ReadCloser, error) {
		return io.NopCloser(iotest.OneByteReader(strings.NewReader("begin\ntwo\nthree"))), nil
	}})
	rows, _ := small.rows()
	small.Eq(rows[:4], []string{"begin", "two", "three", ""})
}

// Of several texts, the others are a key away, each opened once it is looked
// at and left where it was.
func TestPagerSeveralTexts(t *testing.T) {
	opened := false

	tp := newTestPager(t, 120, 11,
		PageText{Label: "recent history", AtEnd: true, Open: textOf(numbered(50))},
		PageText{Label: "all history", Open: func() (io.ReadCloser, error) {
			opened = true

			return textOf(numbered(90))()
		}},
	)

	tp.shows("line 41", "line 50", "end  | recent history | tab: all history | ")
	tp.False(opened)

	tp.press(tea.KeyTab)
	tp.True(opened)
	tp.shows("line 1", "line 10", "11%  | all history | tab: recent history | ")
	tp.press('j')
	tp.shows("line 2", "line 11", "12%  | all history")

	tp.press(tea.KeyTab)
	tp.shows("line 41", "line 50", "end  | recent history")
	tp.press(tea.KeyTab)
	tp.shows("line 2", "line 11", "12%  | all history")
}

// What fails to be opened or read is said where the text stops.
func TestPagerFails(t *testing.T) {
	broken := errors.New("the link is down")

	tp := newTestPager(t, 80, 8, PageText{Open: func() (io.ReadCloser, error) { return nil, broken }})
	rows, _ := tp.rows()
	tp.Eq(rows[1], "failed to read on: the link is down")

	tp = newTestPager(t, 80, 8, PageText{Open: func() (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("begin\ntw"), iotest.ErrReader(broken))), nil
	}})
	rows, _ = tp.rows()
	tp.Eq(rows[:4], []string{"begin", "tw", "", "failed to read on: the link is down"})
}

func TestPagerLeaves(t *testing.T) {
	for _, k := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: tea.KeyEscape}, ctrlKey('c')} {
		tp := newTestPager(t, 80, 8, PageText{Open: textOf(numbered(1))})
		tp.update(k)
		tp.Desc("%s", k).True(tp.left)
	}

	// Ctrl-\ is no key of it.
	tp := newTestPager(t, 80, 8, PageText{Open: textOf(numbered(1))})
	tp.update(ctrlKey('\\'))
	tp.False(tp.left)
}

// closeNoted notes that it was closed.
type closeNoted struct {
	io.Reader

	closed bool
}

func (c *closeNoted) Close() error {
	c.closed = true

	return nil
}

// A text that is only opened once the pager was left is closed, not leaked.
func TestPagerClosesTextOpenedLate(t *testing.T) {
	g := got.T(t)
	text := &closeNoted{Reader: strings.NewReader(numbered(1))}

	var p *pager

	p = newPager(PageText{Open: func() (io.ReadCloser, error) {
		p.close()

		return text, nil
	}})

	p.Init()()
	g.True(text.closed)
}

// Whatever a text holds — nothing, blank lines, wide characters, emoji of several
// characters, a tab, a link, bytes that are no text — and however small the
// terminal is made meanwhile, each screen fits it, and moving and searching
// leave it on the text.
func TestPagerOddTexts(t *testing.T) {
	const link = "\x1b]8;;https://example.com\x1b\\"

	for name, text := range map[string]string{
		"nothing": "", "a blank line": "\n", "blank lines": strings.Repeat("\n", 40), "no line end": "x",
		"wide":     strings.Repeat("かな", 60) + "\nend",
		"emoji":    strings.Repeat("👩\u200d💻e\u0301", 40),
		"a tab":    "a\tb\n",
		"a link":   link + strings.Repeat("link ", 40) + "\x1b]8;;\x1b\\\n",
		"no text":  "a\xff\xfeb\x00\x07c\nend",
		"one long": "\x1b[31m" + strings.Repeat("red ", 500) + "\x1b[0m\nend",
	} {
		tp := newTestPager(t, 80, 24, PageText{Open: textOf(text)})

		fits := func(width, height int) {
			tp.Helper()

			rows := strings.Split(tp.p.View().Content, "\n")
			tp.Desc("%s at %dx%d", name, width, height).Len(rows, height)

			for _, row := range rows {
				tp.Desc("%s at %dx%d: %q", name, width, height, row).Lte(ansi.StringWidth(row), width)
			}

			top := tp.p.texts[0].top
			tp.Desc("%s: %v", name, top).Lte(top.line, max(0, len(tp.p.texts[0].lines)-1))
		}

		for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 8}, {200, 60}} {
			tp.update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			fits(size[0], size[1])

			for _, key := range []rune{'j', 'G', 'k', 'f', 'b', 'd', 'u', 'G', 'j', 'g'} {
				tp.press(key)
				fits(size[0], size[1])
			}

			for _, find := range []string{"e", "な", "\u0301", " ", "nowhere"} {
				tp.ask('/', find)
				tp.press('n', 'N', 'G')
				tp.ask('?', find)
				fits(size[0], size[1])
			}
		}
	}
}

// Wide characters, and emoji and accents of several, are found by any of the
// characters they are of, and drawn found whole.
func TestPagerSearchWide(t *testing.T) {
	tp := newTestPager(t, 40, 10, PageText{Open: textOf("first\nかな e\u0301 👩\u200d💻 straße\nlast")})

	for find, marked := range map[string]string{
		"な": "な", "かな": "かな", "e\u0301": "e\u0301", "👩": "👩\u200d💻", "💻": "👩\u200d💻", "STRAß": "", "stra": "stra",
	} {
		tp.press('g')
		tp.ask('/', find)

		if marked == "" {
			tp.Desc("%s", find).Has(tp.p.note, "not found")

			continue
		}

		tp.Desc("%s", find).Eq(tp.p.texts[0].hit, 1)
		tp.Desc("%s", find).Eq(strings.Join(tp.marked(), ""), marked)
	}
}
