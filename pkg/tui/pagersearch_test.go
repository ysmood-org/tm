package tui

import (
	"errors"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood/got"
)

// ask types text at the pager's prompt, opened with the key prompt, and enters
// it.
func (tp *testPager) ask(prompt rune, text string) {
	tp.press(prompt)
	tp.press([]rune(text)...)
	tp.press(tea.KeyEnter)
}

// marked is what is on screen in reverse.
func (tp *testPager) marked() []string {
	var out []string

	rows := strings.Split(tp.p.View().Content, "\n")
	for _, row := range rows[:tp.p.room()] {
		for _, part := range strings.Split(row, matchOn)[1:] {
			match, _, _ := strings.Cut(part, ansi.ResetStyle)
			out = append(out, ansi.Strip(match))
		}
	}

	return out
}

func (tp *testPager) foot() string {
	_, foot := tp.rows()

	return foot
}

// / finds what is typed down the text, n the next one, N the one before, and
// each is said to be missing where the text ends.
func TestPagerSearch(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100))})
	tp.Has(tp.foot(), "/: search")

	tp.press('n', 'N') // nothing to look for yet
	tp.shows("line 1", "line 10", "10%")

	tp.press('/')
	tp.press([]rune("line 4")...)
	tp.shows("line 1", "line 10", "/line 4")

	tp.press(tea.KeyEnter)
	tp.shows("line 4", "line 13", "13%")
	tp.Has(tp.foot(), "n/N: next, previous")
	tp.Eq(tp.marked(), []string{"line 4"})

	tp.press('n')
	tp.shows("line 40", "line 49", "49%")
	tp.Len(tp.marked(), 10)
	tp.press('n', 'n')
	tp.shows("line 42", "line 51", "51%")
	tp.press('N')
	tp.shows("line 41", "line 50", "50%")

	// Once the screen was moved, from there.
	tp.press('G', 'n')
	tp.shows("line 91", "line 100", "not found further down: line 4 | N: search up")
	tp.press('N')
	tp.shows("line 49", "line 58", "58%")

	tp.press('g', 'N')
	tp.shows("line 1", "line 10", "not found further up: line 4 | n: search down")
	tp.press('j')
	tp.shows("line 2", "line 11", "11%")
}

// ? looks up the text, and n goes on that way.
func TestPagerSearchBack(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100)), AtEnd: true})

	tp.ask('?', "8")
	tp.shows("line 89", "line 98", "98%")
	tp.press('n')
	tp.shows("line 88", "line 97", "97%")
	tp.press('N')
	tp.shows("line 89", "line 98", "98%")

	// The same again, with nothing typed or typed once more, goes on.
	tp.ask('?', "")
	tp.shows("line 88", "line 97", "97%")
	tp.ask('?', "8")
	tp.shows("line 87", "line 96", "96%")
	tp.ask('/', "")
	tp.shows("line 88", "line 97", "97%")

	tp.press('g')
	tp.ask('?', "nowhere")
	tp.shows("line 1", "line 10", "not found further up: nowhere | N: search down")
}

// A match near the end goes to the top of the screen too.
func TestPagerSearchNearEnd(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100))})

	tp.ask('/', "line 9")
	tp.shows("line 9", "line 18", "18%")

	for range 8 { // line 90 to line 97
		tp.press('n')
	}

	tp.shows("line 97", "", "end")
	tp.press('n', 'n')
	tp.shows("line 99", "", "end")
	tp.press('n')
	tp.shows("line 99", "", "not found further down")
	tp.press('N')
	tp.shows("line 98", "", "end")
}

// What is typed is found as it is, whatever it would mean in a pattern, in
// either case unless some of it is upper case, and across colors.
func TestPagerSearchMatches(t *testing.T) {
	text := "x\nerr[0].*\nErr[0].*\n\x1b[31mER\x1b[1mR\x1b[0m!\na\u4e16\u754cb\n" + strings.Repeat("z\n", 20)
	tp := newTestPager(t, 80, 6, PageText{Open: textOf(text)})

	tp.ask('/', "err[0].*")
	tp.Eq(tp.marked(), []string{"err[0].*", "Err[0].*"})
	tp.press('g')
	tp.ask('/', "Err[0].*")
	tp.Eq(tp.marked(), []string{"Err[0].*"})

	tp.press('g')
	tp.ask('/', "err!")
	rows, _ := tp.rows()
	tp.Eq(rows[0], "ERR!")
	// Its colors are kept, and don't end the mark.
	tp.Has(tp.p.View().Content, "\x1b[31m\x1b[7mER\x1b[1m\x1b[7mR\x1b[0m\x1b[7m!\x1b[m")

	// Nor does the mark end those of what comes after it, reverse included.
	q := newPagerQuery("b", false)
	tp.Eq(q.mark("\x1b[7mabc\x1b[0m"), "\x1b[7ma\x1b[7mb\x1b[m\x1b[7mc\x1b[0m")

	tp.press('g')
	tp.ask('/', "\u754c")
	tp.Eq(tp.marked(), []string{"\u754c"})
}

