package tui

import (
	"regexp"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Searching in a pager is as in less: / asks what to look for down the text,
// ? up it, and n and N look for it again, that way and the other. The line it
// is found on goes to the top of the screen, and it is drawn in reverse
// wherever it is on screen. What is typed is looked for as it is, not as a
// pattern, since what one looks for in a terminal's output is full of brackets
// and dots; upper case matters only when some was typed.
//
// The text may be hundreds of megabytes, most of it not read yet, so looking
// goes on in the background, some lines at a time, while the pager answers keys:
// any of them ends it.

// pagerQuery is what was last searched for.
type pagerQuery struct {
	text string
	// back is set when n looks up the text, for a search begun with ?.
	back bool
	// fold ignores case. want is the text to find then, in lower case, which
	// tells fast whether a line has it, and re finds where.
	fold bool
	want string
	re   *regexp.Regexp
}

func newPagerQuery(text string, back bool) *pagerQuery {
	text = strings.ToValidUTF8(text, "")
	q := &pagerQuery{text: text, back: back, want: strings.ToLower(text)}
	q.fold = q.want == text

	pattern := regexp.QuoteMeta(text)
	if q.fold {
		pattern = "(?i)" + pattern
	}

	q.re = regexp.MustCompile(pattern)
	if !q.fold {
		q.want = text
	}

	return q
}

// in reports whether line has what is searched for.
func (q *pagerQuery) in(line string) bool {
	if strings.IndexByte(line, ansi.ESC) >= 0 {
		line = ansi.Strip(line)
	}

	if q.fold {
		line = strings.ToLower(line)
	}

	return strings.Contains(line, q.want)
}

// matchOn draws a match in reverse, over the styles it has.
const matchOn = "\x1b[7m"

// mark is line with each match in it drawn in reverse, and the rest in the
// styles it has, which may be reverse too.
func (q *pagerQuery) mark(line string) string {
	matches := q.re.FindAllStringIndex(plainText(line), -1)
	if len(matches) == 0 {
		return line
	}

	var b strings.Builder

	var styles stylesOn // the line's own

	at, on := 0, false // how much of the plain text is written, and whether in a match

	eachPart(line, func(part string, escape bool) {
		if escape {
			b.WriteString(part)

			if sgr.MatchString(part) {
				styles.add(part)

				if on {
					b.WriteString(matchOn) // it may have reset it
				}
			}

			return
		}

		end := at + len(part)

		for len(matches) > 0 && matches[0][1] <= at {
			matches = matches[1:]
		}

		if in := len(matches) > 0 && matches[0][0] < end; in != on {
			on = in

			if on {
				b.WriteString(matchOn)
			} else {
				b.WriteString(ansi.ResetStyle + styles.String())
			}
		}

		b.WriteString(part)

		at = end
	})

	if on {
		b.WriteString(ansi.ResetStyle + styles.String())
	}

	return b.String()
}

// row is which of rows, those a line wraps to, its first match starts on.
func (q *pagerQuery) row(line string, rows []string) int {
	match := q.re.FindStringIndex(plainText(line))
	if match == nil {
		return 0
	}

	at := match[0]

	for i, row := range rows {
		n := len(plainText(row))
		if at < n {
			return i
		}

		at -= n
	}

	return 0
}

// eachPart calls do with each character of line, and each escape sequence and
// control character between them.
func eachPart(line string, do func(part string, escape bool)) {
	var state byte

	for line != "" {
		part, _, n, next := ansi.DecodeSequence(line, state, nil)
		do(part, part != "" && (part[0] < ' ' || part[0] == ansi.DEL))

		line, state = line[max(1, n):], next
	}
}

// plainText is the characters of line alone.
func plainText(line string) string {
	var b strings.Builder

	eachPart(line, func(part string, escape bool) {
		if !escape {
			b.WriteString(part)
		}
	})

	return b.String()
}

// pagerAsk is the line that asks what to search for, up the text with back.
type pagerAsk struct {
	in   textarea.Model
	back bool
}

func (p *pager) openAsk(prompt string, back bool) {
	p.ask = &pagerAsk{in: newInput(prompt), back: back}
	p.ask.in.SetWidth(max(1, p.width))
	_ = p.ask.in.Focus()
}

// askKey is key while the pager asks what to search for.
func (p *pager) askKey(msg tea.KeyPressMsg) tea.Cmd {
	in := &p.ask.in

	switch key := msg.String(); key {
	case keyEsc, keyCtrlC:
		p.ask = nil

		return nil
	case "backspace", keyCtrlD:
		if in.Value() == "" {
			p.ask = nil

			return nil
		}
	case keyCtrlV:
		return pasteFrom(p.clipboard)
	case keyEnter:
		text, back := in.Value(), p.ask.back
		p.ask = nil
		p.search(text, back)

		return nil
	}

	if wordKey(in, msg) {
		return nil
	}

	var cmd tea.Cmd

	*in, cmd = in.Update(msg)

	return cmd
}

// search looks for text, or for what was last looked for when that is empty.
func (p *pager) search(text string, back bool) {
	switch {
	case text != "" && (p.query == nil || p.query.text != text):
		p.query = newPagerQuery(text, back)
		p.texts[p.at].hit = noHit
		clear(p.wrapped)
	case p.query == nil:
		return
	default:
		p.query.back = back
	}

	p.seek(back)
}

// pagerSeek is a search under way: the next line it looks at, up or down the
// text. busy is set while it does.
type pagerSeek struct {
	back bool
	next int
	busy bool
}

// seekLines is how many lines are looked at in one go.
const seekLines = 1 << 15

// noHit is the line last found when there is none.
const noHit = -1

// seek starts looking for what is searched for: from the line it was last found
// on, or from the top of the screen once that was moved.
func (p *pager) seek(back bool) {
	if p.query == nil {
		return
	}

	t := p.texts[p.at]
	t.toEnd = false

	next := t.top.line
	if t.hit != noHit {
		next = t.hit
	}

	switch {
	case back:
		next--
	case t.hit != noHit:
		next++
	}

	p.seeking = &pagerSeek{back: back, next: next}
}

// pagerSeekMsg is what came of looking at some lines for s: line is the one it
// was found on, or noHit.
type pagerSeekMsg struct {
	s    *pagerSeek
	line int
}

// onSeek takes what came of looking at some lines, unless the search was ended.
func (p *pager) onSeek(msg pagerSeekMsg) {
	if p.seeking != msg.s {
		return
	}

	msg.s.busy = false

	if msg.line == noHit {
		return
	}

	t := p.texts[p.at]
	p.seeking = nil
	t.hit = msg.line
	t.top = pagerPos{line: msg.line, row: p.query.row(t.lines[msg.line], p.rows(msg.line))}
}

// look looks at the next lines of the search under way. One down the text
// waits for more of it to be read (see read), and ends where that does.
func (p *pager) look() tea.Cmd {
	s, q := p.seeking, p.query
	if s == nil || s.busy {
		return nil
	}

	t := p.texts[p.at]

	from, to := s.next, min(len(t.lines), s.next+seekLines)
	if s.back {
		from, to = max(0, s.next+1-seekLines), s.next+1
	}

	if from >= to {
		if s.back || t.done {
			p.seeking = nil
			p.note = p.notFound(s.back)
		}

		return nil
	}

	s.busy = true

	if s.back {
		s.next = from - 1
	} else {
		s.next = to
	}

	// Lines read meanwhile are added after these, which stay as they are.
	lines := t.lines[from:to:to]

	return func() tea.Msg {
		for i := range lines {
			if s.back {
				i = len(lines) - 1 - i
			}

			if q.in(lines[i]) {
				return pagerSeekMsg{s: s, line: from + i}
			}
		}

		return pagerSeekMsg{s: s, line: noHit}
	}
}

// notFound says that a search, up the text with back, found nothing, and which
// key looks the other way.
func (p *pager) notFound(back bool) string {
	where, other, key := "down", "up", "N"
	if back {
		where, other = other, where
	}

	if back != p.query.back {
		key = "n"
	}

	return "not found further " + where + ": " + p.query.text + " | " + key + ": search " + other
}
