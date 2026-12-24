package tui

import (
	"cmp"
	"io"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// pickerItem is one selectable row. text overrides the fuzzy-match target (it
// defaults to label). isCmd marks a /command action (rather than a
// session or namespace name) so the delegate colors it apart. hint is an
// optional shortcut label (e.g. "Ctrl-T") the delegate renders dimmed at the
// row's right edge. desc is optional secondary text the delegate renders
// dimmed right after the label: a session's directory, or — with brief set —
// a brief description of what the row does. payload carries whatever the
// caller needs when the row is chosen.
type pickerItem struct {
	label string
	text  string
	// also is what else a query finds the row by, after the rows whose text it
	// matches: a session's directory, the host a namespace is on.
	also  []string
	isCmd bool
	hint  string
	desc  string
	// brief marks desc as a description rather than a path: it is drawn in the
	// faint dim style, and cut at its end when it doesn't fit, where a path
	// keeps its end.
	brief bool
	// labelWidth is the cells the label is padded to before its desc, so the
	// descs of rows that share it line up in a column; 0 doesn't pad.
	labelWidth int
	// hintFn, when set, recomputes hint from the current filter query on every
	// refilter, so a row's shortcut hint can react to what is typed (see the
	// /exit row in menuItems).
	hintFn func(query string) string
	// key names what the row stands for — a session, a namespace, a command,
	// an action — among the rows used recently (see recentKey); "" for one
	// never remembered. recent is how recently it was used: 1 for the most
	// recent, 0 for one not used lately (see rankItems). The picker sets it.
	key     string
	recent  int
	payload any
	// plain draws a command's label in a name's color rather than dimmed: the
	// main menu's commands once the query starts with "/" (see commandsOnly).
	plain bool
	// pinned keeps the row on top of the list while nothing is typed, ahead of
	// what was used recently: the directory picker's default.
	pinned bool
	// peer is set on a session another machine runs, a port it forwards through
	// this one (see proto.Session.Peer), which is listed near the top while
	// nothing is typed (see liftPeers).
	peer bool
	// mark is set on a row about a namespace on another machine, whose mark
	// (see remoteMark) is drawn in a color of its own: the character of the
	// label at markAt, or — markAt negative — the one of the desc at -markAt-1,
	// from where on the desc is what is said of the namespace (see nsDesc): for
	// -1, all of it. A namespace of this machine has no mark, and markAt all the
	// same, for its keywords (see keywordSpans).
	mark   remoteMark
	markAt int
	// labelForward and descForward are set on a row about a forwarded port,
	// whose label, or desc, has its arrow and the word that says where it
	// listens drawn as forwardSpans has them. A session's name is drawn as any
	// other's.
	labelForward bool
	descForward  bool
	// checked says the row is selected, in a picker that selects several
	// (see picker.setMulti), where a row starts as it is given; pos is the
	// row's place among the picker's rows, and ranged says the range being
	// selected covers it, both of which the picker sets.
	checked bool
	pos     int
	ranged  bool
	// asking is set on the row that stands for those another machine is asked
	// for (see askingRow), whose label moves.
	asking bool
}

// id tells the row from the others of its list, and finds it again when the
// list is made anew (see picker.point): its key, or, for a row that has none,
// its label.
func (it pickerItem) id() string { return cmp.Or(it.key, it.label) }

func (it pickerItem) matchText() string {
	if it.text != "" {
		return it.text
	}

	return it.label
}

// alignDescs pads every label of items to the widest of them, so their descs
// line up in one column (see pickerItem.labelWidth).
func alignDescs(items []pickerItem) {
	w := 0
	for _, it := range items {
		w = max(w, lipgloss.Width(it.label))
	}

	for i := range items {
		items[i].labelWidth = w
	}
}

// listAdapter adapts pickerItem to bubbles' list.Item. FilterValue is only here
// to satisfy the interface; the picker filters itself (see refilter) instead of
// using the list's built-in filtering.
type listAdapter struct{ pickerItem }

func (a listAdapter) FilterValue() string { return a.matchText() }

// cursorGlyph marks the highlighted row. It and the trailing space are one cell
// each, matching the two-space indent of unselected rows so labels stay aligned.
const cursorGlyph = ">"

// menuPrompt is the main menu's prompt, before what is typed to filter its
// list: tm's name, as the prompts of the steps of a command say what they ask
// for, rather than a glyph, which would read as the cursor's or as a shell's.
const menuPrompt = "tm: "

// moreGlyph marks a line that goes on from the row above it: a row too long
// for the list's width wraps, and what it wraps to would otherwise start in
// the column the next row's label does, the two read as one list of rows.
// Like the cursor's glyph it has a space after it.
const moreGlyph = "|"

// descGap separates a row's label from its desc, and minDesc is the fewest cells
// a page's values are wrapped to, however narrow the terminal.
const (
	descGap = "  "
	minDesc = 4
)

// ellipsis stands for what was cut from text too long for its place, and for
// something still under way: three dots, which any terminal's font has.
const ellipsis = "..."

// pickerDelegate is the list's row renderer in name only: the list keeps the
// rows, the cursor and the pages, and the picker draws the rows itself (see
// picker.listView), since a row that wraps takes more than the one line the
// list gives each.
type pickerDelegate struct{}

func (pickerDelegate) Height() int                                  { return 1 }
func (pickerDelegate) Spacing() int                                 { return 0 }
func (pickerDelegate) Update(tea.Msg, *list.Model) tea.Cmd          { return nil }
func (pickerDelegate) Render(io.Writer, list.Model, int, list.Item) {}

// rowMargin is the cells left free at the end of the list's rows: a row's
// hint, or the end of a line that wraps, is not drawn against the terminal's
// edge, which a box has no side at.
const rowMargin = 1

// minRowText is the fewest cells a row's label and desc are left beside its
// hint: in a box narrower than that the hint follows them instead.
const minRowText = 16

// rowView draws one row of the list in w cells, as many lines as it takes:
// the cursor glyph plus the label when selected, an indented label otherwise
// — /command rows in the command color and names (sessions, namespaces) in
// the plain name color, so the two read apart by color as well as by the
// leading "/" — then its desc, and its hint flush against the right edge of
// the first line. Nothing is cut: a label or a desc too long for the line
// goes on in the lines below, each after a dim moreGlyph that tells it from a
// row of its own, clear of the cursor's column and of the hint's.
func (it pickerItem) rowView(selected bool, w int) []string {
	th := styles()

	// The selected row gets the selection color; command rows are dimmed into
	// the command color — unless they are all the list shows (see
	// pickerItem.plain).
	style := th.item

	switch {
	case selected:
		style = th.sel
	case it.isCmd && !it.plain:
		style = th.cmd
	}

	// The cursor's column: the glyph, drawn with the label, or as much room.
	const lead = "  "

	// A shortcut hint has a column of its own. On the focused row it takes
	// the selection color too, so the whole row highlights together;
	// otherwise it stays an even dimmer grey (see theme.key), reading as
	// secondary to the label.
	textW := w - len(lead)

	hintStyle := th.key
	if selected {
		hintStyle = th.sel
	}

	hint := keywordSpans(it.hint, hintStyle)

	beside := it.hint != "" && textW-lipgloss.Width(it.hint)-1 >= minRowText
	if beside {
		textW -= lipgloss.Width(it.hint) + 1
	}

	spans := it.labelSpans(style, selected, lead)

	// The desc follows the label, dimmed like a secondary column on every row
	// (selected or not), so the label stays what the eye lands on: a path, or
	// a brief description, which is drawn fainter. The focused row is bold
	// from end to end, and its desc never faint, which would undo that. Labels
	// that share a labelWidth are padded to it, so their descs line up — as
	// far as half the line, which a longer label is let run past.
	if it.desc != "" {
		descStyle := th.desc

		switch {
		case selected:
			descStyle = th.desc.Bold(true)
		case it.brief:
			descStyle = th.dim
		}

		pad := max(0, min(it.labelWidth, textW/2)-lipgloss.Width(it.label))
		spans = append(spans, span{text: strings.Repeat(" ", pad) + descGap})
		spans = append(spans, it.descSpans(descStyle, selected)...)
	}

	if it.hint != "" && !beside {
		spans = append(append(spans, span{text: descGap}), hint...)
	}

	lines, _ := wrapSpans(spans, len(lead)+textW, lead+th.dim.Render(moreGlyph)+" ", true)

	if beside {
		gap := w - lipgloss.Width(lines[0]) - lipgloss.Width(it.hint)
		lines[0] += strings.Repeat(" ", max(1, gap)) + renderSpans(hint)
	}

	return lines
}

// labelSpans is the row's label in style, after the cursor's glyph on the
// row the cursor is on, and after lead, which takes as much room, on any
// other. A row of the range being selected has its label's colors reversed,
// and the cursor's glyph then stands apart from it.
func (it pickerItem) labelSpans(style lipgloss.Style, selected bool, lead string) []span {
	spans := marked(it.label, it.markAt, it.mark, style, selected)
	if it.labelForward {
		spans = forwardSpans(it.label, style)
	}

	if it.ranged {
		for i := range spans {
			spans[i].style = spans[i].style.Reverse(true)
		}
	}

	switch {
	case selected && it.ranged:
		return append([]span{{text: cursorGlyph + " ", style: styles().sel}}, spans...)
	case selected:
		spans[0].text = cursorGlyph + " " + spans[0].text

		return spans
	default:
		return append([]span{{text: lead}}, spans...)
	}
}

// descSpans is the row's desc in style, with what tells a forwarded port's
// apart, and a namespace's mark and keywords, drawn their own way.
func (it pickerItem) descSpans(style lipgloss.Style, selected bool) []span {
	desc, ns := it.desc, ""
	if it.markAt < 0 {
		desc, ns = it.desc[:-it.markAt-1], it.desc[-it.markAt-1:]
	}

	var spans []span

	switch {
	case it.descForward:
		spans = forwardSpans(desc, style)
	case desc != "":
		spans = []span{{text: desc, style: style}}
	}

	// The mark, which the focused row isn't drawn with (see marked).
	if it.mark != markNone && ns != "" && !selected {
		spans = append(spans, span{text: ns[:1], style: it.mark.style()})
		ns = ns[1:]
	}

	return append(spans, keywordSpans(ns, style)...)
}

// keywordSpans is text, what a row or the header says of a namespace or of a
// session, a comma between one thing and the next, in style, with the keywords
// among them underlined: that it is the current one, and that it is shared. A
// word of a hostname or of a state is not one of them.
func keywordSpans(text string, style lipgloss.Style) []span {
	const comma = ", "

	var spans []span

	at, from := 0, 0 // where what is said now starts, and what is in no span yet

	for said := range strings.SplitSeq(text, comma) {
		if said == currentHint || said == sharedNote {
			if from < at {
				spans = append(spans, span{text: text[from:at], style: style})
			}

			spans = append(spans, span{text: said, style: style.Underline(true)})
			from = at + len(said)
		}

		at += len(said) + len(comma)
	}

	if from < len(text) {
		spans = append(spans, span{text: text[from:], style: style})
	}

	return spans
}

// marked is text as spans in style, the character at — mark, when there is one
// and at is within text — in the mark's own color. The focused row is not drawn
// with it: that one is highlighted whole.
func marked(text string, at int, mark remoteMark, style lipgloss.Style, selected bool) []span {
	if selected || mark == markNone || at < 0 || at >= len(text) {
		return []span{{text: text, style: style}}
	}

	return []span{
		{text: text[:at], style: style},
		{text: text[at : at+1], style: mark.style()},
		{text: text[at+1:], style: style},
	}
}

// pickerAction is what a key press resolved to.
type pickerAction int

const (
	pickNothing pickerAction = iota
	pickSelected
	pickCanceled
)

// picker is a type-to-filter menu: bubbles' list handles rendering, the cursor
// and pagination, while a textarea drives the query line and the ranking is
// driven here so the list narrows as you type (the list's own filtering is
// disabled). Every menu in the TUI uses it, so they share keys and behavior.
type picker struct {
	list  list.Model
	input lineInput
	all   []pickerItem
	width int
	// most is how many lines the list takes at most: maxRows, or fewer on a
	// terminal too short for that (see Model.listRoom).
	most int
	// extra, when set, contributes query-dependent rows appended after the ranked
	// matches and recomputed on every keystroke, so they track the typed text. It
	// backs the /use-namespace picker's "create <query>" row.
	extra func(query string) []pickerItem
	// recent is the keys of the rows used lately, most recent first, which
	// lead every list (see pickerItem.key).
	recent []string
	// source, when set, may take the list over for a query: when it reports
	// true, the rows it returns — from all, the picker's rows, or its own — are
	// listed, as they are, instead of the ranked matches. It backs the
	// directory picker's matching and its browsing of a typed path.
	source func(query string, all []pickerItem) ([]pickerItem, bool)
	// narrow, when set, picks which rows a query ranks, and what it ranks them
	// by. It backs the main menu's "/", which lists only the commands.
	narrow func(query string, all []pickerItem) (string, []pickerItem)
	// multi makes the picker select several rows rather than one (see
	// setMulti). ranging is set while it selects by range: the rows of the
	// list from the one at anchor to the cursor's.
	multi   bool
	ranging bool
	anchor  int
	// frame is the one of dotFrames that what is waited for is drawn with: a
	// row that is asking, and what the menu says around the list (see
	// Model.dots).
	frame int
	// awaited is the row the cursor is to be put on once it is listed, or ""
	// (see restore).
	awaited string
}

func newPicker() picker {
	l := list.New(nil, pickerDelegate{}, 80, maxRows)
	l.SetFilteringEnabled(false)
	l.SetShowTitle(false)
	l.SetShowFilter(false)
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	// No pagination chrome: the inline list is sized to its visible rows (see
	// applySize), so the page dots would only steal a row and split the items.
	// Navigation still pages internally when the list overflows its rows.
	l.SetShowPagination(false)
	l.SetStatusBarItemName("match", "matches") // renders "No matches." when empty
	l.DisableQuitKeybindings()

	in := newInput(menuPrompt)
	_ = in.Focus()

	return picker{list: l, input: in, width: 80, most: maxRows}
}

// setItems replaces the full item set, clears the query and drops any extra-row
// hook from a previous menu.
func (p *picker) setItems(items []pickerItem) {
	p.all = p.withRecency(items)
	p.extra = nil
	p.source = nil
	p.narrow = nil
	p.multi, p.ranging = false, false
	p.awaited = ""
	p.input.Prompt = menuPrompt
	p.input.SetValue("")
	p.refilter()
}

// setSource installs a hook that may take the list over for a query (see
// picker.source). Call it after setItems.
func (p *picker) setSource(fn func(query string, all []pickerItem) ([]pickerItem, bool)) {
	p.source = fn
	p.refilter()
}

// setNarrow installs a hook that picks which rows a query ranks (see
// picker.narrow). Call it after setItems.
func (p *picker) setNarrow(fn func(query string, all []pickerItem) (string, []pickerItem)) {
	p.narrow = fn
	p.refilter()
}

// setMulti makes the picker select several rows rather than one. Each row is
// drawn after a box that says whether it is selected — as its checked says to
// begin with — and space selects or deselects the one the cursor is on,
// instead of going into the query; typing filters the rows as in any picker,
// and a row the filter hides stays as it was. What is selected when Enter is
// pressed, wherever the cursor is, is what checked returns. Call it after
// setItems.
//
// Tab turns selecting by range on, and off again: while it is on, the rows
// from the one the cursor was on to the one it is on now are the range,
// drawn with their colors reversed, and space selects or deselects them all
// — deselects when every one of them is selected, selects otherwise. Typing,
// which changes the rows listed, turns it off too.
func (p *picker) setMulti() {
	p.multi = true
	p.refilter()
}

// multiHint says the keys a picker that selects several has of its own, for
// the menu's header: those that select, or — selecting by range — what they
// do to the range.
func (p *picker) multiHint() string {
	if _, _, ok := p.span(); ok {
		return "space selects or deselects the range, tab ends it, enter confirms"
	}

	return "space selects or deselects, tab starts a range, enter confirms"
}

// The boxes a row of a picker that selects several is drawn after.
const (
	boxChecked   = "[x] "
	boxUnchecked = "[ ] "
)

// span is the rows of the list the range covers, from lo to hi; ok is false
// when the picker isn't selecting by range.
func (p *picker) span() (lo, hi int, ok bool) {
	n := len(p.list.Items())
	if !p.ranging || p.anchor >= n {
		return 0, 0, false
	}

	cur := min(max(0, p.list.Index()), n-1)

	return min(p.anchor, cur), max(p.anchor, cur), true
}

// redraw lists the rows again, as the query has them, with the cursor left
// where it is: their boxes, and the range, say what changed.
func (p *picker) redraw() {
	cur := p.list.Index()
	p.refilter()
	p.list.Select(cur)
}

// moved redraws the rows once the cursor moved, when the range follows it.
func (p *picker) moved() {
	if p.ranging {
		p.redraw()
	}
}

// rangeKey is Tab in a picker that selects several: it turns selecting by
// range on, from the cursor's row, or off.
func (p *picker) rangeKey() {
	_, onRow := p.selected()

	p.ranging, p.anchor = !p.ranging && onRow, p.list.Index()
	p.redraw()
}

// boxed is row it with its box before its label, which the query still
// matches without it.
func (it pickerItem) boxed() pickerItem {
	box := boxUnchecked
	if it.checked {
		box = boxChecked
	}

	it.text = it.matchText()
	it.label = box + it.label

	if it.labelWidth > 0 {
		it.labelWidth += len(box)
	}

	if it.markAt >= 0 {
		it.markAt += len(box)
	}

	return it
}

// toggle is space in a picker that selects several: it selects or deselects
// the row the cursor is on, or, selecting by range, the rows of the range —
// which are deselected when every one of them is selected, and selected
// otherwise. The cursor stays where it is.
func (p *picker) toggle() {
	items := p.list.Items()

	lo, hi, ok := p.span()
	if !ok {
		lo, hi = p.list.Index(), p.list.Index()
	}

	var rows []int

	every := true

	for _, row := range items[min(lo, len(items)):min(hi+1, len(items))] {
		if a, isRow := row.(listAdapter); isRow && a.pos < len(p.all) {
			rows = append(rows, a.pos)
			every = every && p.all[a.pos].checked
		}
	}

	// A copy: the picker this one was copied from keeps its rows.
	p.all = slices.Clone(p.all)

	for _, pos := range rows {
		p.all[pos].checked = !every
	}

	p.redraw()
}

// checked returns the rows selected in a picker that selects several, in the
// order they were given, those the query hides among them.
func (p picker) checked() []pickerItem {
	var out []pickerItem

	for _, it := range p.all {
		if it.checked {
			out = append(out, it)
		}
	}

	return out
}

// setQuery replaces the query, with the cursor at its end, and refilters.
func (p *picker) setQuery(q string) {
	p.input.fill(q)
	p.refilter()
}

// refresh swaps in a fresh set of rows — the same list, refetched — keeping the
// query typed so far and, as far as it still exists, the cursor's row: rows may
// have come or gone above it, and Enter is to act on the one it was on. A cursor
// on the first row, where every list opens, stays on the first, unless it waits
// there for the row it is to be on (see restore).
func (p *picker) refresh(items []pickerItem) {
	cur, id := p.list.Index(), p.awaited
	if it, ok := p.selected(); ok && cur > 0 {
		id = it.id()
	}

	p.all = p.withRecency(items)
	p.refilter()

	switch rows := len(p.list.Items()); {
	case p.point(id):
		p.awaited = ""
	case rows > 0:
		p.list.Select(min(cur, rows-1))
	}
}

// restore puts the cursor back on the row with id, which it was on when the
// list was left. When that isn't listed, it may be yet — what another machine
// is asked for comes in a moment (see refresh) — and is awaited until a key is
// pressed.
func (p *picker) restore(id string) {
	if !p.point(id) {
		p.awaited = id
	}
}

// point puts the cursor on the row with id (see pickerItem.id), reporting
// whether one is listed.
func (p *picker) point(id string) bool {
	if id == "" {
		return false
	}

	at := slices.IndexFunc(p.list.Items(), func(r list.Item) bool {
		it, ok := r.(listAdapter)

		return ok && it.id() == id
	})
	if at < 0 {
		return false
	}

	p.list.Select(at)

	return true
}

// withRecency is items with how recently each was used set.
func (p *picker) withRecency(items []pickerItem) []pickerItem {
	for i := range items {
		items[i].pos = i

		if items[i].key != "" {
			items[i].recent = slices.Index(p.recent, items[i].key) + 1
		}
	}

	return items
}

// setExtra installs a hook that contributes query-dependent rows after the
// ranked matches (see picker.extra). Call it after setItems.
func (p *picker) setExtra(fn func(query string) []pickerItem) {
	p.extra = fn
	p.refilter()
}

// setSize sets the picker's width, and how many lines its list takes at most, and
// re-applies its size. The menu renders inline (not in the alternate screen), so
// the list is kept just tall enough for its rows — see applySize — instead of
// filling the terminal, which would scroll the user's existing screen out of
// view.
func (p *picker) setSize(w, most int) {
	p.width, p.most = w, most
	p.input.SetWidth(w)
	p.applySize()
}

// applySize sizes the list to the visible row count, capped at most, so the
// inline picker stays compact and the screen above it is preserved. A minimum of
// one row keeps the "No matches." empty state visible.
func (p *picker) applySize() {
	p.list.SetSize(p.width, max(1, min(len(p.list.Items()), p.most)))
}

// refilter recomputes the visible rows from the current query.
func (p *picker) refilter() {
	query := p.input.Value()

	if p.source != nil {
		if rows, ok := p.source(query, p.all); ok {
			items := make([]list.Item, 0, len(rows))
			for _, it := range rows {
				items = append(items, listAdapter{it})
			}

			p.list.SetItems(items)
			p.list.Select(0)
			p.applySize()

			return
		}
	}

	all, rankBy := p.all, query
	if p.narrow != nil {
		rankBy, all = p.narrow(query, all)
	}

	order := rankItems(all, rankBy)
	items := make([]list.Item, 0, len(order)+1)

	// What the range covers, of the rows as they are listed now: they are
	// listed again as they were, a change of the query having turned the
	// range off (see update).
	lo, hi, ranging := p.span()

	for i, idx := range order {
		it := all[idx]
		if it.hintFn != nil {
			it.hint = it.hintFn(query)
		}

		if p.multi {
			it = it.boxed()
			it.ranged = ranging && lo <= i && i <= hi
		}

		items = append(items, listAdapter{it})
	}

	if p.extra != nil {
		for _, it := range p.extra(query) {
			items = append(items, listAdapter{it})
		}
	}

	p.list.SetItems(items)
	p.list.Select(0)
	p.applySize()
}

// update handles one key press and reports whether it selected or canceled.
// Navigation and select/cancel keys are handled here; everything else is text
// editing forwarded to the query textarea, so letters that double as list or
// textarea shortcuts (j/k/g) filter rather than act. In a picker that selects
// several, space selects the cursor's row instead, and Tab turns selecting by
// range on and off (see setMulti).
func (p *picker) update(msg tea.KeyPressMsg) (pickerAction, tea.Cmd) {
	if p.multi && p.multiKey(msg.String()) {
		return pickNothing, nil
	}

	switch msg.String() {
	case keyUp, keyCtrlK, keyCtrlP:
		p.list.CursorUp()
		p.moved()

		return pickNothing, nil
	case keyDown, keyCtrlJ, keyCtrlN:
		p.list.CursorDown()
		p.moved()

		return pickNothing, nil
	case keyPageTop, keyPageBottom, keyPgUp, keyPgDown:
		p.pageKey(msg.String())
		p.moved()

		return pickNothing, nil
	case keyEnter:
		return pickSelected, nil
	case keyEsc:
		return pickCanceled, nil
	case keyCtrlD:
		// Ctrl-D is the terminal EOF (VEOF): on an empty filter it ends the menu
		// just like esc; with a query typed it does nothing, so it never inserts a
		// stray character.
		if p.input.Value() == "" {
			return pickCanceled, nil
		}

		return pickNothing, nil
	}

	// Everything else is text editing, and a changed value (typed text, a word
	// deleted, either undone) narrows the list anew.
	before := p.input.Value()
	cmd := p.input.key(msg)

	if p.input.Value() != before {
		// Other rows are listed: a range among the old ones is no more.
		p.ranging = false
		p.refilter()
	}

	return pickNothing, cmd
}

// multiKey handles the keys a picker that selects several has of its own (see
// setMulti), reporting whether key is one.
func (p *picker) multiKey(key string) bool {
	switch key {
	case keySpace:
		p.toggle()
	case keyTab:
		p.rangeKey()
	default:
		return false
	}

	return true
}

// keySpace selects and deselects a row of a picker that selects several, or
// the range of them that Tab (keyTab) turns on (see picker.setMulti).
const keySpace = "space"

// The keys that move the cursor a row: the arrows, and Ctrl-P/N and Ctrl-K/J
// as in Emacs and vim.
const (
	keyUp    = "up"
	keyDown  = "down"
	keyCtrlP = "ctrl+p"
	keyCtrlN = "ctrl+n"
	keyCtrlK = "ctrl+k"
	keyCtrlJ = "ctrl+j"
)

// Ctrl-H and Ctrl-L move the cursor to the top and the bottom of the page of
// rows shown, as vim's H and L do, and so do Page Up and Page Down (see
// pageKey).
const (
	keyPageTop    = "ctrl+h"
	keyPageBottom = "ctrl+l"
	keyPgUp       = "pgup"
	keyPgDown     = "pgdown"
)

// pageKey moves the cursor to the top (Ctrl-H, Page Up) or the bottom
// (Ctrl-L, Page Down) of the page of rows shown, or, when it is there
// already, to the top of the page before or the bottom of the page after:
// pressed on, it pages through the list with the cursor kept at that edge.
func (p *picker) pageKey(key string) {
	n := len(p.list.Items())
	if n == 0 {
		return
	}

	up := key == keyPageTop || key == keyPgUp
	per := p.list.Paginator.PerPage
	top := p.list.Paginator.Page * per
	bottom := min(top+per, n) - 1
	i := p.list.Index()

	switch {
	case up && i > top:
		p.list.Select(top)
	case up && top > 0:
		p.list.Select(top - per)
	case !up && i < bottom:
		p.list.Select(bottom)
	case !up && bottom < n-1:
		p.list.Select(min(bottom+per, n-1))
	}
}

// paste inserts text into the query at the cursor, narrowing the list as typing
// it would, which ends a range among the rows listed before.
func (p *picker) paste(text string) {
	p.input.InsertString(text)
	p.awaited = ""
	p.ranging = false
	p.refilter()
}

// selected returns the highlighted item, if any.
func (p picker) selected() (pickerItem, bool) {
	a, ok := p.list.SelectedItem().(listAdapter)
	if !ok {
		return pickerItem{}, false
	}

	return a.pickerItem, true
}

// listView renders the list below the query line, which the menu draws itself
// (see Model.inputView), so it can frame each in a section of its own (the
// query box and the list box — see Model.box).
//
// It draws the rows of the list's current page (see pickerItem.rowView), each
// on as many lines as it takes, in at most the given number of lines: when rows
// wrap and the page takes more, the rows shown are those that end with the
// cursor's, and what fits of the ones after it. A row longer than that by
// itself — the one the cursor is on — shows its first lines.
func (p picker) listView(most int) string {
	items := p.list.Items()
	if len(items) == 0 {
		return p.list.View() // the empty state: "No matches."
	}

	start, end := p.list.Paginator.GetSliceBounds(len(items))
	sel := min(max(start, p.list.Index()), end-1) - start

	views := make([][]string, end-start)
	for i := range views {
		if a, ok := items[start+i].(listAdapter); ok {
			if a.asking {
				a.label = dotFrames[p.frame]
			}

			views[i] = a.rowView(i == sel, p.width-rowMargin)
		}
	}

	// From the first row of the page that leaves room for the cursor's: the
	// page's first, unless rows wrapped.
	first, used := sel, len(views[sel])
	for first > 0 && used+len(views[first-1]) <= most {
		first--
		used += len(views[first])
	}

	var lines []string
	for i := first; i < len(views) && len(lines)+len(views[i]) <= most; i++ {
		lines = append(lines, views[i]...)
	}

	if len(lines) == 0 {
		lines = views[sel][:most]
	}

	return strings.Join(lines, "\n")
}
