package tui

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"
)

// PageText is a text ShowPages shows, which may carry colors and links.
type PageText struct {
	// Label says which text it is, for one of several.
	Label string
	// Open opens the text. It is called once the text is to be shown, off to
	// the side, and what it returns is read only as far as is looked at.
	Open func() (io.ReadCloser, error)
	// AtEnd shows the end of the text first.
	AtEnd bool
	// Live, when set, makes the text in place of Open, and makes it anew for as
	// long as it is on screen: it calls show with the whole text, each time that is
	// another, and returns once it stays as it is, or ctx is done, as it is when the
	// pager is left. It is called once, off to the side, when the text is to be
	// shown first. How often the text changes is its own affair.
	Live func(ctx context.Context, show func(text string))
}

// ShowPages shows the first of texts on a screen of its own, the others a key
// away, and returns once the user leaves it. It moves through a text, and
// searches it, with less's keys, and wraps what is too long for the terminal.
// It is tm's own, rather than less, so that there is one wherever tm runs:
// Windows comes without less, and so do many containers.
func ShowPages(texts ...PageText) error { return newPager(texts...).show() }

// LoadPages is ShowPages for texts that another machine is asked for first,
// which load does: the screen says that they are loading while that takes long,
// and can be left meanwhile. It returns what load failed with, if it did.
func LoadPages(load func() ([]PageText, error)) error {
	p := newPager()
	p.load = load
	p.texts = []*pagerText{{done: true}} // nothing, until they are there

	return p.show()
}

func (p *pager) show() error {
	defer p.close()

	if _, err := NewProgram(p).Run(); err != nil {
		return err
	}

	return p.failed
}

// pager is the screen ShowPages runs: the rows of a text from top on, over a
// line that says where in it that is and which keys there are.
type pager struct {
	texts         []*pagerText
	at            int // the text on screen
	width, height int
	// wrapped keeps the rows of that text's lines at this width, with what is
	// searched for marked.
	wrapped map[int][]string

	ask     *pagerAsk   // what to search for is being asked
	query   *pagerQuery // what was searched for last
	seeking *pagerSeek  // it is being looked for
	note    string      // what came of that, until the next key

	// load gets the texts, nil once it has, and failed is why it couldn't.
	load   func() ([]PageText, error)
	failed error
	// slow is set while what is read, or loaded, keeps the user waiting, which
	// dots says.
	slow bool
	dots movingDots

	clipboard func() (string, error)
}

// maxWrapped is how many lines' rows a pager keeps, more than any screen shows.
const maxWrapped = 1 << 12

// pagerText is one of a pager's texts, as far as it was read.
type pagerText struct {
	PageText

	src pagerSource
	// live is the source of one that changes, nil for any other, and settled says
	// that it won't any more.
	live    *pagerLive
	settled bool

	line []byte // the start of a line whose end wasn't read yet
	// lines is the whole lines read, and top the row at the top of the screen.
	lines []string
	top   pagerPos
	// reading is set while more of it is being read, and done once all was.
	reading, done bool
	// toEnd keeps the end of the text on screen, reading on until it is there.
	toEnd bool
	// hit is the line last found by a search, noHit once the screen was moved.
	hit int
}

// pagerPos is a row of a text: row of the ones its line wraps to.
type pagerPos struct{ line, row int }

func (a pagerPos) after(b pagerPos) bool {
	return a.line > b.line || a.line == b.line && a.row > b.row
}

func newPager(texts ...PageText) *pager {
	return &pager{wrapped: map[int][]string{}, clipboard: clipboard.ReadAll, texts: pagerTexts(texts)}
}

func pagerTexts(texts []PageText) []*pagerText {
	out := make([]*pagerText, 0, len(texts))
	for _, t := range texts {
		pt := &pagerText{PageText: t, src: pagerSource{open: t.Open}, toEnd: t.AtEnd, hit: noHit}
		if t.Live != nil {
			pt.live = newPagerLive(t.Live)
		}

		out = append(out, pt)
	}

	return out
}