// A match in a line that wraps is gone to on the row it is on.
func TestPagerSearchWrapped(t *testing.T) {
	long := strings.Repeat("a", 170) + "needle" + strings.Repeat("b", 100)
	tp := newTestPager(t, 60, 6, PageText{Open: textOf(long + "\n" + numbered(50))})

	tp.ask('/', "needle")
	rows, _ := tp.rows()
	tp.Has(rows[0], "aneedleb")
	tp.Eq(tp.marked(), []string{"needle"})

	// Across the break between two rows, it is marked on both.
	split := strings.Repeat("a", 57) + "needle" + strings.Repeat("b", 10)
	tp = newTestPager(t, 60, 6, PageText{Open: textOf(split + "\n" + numbered(50))})
	tp.ask('/', "needle")
	rows, _ = tp.rows()
	tp.True(strings.HasSuffix(rows[0], "aaanee"))

	content := strings.Split(tp.p.View().Content, "\n")
	tp.Has(content[0], matchOn+"nee")
	tp.Has(content[1], matchOn+"dle"+ansi.ResetStyle)
}

// A search reads on through a text not read yet, and esc ends one under way
// without leaving.
func TestPagerSearchReadsOn(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(200_000))})
	tp.Eq(tp.reads, 1)

	tp.ask('/', "line 150000")
	tp.shows("line 150000", "line 150009", "more")

	tp.press('n')
	tp.shows("line 150000", "line 150009", "not found further down")
	tp.ask('?', "line 9")
	tp.shows("line 99999", "line 100008", "50%")

	tp.press('/')
	tp.press([]rune("nowhere")...)

	// The search begins, and esc comes before what it looks at first is back.
	_, cmd := tp.p.Update(keyEnterMsg)
	tp.True(strings.HasPrefix(tp.foot(), ": searching for nowhere | esc: stop"))
	tp.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	tp.False(tp.left)
	tp.run(cmd)
	tp.shows("line 99999", "line 100008", "50%")

	tp.press(tea.KeyEscape)
	tp.True(tp.left)
}

// The prompt is edited as the menu's inputs are, takes a paste, and is left with
// esc, or by erasing past its start.
func TestPagerSearchPrompt(t *testing.T) {
	tp := newTestPager(t, 80, 11, PageText{Open: textOf(numbered(100))})

	tp.press('/')
	tp.press([]rune("line 7 xx")...)
	tp.update(ctrlKey('w'))
	tp.update(tea.PasteMsg{Content: "7\n"})
	tp.True(strings.HasPrefix(tp.foot(), "/line 7 7"))
	tp.press(tea.KeyBackspace, tea.KeyBackspace, '7', tea.KeyEnter)
	tp.shows("line 77", "line 86", "86%")

	for _, leave := range [][]rune{{tea.KeyEscape}, {tea.KeyBackspace, tea.KeyBackspace}} {
		tp.press('/', 'q')
		tp.press(leave...)
		tp.False(tp.left)
		tp.shows("line 77", "line 86", "86%")
	}

	tp.p.clipboard = func() (string, error) { return "line 5", nil }
	tp.press('g', '/')
	tp.update(ctrlKey('v'))
	tp.press(tea.KeyEnter)
	tp.shows("line 5", "line 14", "14%")

	tp.p.clipboard = func() (string, error) { return "", errors.New("no clipboard") }
	tp.press('/')
	tp.update(ctrlKey('v'))
	tp.press(tea.KeyEscape)
	tp.shows("line 5", "line 14", "14%")

	// A paste with no prompt open goes nowhere.
	tp.update(tea.PasteMsg{Content: "q"})
	tp.False(tp.left)
}

// What was searched for in one text is searched for in the next one too.
func TestPagerSearchNextText(t *testing.T) {
	tp := newTestPager(t, 120, 11,
		PageText{Label: "recent", Open: textOf(numbered(50))},
		PageText{Label: "all", Open: func() (io.ReadCloser, error) { return textOf("z\n" + numbered(90))() }},
	)

	tp.ask('/', "line 30")
	tp.shows("line 30", "line 39", "78%")
	tp.press(tea.KeyTab, 'n')
	tp.shows("line 30", "line 39", "43%")
	tp.press(tea.KeyTab, 'n')
	tp.shows("line 30", "line 39", "not found further down")
}

// The parts of a line are all of it, whatever is in it.
func TestEachPart(t *testing.T) {
	g := got.T(t)

	for _, line := range []string{
		"", "text", "\x1b[31mred\x1b[0m", "\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\",
		"a\tb\x7f", "e\u0301\u4e16", "\xff\xfe", "cut\x1b[3", "\x1b",
	} {
		all := ""

		eachPart(line, func(part string, _ bool) { all += part })
		g.Eq(all, line)
	}

	g.Eq(plainText("\x1b]8;;http://x\x1b\\li\x1b[1mnk\x1b]8;;\x1b\\"), "link")
}
