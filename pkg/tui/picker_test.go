package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// sized builds a model with a window size so the bubbles list paginates and
// renders against a real viewport (the unit tests otherwise never call View).
func sized(g got.G, t *testing.T) Model {
	st := newStore(g, t)
	g.E(st.SaveSession(store.Session{ID: "s1", Name: sessWeb, Namespace: nsDefault}))
	g.E(st.SaveSession(store.Session{ID: "s2", Name: sessAPI, Namespace: nsDefault}))

	m := New(newAPI(st))

	return send(m, tea.WindowSizeMsg{Width: 80, Height: 24})
}

// The row the cursor is on is bold from end to end — its label, its desc,
// whether a path or a brief description, and its hint, on every line it wraps
// to — and no other row is.
func TestPickerFocusedRowBold(t *testing.T) {
	g := got.T(t)
	th := styles()

	for _, brief := range []bool{true, false} {
		it := pickerItem{label: "name", desc: "what it is", brief: brief, hint: "Ctrl-X"}

		row := it.rowView(true, 60)[0]
		g.Has(row, th.sel.Render("> name"))
		g.Has(row, th.desc.Bold(true).Render("what it is"))
		g.Has(row, th.sel.Render("Ctrl-X"))

		g.False(strings.Contains(it.rowView(false, 60)[0], "\x1b[1"))

		it.desc = strings.Repeat("long ", 30)
		lines := it.rowView(true, 60)
		g.Gt(len(lines), 2)

		for _, line := range lines {
			g.Has(line, "\x1b[1;38;5;245m")
		}
	}
}

// The main menu renders commands and sessions, and narrows as the user types.
func TestPickerTypeToFilter(t *testing.T) {
	g := got.T(t)
	m := sized(g, t)

	v := m.View().Content
	g.Has(v, "/new-session")
	g.Has(v, sessWeb)
	// Sessions are listed ahead of the commands.
	g.True(strings.Index(v, sessWeb) < strings.Index(v, "/new-session"))

	// Typing filters live: the matching session stays, unrelated commands drop.
	typed := typeStr(m, "web")
	g.Eq(typed.pick.input.Value(), "web") // query captured by the textarea
	filtered := typed.View().Content
	g.Has(filtered, sessWeb)
	g.True(!strings.Contains(filtered, "/use-namespace"))

	// A query that matches nothing shows the empty state.
	g.Has(typeStr(m, "zzzz").View().Content, "No matches")
}

// The kill chooser is the same picker, so it filters by typing too.
func TestPickerKillChooserFilters(t *testing.T) {
	g := got.T(t)
	m := sized(g, t)

	m = typeStr(m, "kill")
	m = send(m, keyEnterMsg) // /kill-session -> the session chooser
	g.Eq(m.pickFor, pickKillSession)
	g.Has(m.View().Content, sessAPI)

	m = typeStr(m, "zzzz")
	g.True(!strings.Contains(m.View().Content, sessAPI))
}

// ctrl+n / ctrl+p move the cursor like the arrow and ctrl+j / ctrl+k keys.
func TestPickerEmacsNavKeys(t *testing.T) {
	g := got.T(t)
	m := sized(g, t)

	ctrl := func(r rune) tea.KeyPressMsg {
		return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl}
	}

	// From the top, ctrl+n moves down one row; ctrl+p moves back up.
	g.Eq(m.pick.list.Index(), 0)
	m = send(m, ctrl('n'))
	g.Eq(m.pick.list.Index(), 1)
	m = send(m, ctrl('p'))
	g.Eq(m.pick.list.Index(), 0)
}