func (p *pager) close() {
	for _, t := range p.texts {
		t.src.close()

		if t.live != nil {
			t.live.cancel()
		}
	}
}

// pagerSource reads a text in the background. Closing it ends a read that
// waits, on another machine say, and has a text still being opened closed as
// soon as it is.
type pagerSource struct {
	open func() (io.ReadCloser, error)

	mu     sync.Mutex
	r      io.ReadCloser
	closed bool
}

// pagerChunk is the most of a text read at once, and pagerAhead how many lines
// under the top of the screen are read before they are looked at: all of most
// texts, and little of a history, which may be hundreds of megabytes.
const (
	pagerChunk = 64 << 10
	pagerAhead = 1000
)

func (s *pagerSource) read() ([]byte, error) {
	r, err := s.reader()
	if err != nil {
		return nil, err
	}

	buf := make([]byte, pagerChunk)
	n, err := r.Read(buf)

	return buf[:n], err
}

func (s *pagerSource) reader() (io.Reader, error) {
	s.mu.Lock()
	r := s.r
	s.mu.Unlock()

	if r != nil {
		return r, nil
	}

	// Without the lock: it may take a while, and close must not wait for it.
	r, err := s.open()
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		_ = r.Close()

		return nil, io.EOF
	}

	s.r = r

	return r, nil
}

func (s *pagerSource) close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true

	if s.r != nil {
		_ = s.r.Close()
	}
}

// pagerReadMsg is more of text number at, read in the background.
type pagerReadMsg struct {
	at   int
	data []byte
	err  error
}

// pagerLoadedMsg is the texts LoadPages waits for, or why there are none.
type pagerLoadedMsg struct {
	texts []PageText
	err   error
}

// add takes what was read of the text.
func (t *pagerText) add(data []byte, err error) {
	t.reading = false

	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}

		t.lines = append(t.lines, string(append(t.line, data[:i]...)))
		t.line, data = nil, data[i+1:]
	}

	t.line = append(t.line, data...)

	if err == nil {
		return
	}

	t.done = true

	if len(t.line) > 0 {
		t.lines = append(t.lines, string(t.line))
		t.line = nil
	}

	if err != io.EOF { //nolint:errorlint // a reader's own end, which is never wrapped
		t.lines = append(t.lines, "", styles().status.Render("failed to read on: "+err.Error()))
	}
}

func (p *pager) Init() tea.Cmd {
	load := p.load
	if load == nil {
		return p.read()
	}

	return patient(func() tea.Msg {
		texts, err := load()

		return pagerLoadedMsg{texts: texts, err: err}
	})
}

func (p *pager) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = msg.Width, msg.Height
		clear(p.wrapped)
	case tickMsg:
		p.slow = true
		p.dots.tick(msg.at)

		return p, msg.rest
	case pagerLoadedMsg:
		p.slow, p.load = false, nil

		if p.failed = msg.err; msg.err != nil {
			return p, tea.Quit
		}

		p.texts = pagerTexts(msg.texts)
	case pagerReadMsg:
		p.slow = false
		p.texts[msg.at].add(msg.data, msg.err)
	case pagerLiveMsg:
		p.onLive(msg)
	case pagerSeekMsg:
		p.onSeek(msg)
	case tea.PasteMsg:
		if p.ask != nil {
			p.ask.in.InsertString(oneLine(msg.Content))
		}
	case clipboardFailed:
		p.note = cantPaste(msg.err)
	case tea.KeyPressMsg:
		var leave bool
		if cmd, leave = p.onKey(msg); leave {
			return p, tea.Quit
		}
	}

	look := p.look()

	p.settle()

	return p, tea.Batch(cmd, look, p.read())
}

// onKey takes a key press, and reports whether it is to leave.
func (p *pager) onKey(msg tea.KeyPressMsg) (cmd tea.Cmd, leave bool) {
	p.note = ""

	if p.ask != nil {
		return p.askKey(msg), false
	}

	key := msg.String()

	if p.seeking != nil {
		p.seeking = nil

		if key == keyEsc || key == keyCtrlC {
			return nil, false // that is all it was for
		}
	}

	return nil, p.key(key)
}

// key does what key is for, and reports whether that is to leave.
func (p *pager) key(key string) (leave bool) {
	switch key {
	case "q", "Q", keyEsc, keyCtrlC:
		return true
	case "/":
		p.openAsk("/", false)
	case "?":
		p.openAsk("?", true)
	case "n":
		p.seek(p.query != nil && p.query.back)
	case "N":
		p.seek(p.query != nil && !p.query.back)
	case keyTab:
		// The next text, where it was left.
		p.at = (p.at + 1) % len(p.texts)
		clear(p.wrapped)
	default:
		p.moveKey(key)
	}

	return false
}

// moveKey is key for the keys that move the screen.
func (p *pager) moveKey(key string) {
	screen := p.room()

	switch key {
	case "down", "j", "e", keyEnter, "ctrl+n", "ctrl+j":
		p.move(1)
	case "up", "k", "y", "ctrl+p", "ctrl+k":
		p.move(-1)
	case "space", "f", "pgdown", "ctrl+f":
		p.move(screen)
	case "b", "pgup", "ctrl+b":
		p.move(-screen)
	case "d", keyCtrlD:
		p.move(max(1, screen/2))
	case "u", "ctrl+u":
		p.move(-max(1, screen/2))
	case "g", "<", keyHome:
		p.move(0)
		p.texts[p.at].top = pagerPos{}
	case "G", ">", keyEnd:
		p.move(0)
		p.texts[p.at].toEnd = true
	}
}

// move moves the screen by rows down the text, or up it: down until the last
// row is at the top, with nothing under it.
func (p *pager) move(by int) {
	t := p.texts[p.at]
	t.toEnd, t.hit = false, noHit

	for ; by > 0; by-- {
		if t.top.row+1 < len(p.rows(t.top.line)) {
			t.top.row++
		} else if t.top.line+1 < len(t.lines) {
			t.top = pagerPos{line: t.top.line + 1}
		}
	}

	for ; by < 0; by++ {
		if t.top.row > 0 {
			t.top.row--
		} else if t.top.line > 0 {
			t.top.line--
			t.top.row = len(p.rows(t.top.line)) - 1
		}
	}
}

// settle keeps the row at the top of the screen one there is, once the screen
// has another width, and the end of the text on screen while that is wanted.
func (p *pager) settle() {
	if p.width <= 0 {
		return
	}

	t := p.texts[p.at]
	t.top.row = min(t.top.row, max(0, len(p.rows(t.top.line))-1))

	if t.toEnd {
		t.top = p.end()
	}
}

// end is the top row of the screen that has the text's last row at its bottom.
func (p *pager) end() pagerPos {
	room := p.room()

	for i := range slices.Backward(p.texts[p.at].lines) {
		n := len(p.rows(i))
		if n >= room {
			return pagerPos{line: i, row: n - room}
		}

		room -= n
	}

	return pagerPos{}
}

// read reads more of the text on screen when what was read of it ends within
// the next pagerAhead lines, or its end is wanted, or what is searched for may
// be there.
func (p *pager) read() tea.Cmd {
	t, at := p.texts[p.at], p.at
	if t.live != nil {
		return p.watch()
	}

	on := t.toEnd || p.seeking != nil && !p.seeking.back

	if t.reading || t.done || !on && len(t.lines)-t.top.line > pagerAhead {
		return nil
	}

	t.reading = true

	return patient(func() tea.Msg {
		data, err := t.src.read()

		return pagerReadMsg{at: at, data: data, err: err}
	})
}