// Session rows show the session's directory after its name, the home directory
// abbreviated to "~" — whether it comes as the home path or, as a shell's live
// directory does, with the home's symlinks resolved — the directories lined up
// in a column whatever the name's length. A path too long for the row is cut
// from the left, keeping its most specific end.
func TestPickerSessionDir(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)

	dirs := map[string]string{
		sessWeb: "/home/u/repos/webserver", sessAPI: "/srv/api", "root": "/home/u", "linked": "/data/u/notes",
	}
	for name, cwd := range dirs {
		g.E(st.SaveSession(store.Session{ID: name, Name: name, Namespace: nsDefault, Cwd: cwd}))
	}

	m := New(newAPI(st))
	m.homes = []string{"/home/u", "/data/u"}
	m.showMenu()

	const webDir = "~/repos/webserver"

	row := func(m Model, name string) string {
		return strings.TrimRight(ansi.Strip(rowOf(g, m.View().Content, name)), " ")
	}

	// The column starts two cells past the longest name, "webserver".
	at := func(r, s string) int {
		before, _, _ := strings.Cut(r, s)

		return ansi.StringWidth(before)
	}
	col := func(m Model, name, dir string) {
		g.Helper()

		r := row(m, name)
		g.Has(r, name+strings.Repeat(" ", len(sessWeb)-len(name)+2)+dir)
		g.Eq(at(r, dir), at(row(m, sessWeb), webDir))
	}

	v := send(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	col(v, sessWeb, webDir)
	col(v, sessAPI, "/srv/api")
	col(v, "root", "~")
	col(v, "linked", "~/notes")

	// The cursor's row keeps the column.
	col(send(v, tea.KeyPressMsg{Code: tea.KeyDown}), "linked", "~/notes")

	// The session choosers show it too.
	k := send(typeStr(v, "kill"), keyEnterMsg)
	col(k, sessAPI, "/srv/api")

	// Narrow: the path goes in the row below, under the name and after the
	// mark of a line that goes on, rather than being cut.
	n := ansi.Strip(send(m, tea.WindowSizeMsg{Width: minBoxWidth, Height: 24}).View().Content)

	var rows []string

	for l := range strings.SplitSeq(n, "\n") {
		g.Lte(ansi.StringWidth(l), minBoxWidth)

		rows = append(rows, strings.TrimRight(l, " "))
	}

	g.Has(strings.Join(rows, "\n"), "\n  "+sessWeb+"\n  | "+webDir+"\n")
}

// A row too long for the list's width wraps: its lines start under its label,
// clear of the cursor's column, and of the hint's when it has one. A
// description is broken between words, a path where the line is full.
func TestPickerRowsWrap(t *testing.T) {
	g := got.T(t)

	view := func(it pickerItem, selected bool, w int) []string {
		g.Helper()

		lines := it.rowView(selected, w)
		for i, l := range lines {
			lines[i] = ansi.Strip(l)
			g.Lte(ansi.StringWidth(l), w)
		}

		return lines
	}

	path := pickerItem{label: "/srv/a/very/long/path/that/goes/on/and/on"}
	g.Eq(view(path, true, 24), []string{"> /srv/a/very/long/path/", "  | that/goes/on/and/on"})
	g.Eq(view(path, false, 24), []string{"  /srv/a/very/long/path/", "  | that/goes/on/and/on"})
	g.Eq(view(path, false, 60), []string{"  /srv/a/very/long/path/that/goes/on/and/on"})

	// The hint keeps its column, on the first line.
	cmd := pickerItem{label: "/exit", desc: "leave tm; sessions keep running", brief: true, hint: "Ctrl-D", isCmd: true}
	g.Eq(view(cmd, false, 30), []string{"  /exit  leave tm;      Ctrl-D", "  | sessions keep", "  | running"})

	// In a box too narrow for that it follows the rest.
	g.Eq(view(cmd, false, 20), []string{"  /exit  leave tm;", "  | sessions keep", "  | running  Ctrl-D"})
}

// A list whose rows wrap still takes at most maxRows lines: it shows the rows
// that fit, down to the cursor's.
func TestPickerListBoundedWhenRowsWrap(t *testing.T) {
	g := got.T(t)

	p := newPicker()
	p.setSize(12+rowMargin, maxRows)

	items := make([]pickerItem, 8)
	for i := range items {
		items[i] = pickerItem{label: strconv.Itoa(i) + "-" + strings.Repeat("x", 15)} // two lines each
	}

	p.setItems(items)

	shown := func() []string {
		g.Helper()

		lines := strings.Split(ansi.Strip(p.listView(maxRows)), "\n")
		g.Lte(len(lines), maxRows)

		var out []string

		for _, l := range lines {
			if !strings.HasPrefix(l, "  "+moreGlyph) {
				out = append(out, l[:3])
			}
		}

		return out
	}

	g.Eq(shown(), []string{"> 0", "  1", "  2", "  3", "  4"})

	for range 5 {
		_, _ = p.update(tea.KeyPressMsg{Code: tea.KeyDown})
	}

	g.Eq(shown(), []string{"  1", "  2", "  3", "  4", "> 5"})

	// A row longer than the list by itself: its first lines.
	p.setItems([]pickerItem{{label: strings.Repeat("y", 200)}})
	g.Len(strings.Split(p.listView(maxRows), "\n"), maxRows)
}