// rows is what line i of the text on screen wraps to, none for no such line.
func (p *pager) rows(i int) []string {
	lines := p.texts[p.at].lines
	if i >= len(lines) {
		return nil
	}

	if rows, ok := p.wrapped[i]; ok {
		return rows
	}

	if len(p.wrapped) >= maxWrapped {
		clear(p.wrapped)
	}

	line := lines[i]
	if p.query != nil {
		line = p.query.mark(line)
	}

	p.wrapped[i] = WrapLine(line, p.width)

	return p.wrapped[i]
}

// room is how many rows of text the screen has, over the last line: as many
// whatever that says, unless it takes more rows than it usually does.
func (p *pager) room() int {
	return max(1, p.height-max(len(p.foot("")), len(p.last())))
}

// View draws the screen, which is the alternate one, as a pager's is: the
// terminal has its own back once it is left.
func (p *pager) View() tea.View {
	// The terminal is left as it is for texts that are there in a moment, or
	// can't be had.
	if p.load != nil && !p.slow {
		return tea.View{}
	}

	v := tea.View{AltScreen: true}

	if p.width <= 0 {
		return v
	}

	t, room := p.texts[p.at], p.room()
	shown := make([]string, 0, room+1)
	from := t.top.row

	line := t.top.line
	for ; line < len(t.lines) && len(shown) < room; line++ {
		rows := p.rows(line)[from:]
		shown = append(shown, rows[:min(len(rows), room-len(shown))]...)
		from = 0
	}

	last := p.last()
	if last == nil {
		last = p.foot(p.where(line))
	}

	for len(shown)+len(last) < p.height {
		shown = append(shown, "")
	}

	v.Content = strings.Join(append(shown, last...), "\n")

	return v
}

// last is what the last line says for now, in the rows it wraps to, in place of
// what foot does: nothing most of the time.
func (p *pager) last() []string {
	t := p.texts[p.at]

	switch {
	case p.slow && (p.load != nil || t.reading && len(t.lines)+len(t.line) == 0):
		return p.statusRows("loading" + p.dots.String() + " | q: go back")
	case p.ask != nil:
		return drawInput(p.ask.in, max(1, p.width))
	case p.seeking != nil:
		return p.statusRows("searching for " + p.query.text + " | esc: stop")
	case p.note != "":
		return p.statusRows(p.note)
	}

	return nil
}

// statusSign starts the last line, as it does less's, in the blue of the menu's
// cursor: it tells the line from the text above it.
const statusSign = ":"

// statusRows is the last line saying text, in the rows it wraps to at the
// screen's width.
func (p *pager) statusRows(text string) []string {
	rows := strings.Split(ansi.Wrap(statusSign+" "+text, max(1, p.width), ""), "\n")
	for i, row := range rows {
		sign := ""
		if i == 0 {
			sign, row = styles().sel.Render(statusSign), strings.TrimPrefix(row, statusSign)
		}

		rows[i] = sign + styles().dim.Render(row)
	}

	return rows
}

// where says how far down the text the screen is, its last line being the one
// before line, in at most four cells.
func (p *pager) where(line int) string {
	t := p.texts[p.at]

	switch {
	case !t.done && t.toEnd:
		return p.dots.String() // on the way there
	case !t.done:
		return "more"
	case !p.end().after(t.top):
		return "end"
	}

	return strconv.Itoa(min(99, 100*line/len(t.lines))) + "%"
}

// foot is the last line, in the rows it wraps to: where takes the same room
// whatever it says, so that the text above has the same.
func (p *pager) foot(where string) []string {
	parts := []string{where + strings.Repeat(" ", max(0, 4-len(where)))}

	if l := p.texts[p.at].Label; l != "" {
		parts = append(parts, l)
	}

	if len(p.texts) > 1 {
		parts = append(parts, "tab: "+p.texts[(p.at+1)%len(p.texts)].Label)
	}

	search := "/: search"
	if p.query != nil {
		search = "n/N: next, previous"
	}

	parts = append(parts, "up/down, space/b, g/G: move", search, "q: go back")

	return p.statusRows(strings.Join(parts, " | "))
}