// On a terminal too short for the menu the list is what gives way: the frame fits
// it, with the row above it left in view, and has the header, the line typed on
// and the row the cursor is on, wherever that goes, whatever wraps, and as the
// terminal is resized.
func TestMenuFitsShortTerminal(t *testing.T) {
	g := got.T(t)
	st := newStore(g, t)

	for i := range 14 {
		name := fmt.Sprintf("session-%02d", i)
		g.E(st.SaveSession(store.Session{
			ID: name, Name: name, Namespace: nsDefault, Cwd: "/srv/" + strings.Repeat("deep/", i),
		}))
	}

	// fits checks the menu as it is drawn at w by h, status in its header.
	fits := func(m Model, w, h int) {
		g.Helper()

		out := ansi.Strip(m.View().Content)
		at := fmt.Sprintf("%dx%d, row %d:\n%s", w, h, m.pick.list.Index(), out)

		// A terminal of 5 rows has none to spare above the menu.
		g.Desc("%s", at).Lte(strings.Count(out, "\n")+1, max(h-1, 5))
		g.Desc("%s", at).Has(out, menuPrompt)
		g.Desc("%s", at).Has(out, "namespace: ")

		it, ok := m.pick.selected()
		g.True(ok)
		g.Desc("%s", at).Has(out, "\n"+cursorGlyph+" "+it.label)
	}

	for _, w := range []int{80, 40} { // at 40 the longer rows wrap
		for h := 5; h <= 20; h++ {
			m := send(New(newAPI(st)), tea.WindowSizeMsg{Width: w, Height: h})
			fits(m, w, h)

			for range m.pick.list.Items() {
				m = send(m, keyDownMsg)
				fits(m, w, h)
			}

			for _, key := range []rune{'h', 'h', 'h', 'l', 'l'} {
				m = send(m, ctrlKey(key))
				fits(m, w, h)
			}

			// Resized, it goes on from the row it was on.
			it, _ := m.pick.selected()
			m = send(m, tea.WindowSizeMsg{Width: w, Height: 25 - h})
			fits(m, w, 25-h)

			now, _ := m.pick.selected()
			g.Eq(now.label, it.label)
		}
	}

	// From the first frame on, before the terminal says how large it is.
	fits(New(newAPI(st)).WithSize(80, 8), 80, 8)

	// What wraps around the list takes from it too: a long status, a long query.
	m := send(New(newAPI(st)).WithStatus(strings.Repeat("why ", 40)), tea.WindowSizeMsg{Width: 80, Height: 12})
	fits(m, 80, 12)
	m = send(m, tea.PasteMsg{Content: strings.Repeat("s", 100)})
	g.Lte(strings.Count(m.View().Content, "\n")+1, 11)
	g.Has(ansi.Strip(m.View().Content), menuPrompt+"ssss")

	// With room for all of it the list is as long as ever.
	tall := send(New(newAPI(st)), tea.WindowSizeMsg{Width: 200, Height: 15})
	g.Eq(tall.pick.list.Paginator.PerPage, maxRows)
	g.Eq(strings.Count(tall.View().Content, "\n")+1, pickRows+maxRows)
}

// Ctrl-H and Ctrl-L move the cursor to the top and the bottom of the page of
// rows shown; pressed again there, to the top of the page before or the
// bottom of the page after.
func TestPickerPageKeys(t *testing.T) {
	g := got.T(t)

	p := newPicker()

	items := make([]pickerItem, 25)
	for i := range items {
		items[i] = pickerItem{label: strconv.Itoa(i)}
	}

	p.setItems(items)
	g.Eq(p.list.Paginator.PerPage, maxRows)

	press := func(code rune, want int) {
		g.Helper()

		_, _ = p.update(ctrlKey(code))
		g.Eq(p.list.Index(), want)
	}

	press('l', 9)  // the bottom of the first page
	press('l', 19) // the bottom of the next
	press('l', 24) // the last page holds fewer
	press('l', 24) // nothing after it
	press('h', 20) // the top of this page
	press('h', 10) // the top of the page before
	press('h', 0)
	press('h', 0) // nothing before it

	// Page Down and Page Up do the same.
	key := func(code rune, want int) {
		g.Helper()

		_, _ = p.update(tea.KeyPressMsg{Code: code})
		g.Eq(p.list.Index(), want)
	}

	key(tea.KeyPgDown, 9)
	key(tea.KeyPgDown, 19)
	key(tea.KeyPgUp, 10)
	key(tea.KeyPgUp, 0)

	// Typed text is left alone.
	g.Eq(p.input.Value(), "")
}

// The rows of the pickers that select several, below.
const (
	rowAnt = "ant"
	rowBee = "bee"
	rowCat = "cat"
	rowDog = "dog"
	rowEel = "eel"
)

// keyTabMsg is Tab, and keyUpMsg the arrow up.
var (
	keyTabMsg = tea.KeyPressMsg{Code: tea.KeyTab}
	keyUpMsg  = tea.KeyPressMsg{Code: tea.KeyUp}
)

// pickerLabels is the labels of the rows a picker lists.
func pickerLabels(p picker) []string {
	out := make([]string, 0, len(p.list.Items()))

	for _, it := range p.list.Items() {
		out = append(out, it.(listAdapter).label)
	}

	return out
}

// on and off are the label of a row called name in a picker that selects
// several, checked and not.
func on(name string) string  { return boxChecked + name }
func off(name string) string { return boxUnchecked + name }

// A picker that selects several draws each row after a box, checked as the
// row was given: space checks and unchecks the cursor's row without moving
// the cursor or going into the query, typing filters the rows by their own
// text, and a row the filter hides stays as it was. What is checked is told
// in the rows' own order, with the labels they were given.
func TestPickerMulti(t *testing.T) {
	g := got.T(t)

	p := newPicker()
	p.setItems([]pickerItem{
		{label: rowAnt, payload: 1, checked: true},
		{label: rowBee, payload: 2, checked: true},
		{label: rowCat, payload: 3},
	})
	p.setMulti()

	press := func(msg tea.KeyPressMsg) { p.update(msg) }
	typed := func(s string) {
		for _, r := range s {
			press(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	checked := func() []any {
		out := make([]any, 0, len(p.checked()))

		for _, it := range p.checked() {
			g.False(strings.HasPrefix(it.label, "["))
			out = append(out, it.payload)
		}

		return out
	}

	g.Eq(pickerLabels(p), []string{on(rowAnt), on(rowBee), off(rowCat)})

	press(keyDownMsg)
	press(keySpaceMsg)
	g.Eq(pickerLabels(p), []string{on(rowAnt), off(rowBee), off(rowCat)})
	g.Eq(p.list.Index(), 1)
	g.Eq(p.input.Value(), "")

	// A box is no part of what the query matches: "x" matches no row.
	typed("x")
	g.Len(pickerLabels(p), 0)
	press(keySpaceMsg) // no row under the cursor: nothing happens
	press(keyBackspaceMsg)

	typed("ca")
	g.Eq(pickerLabels(p), []string{off(rowCat)})
	press(keySpaceMsg)
	g.Eq(pickerLabels(p), []string{on(rowCat)})
	g.Eq(p.input.Value(), "ca")
	g.Eq(checked(), []any{1, 3})

	// The picker a copy was made of keeps its own rows.
	before := p

	press(keySpaceMsg)
	g.Len(before.checked(), 2)
	g.Len(p.checked(), 1)

	// In any other picker space is typed into the query.
	p.setItems([]pickerItem{{label: "a b"}, {label: "ab"}})
	typed("a")
	press(keySpaceMsg)
	g.Eq(p.input.Value(), "a ")
	g.Len(p.checked(), 0)
}

// ranged is the names of the rows a picker draws as the range it selects.
func ranged(p picker) []string {
	out := []string{}

	for _, it := range p.list.Items() {
		if a := it.(listAdapter); a.ranged {
			out = append(out, a.matchText())
		}
	}

	return out
}

// Tab turns selecting by range on and off in a picker that selects several.
// While it is on, the rows from the one the cursor was on to the one it is on
// are the range, either way, drawn with their colors reversed, and space
// selects them all — or deselects them all, when every one is selected — and
// leaves the range on. Tab itself changes nothing, nor does moving; typing,
// which lists other rows, turns the range off.
func TestPickerMultiRange(t *testing.T) {
	g := got.T(t)

	p := newPicker()
	p.setItems([]pickerItem{
		{label: rowAnt}, {label: rowBee, checked: true}, {label: rowCat}, {label: rowDog}, {label: rowEel, checked: true},
	})
	p.setMulti()

	press := func(keys ...tea.KeyPressMsg) {
		for _, k := range keys {
			p.update(k)
		}
	}
	start := []string{off(rowAnt), on(rowBee), off(rowCat), off(rowDog), on(rowEel)}

	g.Has(p.multiHint(), "tab starts a range")
	g.Len(ranged(p), 0)

	press(keyDownMsg, keyTabMsg)
	g.Eq(ranged(p), []string{rowBee})
	g.Has(p.multiHint(), "space selects or deselects the range, tab ends it")

	press(keyDownMsg, keyDownMsg)
	g.Eq(ranged(p), []string{rowBee, rowCat, rowDog})
	g.Eq(p.list.Index(), 3)
	g.Eq(pickerLabels(p), start) // only space changes what is selected

	// A row of the range is the row it was, in reversed colors.
	row := func(i int) string { return p.list.Items()[i].(listAdapter).rowView(false, 40)[0] }

	const reversed = "\x1b[7" // the start of what turns reverse video on

	g.Has(row(2), reversed)
	g.False(strings.Contains(row(0), reversed))
	g.Eq(strings.TrimSpace(ansi.Strip(row(2))), off(rowCat))

	// Not every row of it is selected: space selects them all, and again
	// deselects them all. The range stays.
	press(keySpaceMsg)
	g.Eq(pickerLabels(p), []string{off(rowAnt), on(rowBee), on(rowCat), on(rowDog), on(rowEel)})
	g.Eq(ranged(p), []string{rowBee, rowCat, rowDog})
	g.Eq(p.list.Index(), 3)

	press(keySpaceMsg)
	g.Eq(pickerLabels(p), []string{off(rowAnt), off(rowBee), off(rowCat), off(rowDog), on(rowEel)})

	// The range follows the cursor back past where it started.
	press(keyUpMsg, keyUpMsg, keyUpMsg)
	g.Eq(ranged(p), []string{rowAnt, rowBee})

	// Tab turns it off, changing nothing; space is then the cursor's row's.
	press(keyTabMsg)
	g.Len(ranged(p), 0)
	g.Has(p.multiHint(), "tab starts a range")
	g.Eq(pickerLabels(p), []string{off(rowAnt), off(rowBee), off(rowCat), off(rowDog), on(rowEel)})

	press(keySpaceMsg)
	g.Eq(pickerLabels(p), []string{on(rowAnt), off(rowBee), off(rowCat), off(rowDog), on(rowEel)})

	// Typing turns it off too: a range is of the rows listed, and leaves the
	// rest as they were.
	press(keyTabMsg, keyDownMsg, tea.KeyPressMsg{Code: 'e', Text: "e"})
	g.Len(ranged(p), 0)
	g.Eq(pickerLabels(p), []string{on(rowEel), off(rowBee)})

	press(keyTabMsg, tea.KeyPressMsg{Code: tea.KeyPgDown}, keySpaceMsg, keyBackspaceMsg)
	g.Eq(pickerLabels(p), []string{on(rowAnt), on(rowBee), off(rowCat), off(rowDog), on(rowEel)})

	// So does a paste, which lists other rows as typing does.
	press(keyTabMsg, keyDownMsg)
	g.Len(ranged(p), 2)
	p.paste("e")
	g.Len(ranged(p), 0)
	g.Eq(pickerLabels(p), []string{on(rowEel), on(rowBee)})

	// And undoing one, and doing it again.
	for _, key := range []rune{'z', 'y', 'z'} {
		press(keyTabMsg, keyDownMsg)
		g.Len(ranged(p), 2)
		press(ctrlKey(key))
		g.Len(ranged(p), 0)
	}

	g.Len(pickerLabels(p), 5)

	// With no row listed there is no range to turn on.
	press(tea.KeyPressMsg{Code: 'z', Text: "z"}, keyTabMsg, keySpaceMsg)
	g.Len(pickerLabels(p), 0)
	g.Has(p.multiHint(), "tab starts a range")
	g.Len(p.checked(), 3)
}
